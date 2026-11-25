// Package feed busca as cotações reais que a corretora simulada segue: BTC e
// ETH em reais na Binance, e o dólar comercial na AwesomeAPI. As duas APIs são
// públicas e não pedem chave; o pedido não leva nenhum dado do usuário.
//
// Sem internet, a corretora segue com a última cotação real que recebeu, ou,
// se nunca recebeu nenhuma, com o preço simulado. A ordem é sempre executada
// ao preço que a corretora mostra.
package feed

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Quote é uma cotação real: o preço em reais e quando a corretora o confirmou.
//
// At é a hora da consulta, e não a da última negociação que a fonte informa:
// o dólar comercial não muda à noite, e a cotação das 19h continua sendo a
// atual às 23h. Com a hora da negociação, uma cotação real chegaria "mais
// velha" que a simulada que a corretora mostrava antes da primeira consulta,
// e quem guarda só a mais recente (o Collector, o Analytics) a jogaria fora.
type Quote struct {
	Symbol string
	Price  decimal.Decimal
	At     time.Time
	Source string
}

// Source busca as cotações de uma fonte.
type Source interface {
	Name() string
	Fetch(ctx context.Context) ([]Quote, error)
}

// Os nomes das fontes, como vão nas cotações.
const (
	SourceBinance    = "binance"
	SourceAwesomeAPI = "awesomeapi"
)

// timeout é o prazo de uma consulta. Uma fonte lenta não pode prender a coleta.
const timeout = 5 * time.Second

// maxResponse limita o que é lido de uma resposta.
const maxResponse = 64 << 10

func getJSON(ctx context.Context, client *http.Client, address string, out any) error {
	return getJSONLimit(ctx, client, address, maxResponse, out)
}

// getJSONLimit é getJSON com outro limite de resposta (o histórico é maior).
func getJSONLimit(ctx context.Context, client *http.Client, address string, limit int64, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("a fonte respondeu %d", res.StatusCode)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("resposta ilegível: %w", err)
	}
	return nil
}

// ---------- Binance ----------

// pairs são os pares da Binance de cada ativo negociado: o preço já em reais.
var pairs = map[string]string{"BTCBRL": "BTC", "ETHBRL": "ETH"}

// Binance busca o último preço negociado de cada par em reais.
type Binance struct {
	baseURL string
	http    *http.Client
	now     func() time.Time
}

// NewBinance cria o cliente da API em baseURL (BINANCE_URL).
func NewBinance(baseURL string) *Binance {
	return &Binance{baseURL: strings.TrimRight(baseURL, "/"), http: &http.Client{Timeout: timeout}, now: time.Now}
}

// Name implementa Source.
func (*Binance) Name() string { return SourceBinance }

// Fetch implementa Source.
func (b *Binance) Fetch(ctx context.Context) ([]Quote, error) {
	symbols := make([]string, 0, len(pairs))
	for pair := range pairs {
		symbols = append(symbols, strconv.Quote(pair))
	}
	address := b.baseURL + "/api/v3/ticker/price?symbols=" + url.QueryEscape("["+strings.Join(symbols, ",")+"]")

	var tickers []struct {
		Symbol string `json:"symbol"`
		Price  string `json:"price"`
	}
	if err := getJSON(ctx, b.http, address, &tickers); err != nil {
		return nil, err
	}
	at := b.now().UTC()
	quotes := make([]Quote, 0, len(tickers))
	for _, ticker := range tickers {
		symbol, ok := pairs[ticker.Symbol]
		if !ok {
			continue
		}
		price, err := decimal.NewFromString(ticker.Price)
		if err != nil || !price.IsPositive() {
			return nil, fmt.Errorf("preço inválido de %s: %q", ticker.Symbol, ticker.Price)
		}
		quotes = append(quotes, Quote{Symbol: symbol, Price: price.Round(2), At: at, Source: SourceBinance})
	}
	if len(quotes) != len(pairs) {
		return nil, fmt.Errorf("a Binance devolveu %d de %d pares", len(quotes), len(pairs))
	}
	return quotes, nil
}

// ---------- AwesomeAPI ----------

// AwesomeAPI busca a cotação do dólar comercial em reais.
type AwesomeAPI struct {
	baseURL string
	http    *http.Client
	now     func() time.Time
}

// NewAwesomeAPI cria o cliente da API em baseURL (FX_URL).
func NewAwesomeAPI(baseURL string) *AwesomeAPI {
	return &AwesomeAPI{baseURL: strings.TrimRight(baseURL, "/"), http: &http.Client{Timeout: timeout}, now: time.Now}
}

// Name implementa Source.
func (*AwesomeAPI) Name() string { return SourceAwesomeAPI }

// Fetch implementa Source: o preço de compra (bid) do dólar comercial.
func (a *AwesomeAPI) Fetch(ctx context.Context) ([]Quote, error) {
	var body map[string]struct {
		Bid string `json:"bid"`
	}
	if err := getJSON(ctx, a.http, a.baseURL+"/json/last/USD-BRL", &body); err != nil {
		return nil, err
	}
	usd, ok := body["USDBRL"]
	if !ok {
		return nil, fmt.Errorf("a resposta não tem USDBRL")
	}
	price, err := decimal.NewFromString(usd.Bid)
	if err != nil || !price.IsPositive() {
		return nil, fmt.Errorf("cotação do dólar inválida: %q", usd.Bid)
	}
	return []Quote{{Symbol: "USD", Price: price.Round(4), At: a.now().UTC(), Source: SourceAwesomeAPI}}, nil
}

// ---------- Coleta ----------

// failureLogEvery é de quantas em quantas falhas seguidas o aviso volta ao log.
const failureLogEvery = 12

// Run consulta a fonte a cada every e entrega as cotações a apply, até ctx
// terminar. Uma falha não para nada: a corretora segue com o último preço.
func Run(ctx context.Context, source Source, every time.Duration, apply func([]Quote), log *slog.Logger) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	failures := 0
	for {
		quotes, err := source.Fetch(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			failures++
			if failures%failureLogEvery == 1 {
				log.Warn("cotações reais: a fonte não respondeu; seguindo com a última cotação",
					"source", source.Name(), "error", err, "failures", failures)
			}
		case err == nil:
			if failures > 0 {
				log.Info("cotações reais: a fonte voltou", "source", source.Name(), "failures", failures)
			}
			failures = 0
			apply(quotes)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
