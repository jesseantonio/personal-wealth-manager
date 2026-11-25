// Package quotes busca as cotações na fonte (a corretora simulada, por
// padrão), guarda a mais recente de cada ativo e publica market.price.updated.
//
// A fonte é uma dependência instável como qualquer outra: se ela não
// responde, o Collector continua tentando e nada mais no sistema para. Os
// outros serviços seguem com a última cotação que receberam, e a data dela.
package quotes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jesseantonio/personal-wealth-manager/contracts/exchangeapi"
	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/money"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/outbox"
	"github.com/jesseantonio/personal-wealth-manager/services/collector/internal/source"
)

// failureLogEvery é de quantas em quantas falhas seguidas o aviso volta ao
// log. Um erro que não passa sozinho precisa continuar visível.
const failureLogEvery = 6

// maxAhead é quanto uma cotação pode estar à frente do relógio do Collector.
// Uma cotação com data no futuro (relógio da fonte adiantado) viraria a "mais
// recente" e bloquearia todas as seguintes até aquela hora chegar.
const maxAhead = time.Minute

// Source busca os preços atuais na fonte: GET <url>/prices.
type Source struct {
	url  string
	http *http.Client
}

// NewSource cria o cliente da fonte em baseURL (PRICE_SOURCE_URL).
func NewSource(baseURL string) *Source {
	return &Source{url: strings.TrimRight(baseURL, "/") + "/prices", http: source.NewClient()}
}

// Fetch devolve o preço atual de todos os ativos da fonte.
func (s *Source) Fetch(ctx context.Context) ([]exchangeapi.Price, error) {
	var out exchangeapi.Prices
	if err := source.GetJSON(ctx, s.http, s.url, &out); err != nil {
		return nil, err
	}
	return out.Prices, nil
}

// Collector consulta a fonte de tempos em tempos e publica o que mudou.
type Collector struct {
	Pool   *pgxpool.Pool
	Reg    *envelope.Registry
	Log    *slog.Logger
	Source *Source
	// SourceName identifica a fonte nos eventos ("exchange-sim").
	SourceName string
	// Interval é o tempo entre duas consultas (PRICE_POLL_SECONDS).
	Interval time.Duration
}

// Run consulta a fonte a cada Interval, até ctx terminar.
func (c *Collector) Run(ctx context.Context) {
	ticker := time.NewTicker(c.Interval)
	defer ticker.Stop()

	failures := 0
	for {
		switch err := c.collect(ctx); {
		case err != nil && ctx.Err() == nil:
			failures++
			if failures%failureLogEvery == 1 {
				c.Log.Warn("cotações: a coleta falhou; os outros serviços seguem com a última cotação",
					"error", err, "failures", failures)
			}
		case err == nil && failures > 0:
			c.Log.Info("cotações: a coleta voltou ao normal", "failures", failures)
			failures = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// collect faz uma consulta à fonte e guarda o resultado.
func (c *Collector) collect(ctx context.Context) error {
	prices, err := c.Source.Fetch(ctx)
	if err != nil {
		return err
	}
	_, err = c.Store(ctx, prices)
	return err
}

// source é de onde o preço veio (a Binance, a AwesomeAPI, ou "simulated"),
// como a corretora informa; sem essa informação, a própria corretora
// (PRICE_SOURCE_NAME).
func (c *Collector) source(p exchangeapi.Price) string {
	if p.Source != "" {
		return p.Source
	}
	return c.SourceName
}

// errRejected marca um item da fonte que não é uma cotação válida.
var errRejected = errors.New("cotação recusada")

// event monta o market.price.updated de um item da fonte. Quem diz o que é
// uma cotação válida é o contrato da mensagem (símbolo, formato do preço).
// Além dele, só o que um schema não sabe conferir: o preço é maior que zero,
// e a data não está além de deadline.
func (c *Collector) event(batch uuid.UUID, p exchangeapi.Price, deadline time.Time) (envelope.Envelope, error) {
	if _, err := money.Quantity(p.Price); err != nil {
		return envelope.Envelope{}, fmt.Errorf("%w: preço: %w", errRejected, err)
	}
	if p.At.IsZero() || p.At.After(deadline) {
		return envelope.Envelope{}, fmt.Errorf("%w: data ausente ou no futuro", errRejected)
	}
	env, err := c.Reg.New("market.price.updated", 1, batch.String(), messages.MarketPriceUpdatedV1{
		Symbol:   p.Symbol,
		Price:    p.Price,
		Currency: "BRL",
		Source:   c.source(p),
		QuotedAt: p.At.UTC().Truncate(time.Millisecond),
	})
	if errors.Is(err, envelope.ErrInvalid) {
		return envelope.Envelope{}, fmt.Errorf("%w: %w", errRejected, err)
	}
	return env, err
}

// Store guarda as cotações e devolve quantas eram novidade.
//
// Para cada ativo, a cotação só entra se for mais recente que a guardada. É a
// mesma instrução que decide e grava, e o evento vai para a outbox na mesma
// transação: uma cotação é publicada no máximo uma vez, mesmo que a coleta se
// repita, que o serviço reinicie no meio ou que haja mais de uma réplica.
func (c *Collector) Store(ctx context.Context, prices []exchangeapi.Price) (int, error) {
	// Um id para a coleta inteira: é o correlationId das cotações dela.
	batch, err := uuid.NewV7()
	if err != nil {
		return 0, err
	}
	deadline := time.Now().Add(maxAhead)

	published := 0
	err = pgx.BeginFunc(ctx, c.Pool, func(tx pgx.Tx) error {
		for _, p := range prices {
			env, err := c.event(batch, p, deadline)
			if errors.Is(err, errRejected) {
				// A fonte é de fora: um item estragado é descartado, e os outros seguem.
				c.Log.Warn("cotações: item inválido da fonte; descartado",
					"correlationId", batch, "symbol", p.Symbol, "price", p.Price, "at", p.At, "error", err)
				continue
			}
			if err != nil {
				return err
			}

			tag, err := tx.Exec(ctx, `
				INSERT INTO quote_latest AS q (symbol, price, source, quoted_at)
				VALUES ($1, $2::numeric, $3, $4)
				ON CONFLICT (symbol) DO UPDATE
				   SET price = EXCLUDED.price, source = EXCLUDED.source,
				       quoted_at = EXCLUDED.quoted_at, updated_at = now()
				 WHERE q.quoted_at < EXCLUDED.quoted_at`,
				p.Symbol, p.Price, c.source(p), p.At.UTC().Truncate(time.Millisecond))
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				continue // já temos esta cotação, ou uma mais nova
			}
			if err := outbox.Write(ctx, tx, env); err != nil {
				return err
			}
			published++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return published, nil
}
