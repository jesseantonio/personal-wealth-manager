// Command exchange-sim. Corretora simulada: a dependência instável, com
// latência e falhas configuráveis.
//
// Variáveis de ambiente (requisito R5):
//
//	EXCHANGE_LATENCY_MS         tempo médio de resposta de uma ordem
//	EXCHANGE_LATENCY_JITTER_MS  variação para mais ou para menos
//	EXCHANGE_FAILURE_RATE       fração das ordens que falham, de 0 a 1
//	EXCHANGE_PRICE_FEED         "live" segue as cotações reais (BINANCE_URL e FX_URL);
//	                            "simulated" inventa os preços, sem internet
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jesseantonio/personal-wealth-manager/contracts/exchangeapi"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/config"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
	"github.com/jesseantonio/personal-wealth-manager/services/exchange-sim/internal/exchange"
	"github.com/jesseantonio/personal-wealth-manager/services/exchange-sim/internal/feed"
)

func main() {
	svc.Main(svc.Options{Service: "exchange-sim", Setup: setup})
}

func setup(_ context.Context, app *svc.App) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	ex := exchange.New(cfg)
	app.Log.Info("corretora simulada configurada",
		"latency", cfg.Latency.String(), "jitter", cfg.Jitter.String(), "failureRate", cfg.FailureRate)
	history, err := startFeeds(app, ex)
	if err != nil {
		return err
	}

	app.Mux.HandleFunc("POST /orders", func(w http.ResponseWriter, r *http.Request) {
		var req exchange.OrderRequest
		if err := svc.ReadJSON(w, r, &req); err != nil {
			svc.WriteError(w, exchangeapi.StatusMalformed, err.Error())
			return
		}
		execution, err := ex.Execute(r.Context(), req)
		switch {
		case err == nil:
			app.Log.Info("ordem executada", "correlationId", req.ClientOrderID,
				"symbol", execution.Symbol, "side", execution.Side, "price", execution.Price)
			svc.WriteJSON(w, http.StatusOK, execution)
		case errors.Is(err, exchange.ErrInvalid), errors.Is(err, exchange.ErrUnknownSymbol):
			svc.WriteError(w, exchangeapi.StatusInvalid, err.Error())
		case errors.Is(err, exchange.ErrUnavailable):
			app.Log.Warn("falha simulada", "correlationId", req.ClientOrderID)
			svc.WriteError(w, http.StatusServiceUnavailable, err.Error())
		default:
			// Quem pediu desistiu de esperar. A ordem segue sendo executada.
			app.Log.Warn("o cliente desistiu de esperar", "correlationId", req.ClientOrderID)
		}
	})

	app.Mux.HandleFunc("GET /orders/{clientOrderId}", func(w http.ResponseWriter, r *http.Request) {
		execution, err := ex.Find(r.Context(), r.PathValue("clientOrderId"))
		switch {
		case err == nil:
			svc.WriteJSON(w, http.StatusOK, execution)
		case errors.Is(err, exchange.ErrNotFound):
			svc.WriteError(w, http.StatusNotFound, err.Error())
		}
		// Nos outros casos, quem pediu desistiu de esperar: não há a quem responder.
	})

	app.Mux.HandleFunc("GET /price/{symbol}", func(w http.ResponseWriter, r *http.Request) {
		price, err := ex.Quote(r.PathValue("symbol"))
		if err != nil {
			svc.WriteError(w, http.StatusNotFound, err.Error())
			return
		}
		svc.WriteJSON(w, http.StatusOK, price)
	})

	// Todos os preços numa chamada só: é o que o Collector consulta.
	app.Mux.HandleFunc("GET /prices", func(w http.ResponseWriter, _ *http.Request) {
		svc.WriteJSON(w, http.StatusOK, exchangeapi.Prices{Prices: ex.Prices()})
	})

	// Os fechamentos diários de um ativo, para o backtest (ADR-037). É o que o
	// Collector consulta uma vez por hora.
	app.Mux.HandleFunc("GET /history/{symbol}", func(w http.ResponseWriter, r *http.Request) {
		out, err := history.History(r.Context(), r.PathValue("symbol"))
		switch {
		case errors.Is(err, feed.ErrUnknownSymbol):
			svc.WriteError(w, http.StatusNotFound, err.Error())
		case err != nil:
			app.Log.Warn("histórico indisponível", "symbol", r.PathValue("symbol"), "error", err)
			svc.WriteError(w, http.StatusServiceUnavailable, "histórico indisponível: "+err.Error())
		default:
			svc.WriteJSON(w, http.StatusOK, out)
		}
	})

	app.Mux.HandleFunc("GET /config", func(w http.ResponseWriter, _ *http.Request) {
		svc.WriteJSON(w, http.StatusOK, map[string]any{
			"latencyMs":       cfg.Latency.Milliseconds(),
			"latencyJitterMs": cfg.Jitter.Milliseconds(),
			"failureRate":     cfg.FailureRate,
		})
	})
	return nil
}

