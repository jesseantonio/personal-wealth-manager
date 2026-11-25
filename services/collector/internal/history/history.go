// Package history busca o histórico diário de cada ativo na corretora,
// guarda os fechamentos e publica market.history.updated (ADR-037).
//
// O evento leva o histórico inteiro do ativo, e só sai quando um fechamento
// entra ou muda: uma vez por dia, quando um dia fecha. Assim o stream EVT
// (que guarda 7 dias) sempre tem o histórico inteiro, e o Analytics pode ser
// remontado a partir dele.
//
// Como as cotações, a corretora é uma dependência instável: se ela não
// responde, o Collector tenta de novo na próxima volta, e o backtest segue
// com o histórico que já tinha.
package history

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jesseantonio/personal-wealth-manager/contracts/exchangeapi"
	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/money"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/outbox"
	"github.com/jesseantonio/personal-wealth-manager/services/collector/internal/source"
)

// failureLogEvery é de quantas em quantas falhas seguidas o aviso volta ao log.
const failureLogEvery = 6

// ErrInvalid é um histórico que a fonte mandou estragado: nada é guardado.
var ErrInvalid = errors.New("histórico inválido")

// Source busca o histórico na corretora: GET <url>/history/{symbol}.
type Source struct {
	url  string
	http *http.Client
}

// NewSource cria o cliente da fonte em baseURL (PRICE_SOURCE_URL).
func NewSource(baseURL string) *Source {
	// A corretora pode precisar de três páginas da Binance: mais prazo.
	return &Source{url: strings.TrimRight(baseURL, "/") + "/history/", http: &http.Client{Timeout: 4 * source.Timeout}}
}

// Fetch devolve o histórico de um ativo.
func (s *Source) Fetch(ctx context.Context, symbol string) (exchangeapi.History, error) {
	var out exchangeapi.History
	err := source.GetJSON(ctx, s.http, s.url+symbol, &out)
	return out, err
}

// Collector busca o histórico de cada ativo de tempos em tempos.
type Collector struct {
	Pool    *pgxpool.Pool
	Reg     *envelope.Registry
	Log     *slog.Logger
	Source  *Source
	Symbols []string
	// Interval é o tempo entre duas buscas (HISTORY_POLL_SECONDS).
	Interval time.Duration
}

// Run busca o histórico a cada Interval, até ctx terminar.
func (c *Collector) Run(ctx context.Context) {
	ticker := time.NewTicker(c.Interval)
	defer ticker.Stop()
	failures := 0
	for {
		var failed error
		for _, symbol := range c.Symbols {
			if err := c.collect(ctx, symbol); err != nil && ctx.Err() == nil {
				failed = fmt.Errorf("%s: %w", symbol, err)
			}
		}
		switch {
		case failed != nil:
			failures++
			if failures%failureLogEvery == 1 {
				c.Log.Warn("histórico: a busca falhou; o backtest segue com o que já tinha",
					"error", failed, "failures", failures)
			}
		case failures > 0:
			c.Log.Info("histórico: a busca voltou ao normal", "failures", failures)
			failures = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *Collector) collect(ctx context.Context, symbol string) error {
	h, err := c.Source.Fetch(ctx, symbol)
	if err != nil {
		return err
	}
	if h.Symbol != symbol {
		return fmt.Errorf("%w: pedi %s e veio %s", ErrInvalid, symbol, h.Symbol)
	}
	changed, err := c.Store(ctx, h)
	if err == nil && changed > 0 {
		c.Log.Info("histórico atualizado", "symbol", symbol, "source", h.Source,
			"days", len(h.Closes), "changed", changed, "through", h.Closes[len(h.Closes)-1].Day)
	}
	return err
}

// Store guarda o histórico e devolve quantos fechamentos entraram ou mudaram.
// Se algum mudou, grava o market.history.updated, com o histórico inteiro, na
// mesma transação: o mesmo histórico nunca é publicado duas vezes, e um
// histórico novo nunca deixa de ser.
func (c *Collector) Store(ctx context.Context, h exchangeapi.History) (int, error) {
	days := make([]string, 0, len(h.Closes))
	closes := make([]string, 0, len(h.Closes))
	payload := messages.MarketHistoryUpdatedV1{
		Symbol: h.Symbol, Currency: h.Currency, Source: h.Source,
		Closes: make([]messages.MarketHistoryUpdatedV1ClosesElem, 0, len(h.Closes)),
	}
	previous := ""
	for _, close := range h.Closes {
		if _, err := money.Quantity(close.Close); err != nil {
			return 0, fmt.Errorf("%w: %s em %s: %w", ErrInvalid, h.Symbol, close.Day, err)
		}
		if _, err := time.Parse(time.DateOnly, close.Day); err != nil || close.Day <= previous {
			return 0, fmt.Errorf("%w: %s: os dias precisam vir em ordem, sem repetir (%q)", ErrInvalid, h.Symbol, close.Day)
		}
		previous = close.Day
		days, closes = append(days, close.Day), append(closes, close.Close)
		payload.Closes = append(payload.Closes, messages.MarketHistoryUpdatedV1ClosesElem{Day: close.Day, Close: close.Close})
	}
	if len(days) == 0 {
		return 0, fmt.Errorf("%w: %s sem nenhum dia", ErrInvalid, h.Symbol)
	}
	payload.Through = previous
	env, err := c.Reg.New("market.history.updated", 1, h.Symbol, payload)
	if errors.Is(err, envelope.ErrInvalid) {
		return 0, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if err != nil {
		return 0, err
	}

	changed := 0
	err = pgx.BeginFunc(ctx, c.Pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			INSERT INTO price_daily AS p (symbol, day, close, source)
			SELECT $1, d, c, $4
			  FROM unnest($2::date[], $3::numeric[]) AS t(d, c)
			ON CONFLICT (symbol, day) DO UPDATE
			   SET close = EXCLUDED.close, source = EXCLUDED.source, updated_at = now()
			 WHERE p.close <> EXCLUDED.close OR p.source <> EXCLUDED.source`,
			h.Symbol, days, closes, h.Source)
		if err != nil {
			return err
		}
		// Um dia que a fonte não tem mais (outra fonte, outro começo) sai.
		removed, err := tx.Exec(ctx, `
			DELETE FROM price_daily WHERE symbol = $1 AND NOT (day = ANY ($2::date[]))`, h.Symbol, days)
		if err != nil {
			return err
		}
		changed = int(tag.RowsAffected() + removed.RowsAffected())
		if changed == 0 {
			return nil
		}
		return outbox.Write(ctx, tx, env)
	})
	return changed, err
}
