package quotes

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/contracts/exchangeapi"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
)

func TestSourceReadsThePrices(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/prices", r.URL.Path)
		_, _ = w.Write([]byte(`{"prices":[
			{"symbol":"BTC","price":"612340.00","at":"2026-11-16T12:00:00Z"},
			{"symbol":"ETH","price":"21800.00","at":"2026-11-16T12:00:00Z"}]}`))
	}))
	defer server.Close()

	prices, err := NewSource(server.URL + "/").Fetch(context.Background())
	require.NoError(t, err)
	require.Len(t, prices, 2)
	assert.Equal(t, "BTC", prices[0].Symbol)
	assert.Equal(t, "612340.00", prices[0].Price)
	assert.Equal(t, time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC), prices[0].At)
}

func TestSourceFailsOnABadAnswer(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"status 503":           func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) },
		"corpo que não é JSON": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("oops")) },
	} {
		server := httptest.NewServer(handler)
		_, err := NewSource(server.URL).Fetch(context.Background())
		assert.Error(t, err, name)
		server.Close()
	}

	// Ninguém escutando: erro de rede, e não um travamento.
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	_, err := NewSource(server.URL).Fetch(context.Background())
	assert.Error(t, err)
}

// O que é uma cotação válida vem do contrato da mensagem, mais duas regras
// que um schema não sabe conferir: preço maior que zero e data que não está
// no futuro.
func TestOnlyValidQuotesBecomeEvents(t *testing.T) {
	c := &Collector{Reg: envelope.Default, Log: slog.Default(), SourceName: "exchange-sim"}
	now := time.Now()
	deadline := now.Add(maxAhead)
	batch := uuid.Must(uuid.NewV7())

	env, err := c.event(batch, exchangeapi.Price{Symbol: "BTC", Price: "612340.00", At: now}, deadline)
	require.NoError(t, err)
	assert.Equal(t, "market.price.updated", env.Type)
	assert.Equal(t, batch.String(), env.CorrelationID)

	for name, quote := range map[string]exchangeapi.Price{
		"símbolo fora do contrato": {Symbol: "btc", Price: "100.00", At: now},
		"preço negativo":           {Symbol: "BTC", Price: "-1.00", At: now},
		"preço zero":               {Symbol: "BTC", Price: "0.00", At: now},
		"preço que não é número":   {Symbol: "BTC", Price: "cem", At: now},
		"sem data":                 {Symbol: "BTC", Price: "100.00"},
		"data no futuro":           {Symbol: "BTC", Price: "100.00", At: now.Add(time.Hour)},
	} {
		_, err := c.event(batch, quote, deadline)
		assert.ErrorIs(t, err, errRejected, name)
	}
}