func loadConfig() (exchange.Config, error) {
	latency, err := config.Millis("EXCHANGE_LATENCY_MS", 200*time.Millisecond)
	if err != nil {
		return exchange.Config{}, err
	}
	jitter, err := config.Millis("EXCHANGE_LATENCY_JITTER_MS", 100*time.Millisecond)
	if err != nil {
		return exchange.Config{}, err
	}
	rate, err := config.Fraction("EXCHANGE_FAILURE_RATE", 0)
	if err != nil {
		return exchange.Config{}, err
	}
	return exchange.Config{Latency: latency, Jitter: jitter, FailureRate: rate}, nil
}

// startFeeds liga as cotações reais (EXCHANGE_PRICE_FEED=live): BTC e ETH da
// Binance e o dólar comercial da AwesomeAPI. Com "simulated", a corretora usa
// só os preços simulados, sem internet: é o que os cenários de falha usam, para
// o resultado não depender do mercado.
//
// Devolve também a fonte do histórico diário: a Binance, ou o simulado.
func startFeeds(app *svc.App, ex *exchange.Exchange) (feed.History, error) {
	switch mode := config.String("EXCHANGE_PRICE_FEED", "simulated"); mode {
	case "simulated":
		app.Log.Info("cotações simuladas: a corretora não busca preços reais")
		return feed.SimulatedHistory{Now: time.Now}, nil
	case "live":
	default:
		return nil, fmt.Errorf(`config: EXCHANGE_PRICE_FEED deve ser "live" ou "simulated", e veio %q`, mode)
	}

	binanceURL, err := config.Required("BINANCE_URL")
	if err != nil {
		return nil, err
	}
	fxURL, err := config.Required("FX_URL")
	if err != nil {
		return nil, err
	}
	// A Binance aguenta consultas frequentes; a AwesomeAPI, gratuita, pede
	// mais calma, e o dólar comercial muda devagar.
	cryptoEvery, err := config.PositiveSeconds("EXCHANGE_FEED_SECONDS", 5*time.Second)
	if err != nil {
		return nil, err
	}
	fxEvery, err := config.PositiveSeconds("FX_FEED_SECONDS", 30*time.Second)
	if err != nil {
		return nil, err
	}

	for _, source := range []struct {
		feed  feed.Source
		every time.Duration
	}{
		{feed.NewBinance(binanceURL), cryptoEvery},
		{feed.NewAwesomeAPI(fxURL), fxEvery},
	} {
		app.Go("feed "+source.feed.Name(), func(ctx context.Context) {
			feed.Run(ctx, source.feed, source.every, ex.Apply, app.Log)
		})
	}
	app.Log.Info("cotações reais ligadas", "crypto", binanceURL, "dollar", fxURL,
		"cryptoEvery", cryptoEvery.String(), "dollarEvery", fxEvery.String())
	return feed.NewBinanceHistory(binanceURL), nil
}
