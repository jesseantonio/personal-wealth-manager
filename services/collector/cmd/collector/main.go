// Command collector. Collector: busca as cotações dos ativos e as taxas do
// CDI e do IPCA, e as publica como eventos. É o único serviço que escreve no
// schema market.
//
// Nada depende dele para funcionar: se o Collector cair, as ordens e o
// patrimônio seguem, e os resumos mostram a última cotação, com a data dela.
package main

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/config"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
	"github.com/jesseantonio/personal-wealth-manager/services/collector/internal/history"
	"github.com/jesseantonio/personal-wealth-manager/services/collector/internal/quotes"
	"github.com/jesseantonio/personal-wealth-manager/services/collector/internal/rates"
	"github.com/jesseantonio/personal-wealth-manager/services/collector/migrations"
)

// maxSourceName é o tamanho máximo do nome da fonte no contrato de
// market.price.updated.
const maxSourceName = 60

func main() {
	svc.Main(svc.Options{
		Service:    "collector",
		Database:   true,
		Migrations: migrations.FS,
		Messaging:  true,
		Setup:      setup,
	})
}

func setup(_ context.Context, app *svc.App) error {
	priceURL, err := config.Required("PRICE_SOURCE_URL")
	if err != nil {
		return err
	}
	interval, err := config.PositiveSeconds("PRICE_POLL_SECONDS", 10*time.Second)
	if err != nil {
		return err
	}
	ratesSource, err := ratesSource()
	if err != nil {
		return err
	}

	sourceName, err := config.Required("PRICE_SOURCE_NAME")
	if err != nil {
		return err
	}
	// O nome vai em todo evento de cotação. Um nome que não cabe no contrato
	// para o serviço aqui, em vez de fazer toda coleta falhar.
	if utf8.RuneCountInString(sourceName) > maxSourceName {
		return fmt.Errorf("config: PRICE_SOURCE_NAME tem no máximo %d caracteres", maxSourceName)
	}

	prices := &quotes.Collector{
		Pool:       app.Pool,
		Reg:        app.Registry,
		Log:        app.Log,
		Source:     quotes.NewSource(priceURL),
		SourceName: sourceName,
		Interval:   interval,
	}
	app.Go("quotes", prices.Run)

	// O histórico diário, para o backtest (ADR-037). Muda uma vez por dia:
	// uma busca por hora basta.
	historyEvery, err := config.PositiveSeconds("HISTORY_POLL_SECONDS", time.Hour)
	if err != nil {
		return err
	}
	symbols := strings.Split(config.String("HISTORY_SYMBOLS", "BTC,ETH"), ",")
	daily := &history.Collector{
		Pool: app.Pool, Reg: app.Registry, Log: app.Log, Source: history.NewSource(priceURL),
		Symbols: symbols, Interval: historyEvery,
	}
	app.Go("history", daily.Run)

	indexes := &rates.Collector{Pool: app.Pool, Reg: app.Registry, Log: app.Log, Source: ratesSource}
	app.Go("rates", indexes.Run)
	return nil
}

// ratesSource escolhe de onde vêm as taxas (RATES_SOURCE): "fixture", os
// dados fixos que acompanham o serviço, ou "bcb", o Banco Central.
func ratesSource() (rates.Source, error) {
	switch source := config.String("RATES_SOURCE", "fixture"); source {
	case "fixture":
		return rates.Fixture{}, nil
	case "bcb":
		url, err := config.Required("BCB_URL")
		if err != nil {
			return nil, err
		}
		return rates.NewBCB(url), nil
	default:
		return nil, fmt.Errorf(`config: RATES_SOURCE deve ser "fixture" ou "bcb", e veio %q`, source)
	}
}
