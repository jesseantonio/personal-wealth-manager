package exchange

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/contracts/exchangeapi"
	"github.com/jesseantonio/personal-wealth-manager/services/exchange-sim/internal/feed"
)

func ptr(s string) *string { return &s }

func buy(id, amount string) OrderRequest {
	return OrderRequest{ClientOrderID: id, Symbol: "BTC", Side: "buy", Amount: ptr(amount)}
}

func dec(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(s)
	require.NoError(t, err)
	return d
}

// Na compra, o valor pedido é o teto: valor executado mais taxa nunca passa dele.
func TestBuyNeverSpendsMoreThanTheAmount(t *testing.T) {
	ex := New(Config{})
	for i, amount := range []string{"100.00", "0.50", "1234.56", "99999.99"} {
		got, err := ex.Execute(t.Context(), buy(fmt.Sprintf("order-%d", i), amount))
		require.NoError(t, err)

		spent := dec(t, got.Amount).Add(dec(t, got.Fee))
		assert.True(t, spent.LessThanOrEqual(dec(t, amount)), "gastou %s de %s", spent, amount)
		assert.True(t, dec(t, got.Quantity).IsPositive(), "quantidade %s", got.Quantity)
		assert.Equal(t, dec(t, got.Quantity).Mul(dec(t, got.Price)).Round(2).StringFixed(2), got.Amount)
	}
}

func TestSellChargesTheFeeOnTheProceeds(t *testing.T) {
	ex := New(Config{})
	got, err := ex.Execute(t.Context(), OrderRequest{
		ClientOrderID: "sell-1", Symbol: "ETH", Side: "sell", Quantity: ptr("0.5"),
	})
	require.NoError(t, err)

	assert.Equal(t, "0.5", got.Quantity)
	assert.Equal(t, dec(t, "0.5").Mul(dec(t, got.Price)).Round(2).StringFixed(2), got.Amount)
	assert.Equal(t, dec(t, got.Amount).Mul(dec(t, feeRate)).Round(2).StringFixed(2), got.Fee)
}

// O mesmo clientOrderId devolve a mesma execução, mesmo com pedidos simultâneos.
func TestSameClientOrderIDExecutesOnce(t *testing.T) {
	ex := New(Config{Latency: 50 * time.Millisecond})

	var wg sync.WaitGroup
	results := make([]Execution, 8)
	for i := range results {
		wg.Go(func() {
			got, err := ex.Execute(context.Background(), buy("same-id", "100.00"))
			assert.NoError(t, err)
			results[i] = got
		})
	}
	wg.Wait()

	for _, got := range results {
		assert.Equal(t, results[0], got)
	}
	again, err := ex.Execute(t.Context(), buy("same-id", "100.00"))
	require.NoError(t, err)
	assert.Equal(t, results[0], again, "uma nova tentativa não executa de novo")
}

func TestFailureRateOneAlwaysFailsAndAllowsRetry(t *testing.T) {
	failing := New(Config{FailureRate: 1})
	_, err := failing.Execute(t.Context(), buy("order-1", "100.00"))
	require.ErrorIs(t, err, ErrUnavailable)

	// A falha não fica gravada: com a corretora de volta, o mesmo id executa.
	failing.cfg.FailureRate = 0
	got, err := failing.Execute(t.Context(), buy("order-1", "100.00"))
	require.NoError(t, err)
	assert.Equal(t, "order-1", got.ClientOrderID)
}

// Quem pede pode desistir de esperar, mas a ordem é executada mesmo assim.
func TestExecutionContinuesAfterTheCallerGivesUp(t *testing.T) {
	ex := New(Config{Latency: 150 * time.Millisecond})

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, err := ex.Execute(ctx, buy("late-1", "100.00"))
	require.ErrorIs(t, err, context.DeadlineExceeded)

	got, err := ex.Execute(t.Context(), buy("late-1", "100.00"))
	require.NoError(t, err, "a segunda chamada recebe o resultado da primeira")
	assert.Equal(t, "late-1", got.ClientOrderID)
}

func TestLatencyIsApplied(t *testing.T) {
	ex := New(Config{Latency: 120 * time.Millisecond})
	start := time.Now()
	_, err := ex.Execute(t.Context(), buy("slow-1", "100.00"))
	require.NoError(t, err)
	assert.GreaterOrEqual(t, time.Since(start), 110*time.Millisecond)
}

