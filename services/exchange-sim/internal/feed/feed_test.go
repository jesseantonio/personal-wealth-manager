package feed

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBinanceReadsBothPairsInReais(t *testing.T) {
	var query string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v3/ticker/price", r.URL.Path)
		query = r.URL.Query().Get("symbols")
		_, _ = w.Write([]byte(`[{"symbol":"BTCBRL","price":"378000.12345678"},{"symbol":"ETHBRL","price":"10575.64000000"}]`))
	}))
	defer server.Close()

	at := time.Date(2026, 11, 16, 22, 0, 0, 0, time.UTC)
	b := NewBinance(server.URL + "/")
	b.now = func() time.Time { return at }
	quotes, err := b.Fetch(context.Background())
	require.NoError(t, err)

	assert.Contains(t, query, `"BTCBRL"`)
	assert.Contains(t, query, `"ETHBRL"`)
	bySymbol := map[string]Quote{}
	for _, q := range quotes {
		bySymbol[q.Symbol] = q
	}
	assert.Equal(t, "378000.12", bySymbol["BTC"].Price.String(), "duas casas, como o preço que a corretora usa")
	assert.Equal(t, "10575.64", bySymbol["ETH"].Price.String())
	assert.Equal(t, at, bySymbol["BTC"].At)
	assert.Equal(t, SourceBinance, bySymbol["ETH"].Source)
}

func TestAwesomeAPIReadsTheCommercialDollar(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/json/last/USD-BRL", r.URL.Path)
		_, _ = w.Write([]byte(`{"USDBRL":{"code":"USD","bid":"5.78385","ask":"5.7846","timestamp":"1794868967"}}`))
	}))
	defer server.Close()

	at := time.Date(2026, 11, 16, 23, 40, 0, 0, time.UTC)
	a := NewAwesomeAPI(server.URL)
	a.now = func() time.Time { return at }
	quotes, err := a.Fetch(context.Background())
	require.NoError(t, err)
	require.Len(t, quotes, 1)
	assert.Equal(t, "USD", quotes[0].Symbol)
	assert.Equal(t, "5.7839", quotes[0].Price.String(), "quatro casas")
	// A última negociação foi às 19h42 (timestamp), mas a cotação continua
	// sendo a atual na hora da consulta: é essa a hora que vale.
	assert.Equal(t, at, quotes[0].At)
	assert.Equal(t, SourceAwesomeAPI, quotes[0].Source)
}

func TestSourcesFailOnABadAnswer(t *testing.T) {
	for name, body := range map[string]string{
		"binance sem um par":       `[{"symbol":"BTCBRL","price":"378000"}]`,
		"binance com preço zero":   `[{"symbol":"BTCBRL","price":"0"},{"symbol":"ETHBRL","price":"1"}]`,
		"binance que não é lista":  `{"code":-1121,"msg":"Invalid symbol."}`,
		"awesome sem USDBRL":       `{"EURBRL":{"bid":"6.1","timestamp":"1"}}`,
		"awesome com bid inválido": `{"USDBRL":{"bid":"abc","timestamp":"1"}}`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		var source Source = NewBinance(server.URL)
		if name[:7] == "awesome" {
			source = NewAwesomeAPI(server.URL)
		}
		_, err := source.Fetch(context.Background())
		assert.Error(t, err, name)
		server.Close()
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	_, err := NewAwesomeAPI(server.URL).Fetch(context.Background())
	assert.Error(t, err, "limite de pedidos")
}
