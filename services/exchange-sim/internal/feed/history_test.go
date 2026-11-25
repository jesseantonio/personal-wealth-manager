package feed

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// candles monta n candles diários a partir de start, como a Binance.
func candles(start time.Time, n int) string {
	var rows []string
	for i := range n {
		open := start.AddDate(0, 0, i)
		closeAt := open.Add(24*time.Hour - time.Millisecond)
		rows = append(rows, fmt.Sprintf(`[%d,"1.0","2.0","0.5","%d.12345678","9.0",%d,"0",1,"0","0","0"]`,
			open.UnixMilli(), 1000+i, closeAt.UnixMilli()))
	}
	return "[" + strings.Join(rows, ",") + "]"
}

func TestBinanceHistoryPagesAndSkipsTheOpenDay(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "/api/v3/klines", r.URL.Path)
		assert.Equal(t, "BTCBRL", r.URL.Query().Get("symbol"))
		assert.Equal(t, "1d", r.URL.Query().Get("interval"))
		startMs, _ := strconv.ParseInt(r.URL.Query().Get("startTime"), 10, 64)
		start := time.UnixMilli(startMs).UTC()
		// 1000 dias na primeira página e 5 na segunda: o último ainda está aberto.
		n := klinesPage
		if !start.Equal(HistoryStart) {
			n = 5
		}
		_, _ = w.Write([]byte(candles(start, n)))
	}))
	defer server.Close()

	h := NewBinanceHistory(server.URL)
	last := HistoryStart.AddDate(0, 0, klinesPage+4) // o quinto dia da segunda página
	h.binance.now = func() time.Time { return last.Add(12 * time.Hour) }

	out, err := h.History(context.Background(), "BTC")
	require.NoError(t, err)
	assert.Equal(t, int32(2), calls.Load())
	assert.Len(t, out.Closes, klinesPage+4, "o dia de hoje, ainda aberto, fica de fora")
	assert.Equal(t, "2020-10-13", out.Closes[0].Day)
	assert.Equal(t, "1000.12", out.Closes[0].Close, "duas casas")
	assert.Equal(t, last.AddDate(0, 0, -1).Format(time.DateOnly), out.Closes[len(out.Closes)-1].Day)
	assert.Equal(t, SourceBinance, out.Source)

	_, err = h.History(context.Background(), "BTC")
	require.NoError(t, err)
	assert.Equal(t, int32(2), calls.Load(), "dentro de uma hora, o histórico vem do que foi guardado")

	_, err = h.History(context.Background(), "DOGE")
	assert.ErrorIs(t, err, ErrUnknownSymbol)
}

func TestSimulatedHistoryIsTheSameEveryDay(t *testing.T) {
	today := time.Date(2026, 11, 17, 15, 0, 0, 0, time.UTC)
	a, err := SimulatedHistory{Now: func() time.Time { return today }}.History(context.Background(), "BTC")
	require.NoError(t, err)
	b, err := SimulatedHistory{Now: func() time.Time { return today.AddDate(0, 0, 1) }}.History(context.Background(), "BTC")
	require.NoError(t, err)

	assert.Equal(t, "2020-10-13", a.Closes[0].Day)
	assert.Equal(t, "2026-11-16", a.Closes[len(a.Closes)-1].Day, "até ontem")
	assert.Equal(t, a.Closes, b.Closes[:len(a.Closes)], "um dia novo não muda os dias que já existiam")
	assert.Len(t, b.Closes, len(a.Closes)+1)
	for _, c := range a.Closes {
		require.Regexp(t, `^[0-9]+\.[0-9]{2}$`, c.Close)
	}
	_, err = SimulatedHistory{Now: time.Now}.History(context.Background(), "USD")
	assert.ErrorIs(t, err, ErrUnknownSymbol)
}