func TestInvalidRequestsAreRejected(t *testing.T) {
	ex := New(Config{})
	cases := map[string]OrderRequest{
		"sem clientOrderId":      {Symbol: "BTC", Side: "buy", Amount: ptr("10.00")},
		"compra sem amount":      {ClientOrderID: "a", Symbol: "BTC", Side: "buy"},
		"amount negativo":        buy("b", "-1.00"),
		"amount zero":            buy("c", "0"),
		"amount com 3 casas":     buy("d", "1.234"),
		"amount que não é valor": buy("e", "cem"),
		"venda sem quantity":     {ClientOrderID: "f", Symbol: "BTC", Side: "sell"},
		"side desconhecido":      {ClientOrderID: "g", Symbol: "BTC", Side: "hold", Amount: ptr("1.00")},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ex.Execute(t.Context(), req)
			assert.ErrorIs(t, err, ErrInvalid)
		})
	}

	_, err := ex.Execute(t.Context(), OrderRequest{ClientOrderID: "h", Symbol: "DOGE", Side: "buy", Amount: ptr("1.00")})
	assert.ErrorIs(t, err, ErrUnknownSymbol)
}

func TestPriceMovesInSmallSteps(t *testing.T) {
	ex := New(Config{})
	quote, err := ex.Quote("BTC")
	require.NoError(t, err)
	previous := dec(t, quote.Price)
	for range 100 {
		quote, err := ex.Quote("BTC")
		require.NoError(t, err)
		next := dec(t, quote.Price)
		change := next.Sub(previous).Abs().Div(previous)
		assert.True(t, change.LessThan(dec(t, "0.001")), "passo de %s", change)
		previous = next
	}
	_, err = ex.Quote("DOGE")
	assert.ErrorIs(t, err, ErrUnknownSymbol)
}

// Uma ordem que falhou e deu certo na nova tentativa é lembrada uma vez só.
// Se o id ficasse repetido na lista de descarte, a execução válida seria
// esquecida antes da hora.
func TestFailedOrderIsRememberedOnce(t *testing.T) {
	ex := New(Config{FailureRate: 1})
	_, err := ex.Execute(t.Context(), buy("order-1", "100.00"))
	require.ErrorIs(t, err, ErrUnavailable)
	assert.Empty(t, ex.orders, "a ordem que falhou não fica guardada")
	assert.Empty(t, ex.oldest)

	ex.cfg.FailureRate = 0
	first, err := ex.Execute(t.Context(), buy("order-1", "100.00"))
	require.NoError(t, err)
	again, err := ex.Execute(t.Context(), buy("order-1", "100.00"))
	require.NoError(t, err)

	assert.Equal(t, first, again)
	assert.Equal(t, []string{"order-1"}, ex.oldest)
}

// Comprar uma quantidade exata é como se desfaz uma venda: a quantidade não
// muda, e a taxa entra por cima do valor.
func TestBuyByQuantityBuysExactlyThatQuantity(t *testing.T) {
	ex := New(Config{})
	got, err := ex.Execute(t.Context(), OrderRequest{
		ClientOrderID: "buy-qty-1", Symbol: "ETH", Side: "buy", Quantity: ptr("0.5"),
	})
	require.NoError(t, err)

	assert.Equal(t, "0.5", got.Quantity)
	assert.Equal(t, dec(t, "0.5").Mul(dec(t, got.Price)).Round(2).StringFixed(2), got.Amount)
	assert.Equal(t, dec(t, got.Amount).Mul(dec(t, feeRate)).Round(2).StringFixed(2), got.Fee)
}

func TestBuyNeedsExactlyOneOfAmountAndQuantity(t *testing.T) {
	ex := New(Config{})
	_, err := ex.Execute(t.Context(), OrderRequest{ClientOrderID: "x-1", Symbol: "BTC", Side: "buy"})
	require.ErrorIs(t, err, ErrInvalid)
	_, err = ex.Execute(t.Context(), OrderRequest{
		ClientOrderID: "x-2", Symbol: "BTC", Side: "buy", Amount: ptr("10.00"), Quantity: ptr("1"),
	})
	require.ErrorIs(t, err, ErrInvalid)
}

// Find devolve o que aconteceu com um pedido, sem executar nada.
func TestFindReturnsTheExecutionWithoutExecuting(t *testing.T) {
	ex := New(Config{})
	_, err := ex.Find(t.Context(), "order-1")
	require.ErrorIs(t, err, ErrNotFound, "pedido que nunca chegou")
	assert.Empty(t, ex.orders, "consultar não cria o pedido")

	done, err := ex.Execute(t.Context(), buy("order-1", "100.00"))
	require.NoError(t, err)
	found, err := ex.Find(t.Context(), "order-1")
	require.NoError(t, err)
	assert.Equal(t, done, found)
}

