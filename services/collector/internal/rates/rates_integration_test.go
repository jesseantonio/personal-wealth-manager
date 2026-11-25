//go:build integration

package rates

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/db"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/testenv"
	"github.com/jesseantonio/personal-wealth-manager/services/collector/migrations"
)

func newCollector(t *testing.T) *Collector {
	t.Helper()
	pool := testenv.Postgres(t)
	require.NoError(t, db.Migrate(context.Background(), pool, migrations.FS))
	return &Collector{Pool: pool, Reg: envelope.Default, Log: testenv.Logger(t), Source: Fixture{}}
}

func events(t *testing.T, c *Collector) int {
	t.Helper()
	var n int
	require.NoError(t, c.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM outbox WHERE subject = 'evt.market.rate.updated'`).Scan(&n))
	return n
}

func TestStorePublishesTheFixtureOnce(t *testing.T) {
	c := newCollector(t)
	ctx := context.Background()
	rates, err := c.Source.Fetch(ctx)
	require.NoError(t, err)

	published, err := c.Store(ctx, rates)
	require.NoError(t, err)
	assert.Equal(t, 24, published)

	// Buscar de novo os mesmos dados (todo dia, ou a cada reinício) não publica nada.
	published, err = c.Store(ctx, rates)
	require.NoError(t, err)
	assert.Equal(t, 0, published)
	assert.Equal(t, 24, events(t, c))
}

func TestStorePublishesACorrectedRate(t *testing.T) {
	c := newCollector(t)
	ctx := context.Background()

	_, err := c.Store(ctx, []Rate{{Index: IPCA, Month: "2026-10", Rate: "0.38"}})
	require.NoError(t, err)
	published, err := c.Store(ctx, []Rate{
		{Index: IPCA, Month: "2026-10", Rate: "0.41"},    // o índice foi revisado
		{Index: IPCA, Month: "2026-10", Rate: "0.410"},   // o mesmo valor, escrito de outro jeito
		{Index: "selic", Month: "2026-10", Rate: "1.00"}, // inválida: descartada
	})
	require.NoError(t, err)
	assert.Equal(t, 1, published)

	var rate, source string
	require.NoError(t, c.Pool.QueryRow(ctx,
		`SELECT trim_scale(rate)::text, source FROM index_rate WHERE index_name = 'ipca'`).Scan(&rate, &source))
	assert.Equal(t, "0.41", rate)
	assert.Equal(t, "fixture", source)
	assert.Equal(t, 2, events(t, c))
}
