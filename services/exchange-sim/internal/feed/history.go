package feed

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/jesseantonio/personal-wealth-manager/contracts/exchangeapi"
)

// O histórico diário que a corretora mostra (ADR-037): os fechamentos de cada
// dia, em reais, do primeiro dia do par em reais na Binance até ontem (o dia
// de hoje ainda não fechou). É a base do backtest da estratégia DCA.

// HistoryStart é o primeiro dia do histórico: o BTCBRL e o ETHBRL começaram
// na Binance em outubro de 2020.
var HistoryStart = time.Date(2020, 10, 13, 0, 0, 0, 0, time.UTC)

// History busca o histórico diário de um ativo negociado.
type History interface {
	History(ctx context.Context, symbol string) (exchangeapi.History, error)
}

// ErrUnknownSymbol é um ativo sem histórico.
var ErrUnknownSymbol = fmt.Errorf("ativo sem histórico")

// historyPairs é o par em reais de cada ativo.
var historyPairs = map[string]string{"BTC": "BTCBRL", "ETH": "ETHBRL"}

const (
	// maxHistoryResponse limita uma página de candles: 1000 dias têm uns 200 KB.
	maxHistoryResponse = 1 << 20
	// klinesPage é o máximo de candles por pedido na Binance.
	klinesPage = 1000
	// historyTTL é por quanto tempo o histórico fica guardado: ele só muda
	// uma vez por dia, quando um dia fecha.
	historyTTL = time.Hour
)

// BinanceHistory busca os candles diários de cada par em reais, em páginas.
type BinanceHistory struct {
	binance *Binance

	mu    sync.Mutex
	cache map[string]cached // um por ativo negociado: no máximo len(historyPairs)
}

type cached struct {
	history exchangeapi.History
	at      time.Time
}

// NewBinanceHistory cria o cliente do histórico em baseURL (BINANCE_URL).
func NewBinanceHistory(baseURL string) *BinanceHistory {
	b := NewBinance(baseURL)
	b.http = &http.Client{Timeout: 3 * timeout} // três páginas, no pior caso
	return &BinanceHistory{binance: b, cache: map[string]cached{}}
}

// History implementa History.
func (h *BinanceHistory) History(ctx context.Context, symbol string) (exchangeapi.History, error) {
	pair, ok := historyPairs[symbol]
	if !ok {
		return exchangeapi.History{}, fmt.Errorf("%w: %s", ErrUnknownSymbol, symbol)
	}
	now := h.binance.now().UTC()
	h.mu.Lock()
	hit, found := h.cache[symbol]
	h.mu.Unlock()
	if found && now.Sub(hit.at) < historyTTL {
		return hit.history, nil
	}

	out := exchangeapi.History{Symbol: symbol, Currency: "BRL", Source: SourceBinance}
	start := HistoryStart.UnixMilli()
	for {
		address := fmt.Sprintf("%s/api/v3/klines?symbol=%s&interval=1d&startTime=%d&limit=%d",
			h.binance.baseURL, pair, start, klinesPage)
		var candles [][]json.RawMessage
		if err := getJSONLimit(ctx, h.binance.http, address, maxHistoryResponse, &candles); err != nil {
			return exchangeapi.History{}, err
		}
		for _, candle := range candles {
			day, closePrice, closeTime, err := readCandle(candle)
			if err != nil {
				return exchangeapi.History{}, fmt.Errorf("candle ilegível de %s: %w", pair, err)
			}
			if closeTime.After(now) {
				continue // o dia de hoje ainda não fechou
			}
			out.Closes = append(out.Closes, exchangeapi.DailyClose{Day: day, Close: closePrice})
		}
		if len(candles) < klinesPage {
			break
		}
		// O próximo pedido começa no dia seguinte ao último candle.
		last := out.Closes[len(out.Closes)-1].Day
		next, _ := time.Parse(time.DateOnly, last)
		start = next.AddDate(0, 0, 1).UnixMilli()
	}
	if len(out.Closes) == 0 {
		return exchangeapi.History{}, fmt.Errorf("a Binance não devolveu nenhum dia de %s", pair)
	}
	h.mu.Lock()
	h.cache[symbol] = cached{history: out, at: now}
	h.mu.Unlock()
	return out, nil
}

// readCandle lê o dia (pela abertura), o fechamento e a hora de fechamento de
// um candle: [abertura, open, high, low, close, volume, fechamento, ...].
func readCandle(candle []json.RawMessage) (day, closePrice string, closeTime time.Time, err error) {
	if len(candle) < 7 {
		return "", "", time.Time{}, fmt.Errorf("%d campos", len(candle))
	}
	var openMs, closeMs int64
	var raw string
	if err = json.Unmarshal(candle[0], &openMs); err != nil {
		return
	}
	if err = json.Unmarshal(candle[4], &raw); err != nil {
		return
	}
	if err = json.Unmarshal(candle[6], &closeMs); err != nil {
		return
	}
	price, err := decimal.NewFromString(raw)
	if err != nil || !price.IsPositive() {
		return "", "", time.Time{}, fmt.Errorf("fechamento %q", raw)
	}
	return time.UnixMilli(openMs).UTC().Format(time.DateOnly), price.StringFixed(2),
		time.UnixMilli(closeMs).UTC(), nil
}

// SimulatedHistory inventa um histórico, sem internet: é o dos cenários de
// falha e dos testes. É determinístico: o mesmo dia tem sempre o mesmo
// fechamento, então o backtest dá o mesmo resultado em qualquer máquina.
type SimulatedHistory struct {
	Now func() time.Time
}

// Os parâmetros do passeio de cada ativo: o preço do primeiro dia, a
// tendência e a amplitude do movimento diário, em milésimos.
var simulatedWalk = map[string]struct {
	start        string
	drift, swing int64
}{
	"BTC": {start: "63606.00", drift: 1, swing: 34},
	"ETH": {start: "2237.00", drift: 1, swing: 45},
}

// History implementa History.
func (s SimulatedHistory) History(_ context.Context, symbol string) (exchangeapi.History, error) {
	walk, ok := simulatedWalk[symbol]
	if !ok {
		return exchangeapi.History{}, fmt.Errorf("%w: %s", ErrUnknownSymbol, symbol)
	}
	today := s.Now().UTC().Truncate(24 * time.Hour)
	out := exchangeapi.History{Symbol: symbol, Currency: "BRL", Source: exchangeapi.SourceSimulated}
	price := decimal.RequireFromString(walk.start)
	thousand := decimal.NewFromInt(1000)
	for day := HistoryStart; day.Before(today); day = day.AddDate(0, 0, 1) {
		label := day.Format(time.DateOnly)
		// Um número de -1000 a 1000, sempre o mesmo para o ativo e o dia.
		hash := fnv.New64a()
		_, _ = hash.Write([]byte(symbol + label))
		step := int64(hash.Sum64()%2001) - 1000
		// Movimento do dia: tendência mais até ±swing milésimos.
		change := decimal.NewFromInt(walk.drift*1000 + walk.swing*step).Div(thousand.Mul(thousand))
		price = price.Mul(decimal.NewFromInt(1).Add(change)).Round(2)
		out.Closes = append(out.Closes, exchangeapi.DailyClose{Day: label, Close: price.StringFixed(2)})
	}
	return out, nil
}
