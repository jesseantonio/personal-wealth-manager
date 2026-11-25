//go:build integration

package quotes

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/contracts/exchangeapi"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/db"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/testenv"
	"github.com/jesseantonio/personal-wealth-manager/services/collector/migrations"
)

// noon é uma hora já passada: as cotações de teste nunca estão no futuro.
var noon = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

func newCollector(t *testing.T) *Collector {
	t.Helper()
	pool := testenv.Postgres(t)
	require.NoError(t, db.Migrate(context.Background(), pool, migrations.FS))
	return &Collector{Pool: pool, Reg: envelope.Default, Log: testenv.Logger(t), SourceName: "exchange-sim"}
}

func quote(symbol, price string, at time.Time) exchangeapi.Price {
	return exchangeapi.Price{Symbol: symbol, Price: price, At: at}
}

// count devolve o resultado de um SELECT count(*).
func count(t *testing.T, c *Collector, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, c.Pool.QueryRow(context.Background(), query, args...).Scan(&n))
	return n
}

func TestStorePublishesEachNewQuoteOnce(t *testing.T) {
	c := newCollector(t)
	ctx := context.Background()
	prices := []exchangeapi.Price{quote("BTC", "612340.00", noon), quote("ETH", "21800.00", noon)}

	published, err := c.Store(ctx, prices)
	require.NoError(t, err)
	assert.Equal(t, 2, published)

	// A mesma coleta de novo (o serviço reiniciou, ou há outra réplica): nada
	// muda e nada é publicado.
	published, err = c.Store(ctx, prices)
	require.NoError(t, err)
	assert.Equal(t, 0, published)
	assert.Equal(t, 2, count(t, c, `SELECT count(*) FROM outbox WHERE subject = 'evt.market.price.updated'`))

	var (
		price    string
		quotedAt time.Time
	)
	require.NoError(t, c.Pool.QueryRow(ctx,
		`SELECT envelope->'payload'->>'price', (envelope->'payload'->>'quotedAt')::timestamptz
		   FROM outbox WHERE envelope->'payload'->>'symbol' = 'BTC'`).Scan(&price, &quotedAt))
	assert.Equal(t, "612340.00", price)
	assert.True(t, quotedAt.Equal(noon))
}

func TestStoreKeepsTheMostRecentQuote(t *testing.T) {
	c := newCollector(t)
	ctx := context.Background()

	_, err := c.Store(ctx, []exchangeapi.Price{quote("BTC", "612000.00", noon)})
	require.NoError(t, err)

	// Uma cotação mais antiga, chegando depois, não vale mais.
	published, err := c.Store(ctx, []exchangeapi.Price{quote("BTC", "600000.00", noon.Add(-time.Minute))})
	require.NoError(t, err)
	assert.Equal(t, 0, published)

	// O mesmo preço, num instante mais novo, é novidade: a data da cotação anda.
	published, err = c.Store(ctx, []exchangeapi.Price{quote("BTC", "612000.00", noon.Add(time.Minute))})
	require.NoError(t, err)
	assert.Equal(t, 1, published)

	var (
		price    string
		quotedAt time.Time
	)
	require.NoError(t, c.Pool.QueryRow(ctx,
		`SELECT trim_scale(price)::text, quoted_at FROM quote_latest WHERE symbol = 'BTC'`).Scan(&price, &quotedAt))
	assert.Equal(t, "612000", price)
	assert.True(t, quotedAt.Equal(noon.Add(time.Minute)))
}

func TestStoreDropsInvalidItemsAndKeepsTheOthers(t *testing.T) {
	c := newCollector(t)

	published, err := c.Store(context.Background(), []exchangeapi.Price{
		quote("BTC", "-1.00", noon),
		quote("btc", "100.00", noon),
		quote("ETH", "cem", noon),
		quote("XRP", "3.10", time.Time{}),
		quote("SOL", "900.00", time.Now().Add(time.Hour)), // o relógio da fonte está adiantado
		quote("ETH", "21800.00", noon),
	})
	require.NoError(t, err)
	assert.Equal(t, 1, published, "só a cotação válida")
	assert.Equal(t, 1, count(t, c, `SELECT count(*) FROM quote_latest`))
}

func TestStoreKeepsWhereEachQuoteCameFrom(t *testing.T) {
	c := newCollector(t)
	ctx := context.Background()

	_, err := c.Store(ctx, []exchangeapi.Price{
		{Symbol: "BTC", Price: "378000.00", At: noon, Source: "binance"},
		{Symbol: "USD", Price: "5.7838", At: noon, Source: "awesomeapi"},
		quote("ETH", "10600.00", noon), // sem fonte: a própria corretora
	})
	require.NoError(t, err)

	rows, err := c.Pool.Query(ctx, `SELECT symbol || ':' || source FROM quote_latest ORDER BY symbol`)
	require.NoError(t, err)
	var got []string
	for rows.Next() {
		var row string
		require.NoError(t, rows.Scan(&row))
		got = append(got, row)
	}
	assert.Equal(t, []string{"BTC:binance", "ETH:exchange-sim", "USD:awesomeapi"}, got)
	assert.Equal(t, 1, count(t, c, `SELECT count(*) FROM outbox WHERE envelope->'payload'->>'source' = 'binance'`))
}