// Um pedido em andamento, cuja resposta quem pediu desistiu de esperar, é
// encontrado depois: Find espera ele terminar.
func TestFindWaitsForAnOrderInFlight(t *testing.T) {
	ex := New(Config{Latency: 100 * time.Millisecond})

	impatient, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	_, err := ex.Execute(impatient, buy("order-1", "100.00"))
	require.ErrorIs(t, err, context.DeadlineExceeded)

	found, err := ex.Find(t.Context(), "order-1")
	require.NoError(t, err)
	assert.Equal(t, "order-1", found.ClientOrderID)
}

func TestFindDoesNotKnowAFailedOrder(t *testing.T) {
	ex := New(Config{FailureRate: 1})
	_, err := ex.Execute(t.Context(), buy("order-1", "100.00"))
	require.ErrorIs(t, err, ErrUnavailable)

	_, err = ex.Find(t.Context(), "order-1")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestPricesListsEveryAssetInOrder(t *testing.T) {
	ex := New(Config{})

	first, second := ex.Prices(), ex.Prices()
	require.Len(t, first, 3)
	assert.Equal(t, "BTC", first[0].Symbol)
	assert.Equal(t, "ETH", first[1].Symbol)
	// Depois dos ativos, a cotação do dólar em reais, com quatro casas.
	assert.Equal(t, "USD", first[2].Symbol)
	assert.Regexp(t, `^[0-9]+\.[0-9]{4}$`, first[2].Price)
	for i := range first {
		before := decimal.RequireFromString(first[i].Price)
		after := decimal.RequireFromString(second[i].Price)
		assert.True(t, before.IsPositive(), first[i].Symbol)
		assert.False(t, first[i].At.IsZero(), first[i].Symbol)
		// O preço anda a cada consulta, no máximo 0,05% para cada lado.
		change := after.Sub(before).Div(before).Abs()
		assert.True(t, change.LessThanOrEqual(decimal.RequireFromString("0.0006")), first[i].Symbol)
	}
}

func TestTheDollarIsQuotedButNotTraded(t *testing.T) {
	ex := New(Config{})

	_, err := ex.Quote("USD")
	assert.ErrorIs(t, err, ErrUnknownSymbol)
	amount := "100.00"
	_, err = ex.Execute(context.Background(), OrderRequest{ClientOrderID: "usd-1", Symbol: "USD", Side: "buy", Amount: &amount})
	assert.ErrorIs(t, err, ErrUnknownSymbol)
}

func TestRealQuotesReplaceTheSimulatedPrice(t *testing.T) {
	ex := New(Config{})
	before := ex.Prices()
	assert.Equal(t, exchangeapi.SourceSimulated, before[0].Source, "sem cotação real, o preço é simulado")

	at := time.Date(2026, 11, 16, 22, 0, 0, 0, time.UTC)
	ex.Apply([]feed.Quote{
		{Symbol: "BTC", Price: decimal.RequireFromString("378000.12"), At: at, Source: feed.SourceBinance},
		{Symbol: "USD", Price: decimal.RequireFromString("5.78385"), At: at, Source: feed.SourceAwesomeAPI},
		{Symbol: "XRP", Price: decimal.RequireFromString("12"), At: at, Source: feed.SourceBinance},
	})

	for range 3 { // o preço real não anda sozinho a cada leitura
		prices := ex.Prices()
		require.Len(t, prices, 3, "um símbolo desconhecido é ignorado")
		assert.Equal(t, exchangeapi.Price{Symbol: "BTC", Price: "378000.12", At: at, Source: feed.SourceBinance}, prices[0])
		assert.Equal(t, exchangeapi.SourceSimulated, prices[1].Source, "o ETH segue simulado até chegar a cotação dele")
		assert.Equal(t, exchangeapi.Price{Symbol: "USD", Price: "5.7839", At: at, Source: feed.SourceAwesomeAPI}, prices[2])
	}

	// A ordem é executada ao preço real que a corretora mostra.
	amount := "100.00"
	execution, err := ex.Execute(context.Background(), OrderRequest{ClientOrderID: "real-1", Symbol: "BTC", Side: "buy", Amount: &amount})
	require.NoError(t, err)
	assert.Equal(t, "378000.12", execution.Price)
}
