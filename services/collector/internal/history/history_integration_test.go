//go:build integration

package history

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/contracts/exchangeapi"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/db"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/testenv"
	"github.com/jesseantonio/personal-wealth-manager/services/collector/migrations"
)

func newCollector(t *testing.T) *Collector {
	t.Helper()
	pool := testenv.Postgres(t)
	require.NoError(t, db.Migrate(context.Background(), pool, migrations.FS))
	return &Collector{Pool: pool, Reg: envelope.Default, Log: testenv.Logger(t)}
}

func history(source string, closes ...string) exchangeapi.History {
	h := exchangeapi.History{Symbol: "BTC", Currency: "BRL", Source: source}
	days := []string{"2026-11-14", "2026-11-15", "2026-11-16", "2026-11-17"}
	for i, c := range closes {
		h.Closes = append(h.Closes, exchangeapi.DailyClose{Day: days[i], Close: c})
	}
	return h
}

// published devolve os históricos publicados na outbox, na ordem.
func published(t *testing.T, c *Collector) []map[string]any {
	t.Helper()
	rows, err := c.Pool.Query(context.Background(),
		`SELECT envelope->'payload' FROM outbox WHERE subject = 'evt.market.history.updated' ORDER BY id`)
	require.NoError(t, err)
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var raw []byte
		require.NoError(t, rows.Scan(&raw))
		var p map[string]any
		require.NoError(t, json.Unmarshal(raw, &p))
		out = append(out, p)
	}
	return out
}

func TestStorePublishesTheWholeHistoryOnlyWhenItChanges(t *testing.T) {
	c := newCollector(t)
	ctx := context.Background()

	changed, err := c.Store(ctx, history("binance", "360000.00", "365000.50", "370212.00"))
	require.NoError(t, err)
	assert.Equal(t, 3, changed)
	changed, err = c.Store(ctx, history("binance", "360000.00", "365000.50", "370212.00"))
	require.NoError(t, err)
	assert.Equal(t, 0, changed, "o mesmo histórico não é publicado de novo")
	require.Len(t, published(t, c), 1)

	// Um dia fechou: o evento leva o histórico inteiro, até o dia novo.
	changed, err = c.Store(ctx, history("binance", "360000.00", "365000.50", "370212.00", "371000.00"))
	require.NoError(t, err)
	assert.Equal(t, 1, changed)
	events := published(t, c)
	require.Len(t, events, 2)
	assert.Equal(t, "2026-11-17", events[1]["through"])
	assert.Len(t, events[1]["closes"], 4)

	// Outra fonte, com menos dias: os que sumiram saem.
	changed, err = c.Store(ctx, history("simulated", "1.00", "2.00"))
	require.NoError(t, err)
	assert.Equal(t, 4, changed, "dois trocados e dois apagados")
	var days int
	require.NoError(t, c.Pool.QueryRow(ctx, `SELECT count(*) FROM price_daily WHERE symbol = 'BTC'`).Scan(&days))
	assert.Equal(t, 2, days)
}

func TestStoreRefusesABrokenHistory(t *testing.T) {
	c := newCollector(t)
	for name, h := range map[string]exchangeapi.History{
		"preço inválido": history("binance", "360000.00", "-1"),
		"dias fora de ordem": {Symbol: "BTC", Currency: "BRL", Source: "binance", Closes: []exchangeapi.DailyClose{
			{Day: "2026-11-15", Close: "1.00"}, {Day: "2026-11-14", Close: "1.00"}}},
		"vazio": {Symbol: "BTC", Currency: "BRL", Source: "binance"},
	} {
		_, err := c.Store(context.Background(), h)
		assert.ErrorIs(t, err, ErrInvalid, name)
	}
	assert.Empty(t, published(t, c), "nada é publicado")
}
