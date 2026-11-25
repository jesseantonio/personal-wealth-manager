// Package rates busca as taxas mensais do CDI e do IPCA e publica
// market.rate.updated.
//
// Por padrão as taxas vêm de dados fixos, que acompanham o serviço
// (RATES_SOURCE=fixture): a demonstração não depende da internet. Com
// RATES_SOURCE=bcb, vêm do Banco Central.
package rates

import (
	"context"
	_ "embed" // os dados fixos acompanham o binário
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/outbox"
	"github.com/jesseantonio/personal-wealth-manager/services/collector/internal/source"
)

// Index é um índice acompanhado: CDI ou IPCA, como no contrato da mensagem.
type Index = messages.MarketRateUpdatedV1Index

// Os índices acompanhados.
const (
	CDI  = messages.MarketRateUpdatedV1IndexCdi
	IPCA = messages.MarketRateUpdatedV1IndexIpca
)

// Quando buscar de novo: uma vez por dia se deu certo (as taxas são mensais),
// e bem antes disso se a fonte falhou.
const (
	refreshEvery = 24 * time.Hour
	retryAfter   = 5 * time.Minute
)

// Rate é a taxa de um índice num mês.
type Rate struct {
	Index Index `json:"index"`
	// Month é o mês, como "2026-10".
	Month string `json:"month"`
	// Rate é a taxa acumulada no mês, em porcento, como texto ("1.02").
	Rate string `json:"rate"`
}

// Source é de onde as taxas vêm.
type Source interface {
	// Name identifica a fonte nos eventos: "fixture" ou "bcb".
	Name() messages.MarketRateUpdatedV1Source
	Fetch(ctx context.Context) ([]Rate, error)
}

// ---------- Dados fixos ----------

//go:embed fixture.json
var fixture []byte

// Fixture devolve as taxas que acompanham o serviço. São valores de exemplo,
// para a demonstração, e não uma série oficial.
type Fixture struct{}

// Name implementa Source.
func (Fixture) Name() messages.MarketRateUpdatedV1Source {
	return messages.MarketRateUpdatedV1SourceFixture
}

// Fetch implementa Source.
func (Fixture) Fetch(context.Context) ([]Rate, error) {
	var rates []Rate
	if err := json.Unmarshal(fixture, &rates); err != nil {
		return nil, fmt.Errorf("fixture.json: %w", err)
	}
	return rates, nil
}

// ---------- Banco Central ----------

// As séries do Sistema Gerenciador de Séries Temporais (SGS) do Banco Central.
var bcbSeries = map[Index]int{
	CDI:  4391, // CDI acumulado no mês, em % a.m.
	IPCA: 433,  // IPCA, variação mensal em %
}

// bcbMonths é quantos meses, a partir do mais recente, são pedidos de cada vez.
const bcbMonths = 24

// BCB busca as taxas na API de dados abertos do Banco Central.
type BCB struct {
	baseURL string
	http    *http.Client
}

// NewBCB cria o cliente da API em baseURL (BCB_URL).
func NewBCB(baseURL string) *BCB {
	return &BCB{baseURL: strings.TrimRight(baseURL, "/"), http: source.NewClient()}
}

// Name implementa Source.
func (*BCB) Name() messages.MarketRateUpdatedV1Source { return messages.MarketRateUpdatedV1SourceBcb }

// Fetch implementa Source.
func (b *BCB) Fetch(ctx context.Context) ([]Rate, error) {
	var rates []Rate
	for _, index := range []Index{CDI, IPCA} {
		series, err := b.series(ctx, index)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", index, err)
		}
		rates = append(rates, series...)
	}
	return rates, nil
}

func (b *BCB) series(ctx context.Context, index Index) ([]Rate, error) {
	url := fmt.Sprintf("%s/dados/serie/bcdata.sgs.%d/dados/ultimos/%d?formato=json", b.baseURL, bcbSeries[index], bcbMonths)
	// A resposta é uma lista de {"data": "01/10/2026", "valor": "1.02"}.
	var points []struct {
		Date  string `json:"data"`
		Value string `json:"valor"`
	}
	if err := source.GetJSON(ctx, b.http, url, &points); err != nil {
		return nil, err
	}
	rates := make([]Rate, 0, len(points))
	for _, point := range points {
		day, err := time.Parse("02/01/2006", point.Date)
		if err != nil {
			return nil, fmt.Errorf("data %q: %w", point.Date, err)
		}
		rates = append(rates, Rate{Index: index, Month: day.Format("2006-01"), Rate: point.Value})
	}
	return rates, nil
}

// ---------- Coleta ----------

// Collector busca as taxas e publica as que mudaram.
type Collector struct {
	Pool   *pgxpool.Pool
	Reg    *envelope.Registry
	Log    *slog.Logger
	Source Source
}

// Run busca as taxas ao iniciar e depois uma vez por dia, até ctx terminar.
// Se a fonte falha, tenta de novo em alguns minutos: o resto do sistema não
// depende das taxas para funcionar.
func (c *Collector) Run(ctx context.Context) {
	for {
		wait := refreshEvery
		rates, err := c.Source.Fetch(ctx)
		if err == nil {
			_, err = c.Store(ctx, rates)
		}
		if err != nil && ctx.Err() == nil {
			c.Log.Warn("taxas: a coleta falhou; nova tentativa em alguns minutos", "error", err, "source", c.Source.Name())
			wait = retryAfter
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// Store guarda as taxas e devolve quantas eram novidade. Uma taxa só é
// gravada, e publicada, se o mês é novo ou se o valor mudou: buscar de novo os
// mesmos dados não publica nada.
func (c *Collector) Store(ctx context.Context, rates []Rate) (int, error) {
	source := c.Source.Name()
	published := 0
	err := pgx.BeginFunc(ctx, c.Pool, func(tx pgx.Tx) error {
		for _, r := range rates {
			// O correlationId de uma taxa é o índice e o mês dela. Quem diz o
			// que é uma taxa válida é o contrato da mensagem.
			correlationID := string(r.Index) + ":" + r.Month
			env, err := c.Reg.New("market.rate.updated", 1, correlationID, messages.MarketRateUpdatedV1{
				Index:       r.Index,
				Month:       r.Month,
				Rate:        r.Rate,
				Source:      source,
				CollectedAt: time.Now().UTC().Truncate(time.Millisecond),
			})
			if errors.Is(err, envelope.ErrInvalid) {
				// A fonte é de fora: um item estragado é descartado, e os outros seguem.
				c.Log.Warn("taxas: item inválido da fonte; descartado",
					"correlationId", correlationID, "rate", r.Rate, "error", err)
				continue
			}
			if err != nil {
				return err
			}

			tag, err := tx.Exec(ctx, `
				INSERT INTO index_rate AS r (index_name, month, rate, source)
				VALUES ($1, ($2 || '-01')::date, $3::numeric, $4)
				ON CONFLICT (index_name, month) DO UPDATE
				   SET rate = EXCLUDED.rate, source = EXCLUDED.source, updated_at = now()
				 WHERE r.rate IS DISTINCT FROM EXCLUDED.rate`,
				string(r.Index), r.Month, r.Rate, string(source))
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				continue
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
	if published > 0 {
		c.Log.Info("taxas publicadas", "source", source, "rates", published)
	}
	return published, nil
}
