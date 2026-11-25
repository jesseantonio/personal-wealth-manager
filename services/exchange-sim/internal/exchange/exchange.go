// Package exchange simula uma corretora: executa ordens ao preço do momento,
// com latência e taxa de falha configuráveis. É a dependência instável do
// sistema (requisito R5), e não faz parte da regra de negócio.
package exchange

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/jesseantonio/personal-wealth-manager/contracts/exchangeapi"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/money"
	"github.com/jesseantonio/personal-wealth-manager/services/exchange-sim/internal/feed"
)

var (
	// ErrInvalid indica um pedido malformado.
	ErrInvalid = errors.New("pedido inválido")
	// ErrUnknownSymbol indica um ativo que a corretora não negocia.
	ErrUnknownSymbol = errors.New("ativo desconhecido")
	// ErrUnavailable é a falha simulada: a corretora não executou a ordem.
	ErrUnavailable = errors.New("corretora indisponível")
	// ErrNotFound indica um pedido que a corretora não conhece: ele nunca
	// chegou, ou falhou.
	ErrNotFound = errors.New("pedido desconhecido")
)

// Config controla a instabilidade simulada.
type Config struct {
	// Latency é o tempo médio de resposta de uma ordem.
	Latency time.Duration
	// Jitter é a variação para mais ou para menos em torno de Latency.
	Jitter time.Duration
	// FailureRate é a fração das ordens que falham, de 0 a 1.
	FailureRate float64
}

// Os tipos da API são os mesmos que o Trading Engine usa como cliente.
type (
	// OrderRequest é um pedido de execução.
	OrderRequest = exchangeapi.OrderRequest
	// Execution é o resultado de uma ordem executada.
	Execution = exchangeapi.Execution
)

const (
	// feeRate é a taxa da corretora: 0,1% do valor.
	feeRate = "0.001"
	// maxOrders é quantas execuções a corretora lembra para a idempotência.
	maxOrders = 10_000
)

var clientOrderIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Exchange é a corretora simulada. Pode ser usada por várias goroutines.
type Exchange struct {
	cfg Config

	mu sync.Mutex
	// prices são os ativos negociados; fx, as moedas, cotadas em reais e não
	// negociadas (só aparecem em Prices).
	prices map[string]*quote
	fx     map[string]*quote
	orders map[string]*order
	oldest []string // ids das ordens executadas, na ordem, para descartar as mais antigas
}

// quote é o preço de um símbolo. Enquanto não chega nenhuma cotação real, o
// preço é simulado: anda um pouco a cada consulta. Depois da primeira cotação
// real, ele é o da fonte, e só muda quando ela manda outro.
type quote struct {
	price  decimal.Decimal
	places int32
	// source e at são da última cotação real; source vazio é preço simulado.
	source string
	at     time.Time
}

// current devolve o preço, a hora e a fonte de agora. Um preço simulado anda
// um passo a cada leitura. Quem chama já tem a trava.
func (q *quote) current() (decimal.Decimal, time.Time, string) {
	if q.source == "" {
		q.price = walk(q.price, q.places)
		return q.price, time.Now().UTC(), exchangeapi.SourceSimulated
	}
	return q.price, q.at, q.source
}

type order struct {
	done      chan struct{}
	execution Execution
	err       error
}

// New cria a corretora com os preços iniciais, perto dos de mercado. Eles só
// valem enquanto não chega a primeira cotação real (Apply).
func New(cfg Config) *Exchange {
	return &Exchange{
		cfg: cfg,
		prices: map[string]*quote{
			"BTC": {price: decimal.RequireFromString("378000.00"), places: 2},
			"ETH": {price: decimal.RequireFromString("10600.00"), places: 2},
		},
		fx: map[string]*quote{
			"USD": {price: decimal.RequireFromString("5.7800"), places: 4},
		},
		orders: map[string]*order{},
	}
}

// Apply passa a usar as cotações reais recebidas. Um símbolo que a corretora
// não conhece é ignorado.
func (e *Exchange) Apply(quotes []feed.Quote) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, in := range quotes {
		q, ok := e.prices[in.Symbol]
		if !ok {
			q, ok = e.fx[in.Symbol]
		}
		if !ok {
			continue
		}
		q.price, q.at, q.source = in.Price.Round(q.places), in.At.UTC(), in.Source
	}
}

// Quote devolve o preço atual de um ativo negociado, com a hora e a fonte.
func (e *Exchange) Quote(symbol string) (exchangeapi.Price, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	q, ok := e.prices[symbol]
	if !ok {
		return exchangeapi.Price{}, fmt.Errorf("%w: %s", ErrUnknownSymbol, symbol)
	}
	price, at, source := q.current()
	return exchangeapi.Price{Symbol: symbol, Price: price.StringFixed(q.places), At: at, Source: source}, nil
}

// Prices devolve o preço atual, em reais, de todos os ativos negociados, em
// ordem de símbolo, e depois a cotação das moedas (o dólar: quantos reais vale
// um dólar), cada um com a hora e a fonte dele.
func (e *Exchange) Prices() []exchangeapi.Price {
	e.mu.Lock()
	defer e.mu.Unlock()
	prices := make([]exchangeapi.Price, 0, len(e.prices)+len(e.fx))
	for _, group := range []map[string]*quote{e.prices, e.fx} {
		for _, symbol := range slices.Sorted(maps.Keys(group)) {
			q := group[symbol]
			price, at, source := q.current()
			prices = append(prices, exchangeapi.Price{
				Symbol: symbol, Price: price.StringFixed(q.places), At: at, Source: source,
			})
		}
	}
	return prices
}

// tick devolve o preço atual de um ativo negociado. Quem chama já tem a trava
// e já conferiu que o ativo existe.
func (e *Exchange) tick(symbol string) decimal.Decimal {
	price, _, _ := e.prices[symbol].current()
	return price
}

// walk anda um passo de até 0,05% para cada lado, com places casas decimais.
func walk(price decimal.Decimal, places int32) decimal.Decimal {
	step := decimal.NewFromFloat((rand.Float64() - 0.5) / 1000)
	return price.Mul(decimal.NewFromInt(1).Add(step)).Round(places)
}

// Execute executa a ordem, depois da latência simulada. Com a mesma
// ClientOrderID, devolve a execução já feita.
//
// A execução não é interrompida se quem pediu desistir de esperar: uma
// corretora de verdade também executa a ordem que recebeu. É isso que produz
// a "resposta tardia" do cenário F7.
func (e *Exchange) Execute(ctx context.Context, req OrderRequest) (Execution, error) {
	if err := validate(req); err != nil {
		return Execution{}, err
	}

	e.mu.Lock()
	if _, ok := e.prices[req.Symbol]; !ok {
		e.mu.Unlock()
		return Execution{}, fmt.Errorf("%w: %s", ErrUnknownSymbol, req.Symbol)
	}
	existing, found := e.orders[req.ClientOrderID]
	if !found {
		existing = &order{done: make(chan struct{})}
		e.orders[req.ClientOrderID] = existing
		go e.run(req, existing)
	}
	e.mu.Unlock()
	return existing.wait(ctx)
}

// wait espera a ordem terminar e devolve o resultado, ou o erro de ctx se
// quem pediu desistir antes.
func (o *order) wait(ctx context.Context) (Execution, error) {
	select {
	case <-o.done:
		return o.execution, o.err
	case <-ctx.Done():
		return Execution{}, ctx.Err()
	}
}

// Find devolve a execução do pedido, sem executar nada. Se o pedido ainda
// está em andamento, espera ele terminar.
//
// É como quem pediu descobre o que aconteceu com um pedido cuja resposta não
// chegou, quando já não quer mais que ele seja executado.
func (e *Exchange) Find(ctx context.Context, clientOrderID string) (Execution, error) {
	e.mu.Lock()
	existing, found := e.orders[clientOrderID]
	e.mu.Unlock()
	if !found {
		return Execution{}, ErrNotFound
	}

	execution, err := existing.wait(ctx)
	if errors.Is(err, ErrUnavailable) {
		// A ordem falhou e foi esquecida: para quem pergunta, ela não existe.
		return Execution{}, ErrNotFound
	}
	return execution, err
}

func (e *Exchange) run(req OrderRequest, o *order) {
	defer close(o.done)
	time.Sleep(e.latency())

	if rand.Float64() < e.cfg.FailureRate {
		// A ordem não foi executada: esquece o pedido, para uma nova
		// tentativa com o mesmo id poder dar certo.
		e.mu.Lock()
		delete(e.orders, req.ClientOrderID)
		e.mu.Unlock()
		o.err = ErrUnavailable
		return
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	// Execute já conferiu o ativo, e a lista de preços não diminui.
	o.execution = fill(req, e.tick(req.Symbol))

	// Só a ordem executada é lembrada. Uma que falhou já saiu de orders e não
	// entra aqui: se entrasse, a nova tentativa repetiria o id na lista, e o
	// descarte apagaria a execução válida antes da hora.
	e.oldest = append(e.oldest, req.ClientOrderID)
	if len(e.oldest) > maxOrders {
		delete(e.orders, e.oldest[0])
		e.oldest = e.oldest[1:]
	}
}

func (e *Exchange) latency() time.Duration {
	d := e.cfg.Latency
	if e.cfg.Jitter > 0 {
		d += time.Duration((rand.Float64()*2 - 1) * float64(e.cfg.Jitter))
	}
	return max(d, 0)
}

// fill calcula a execução ao preço dado.
//
// Na compra por valor, o valor pedido é o total a gastar, com a taxa
// incluída: a quantidade comprada cabe em (valor - taxa). Na venda e na
// compra por quantidade, a quantidade é exata e a taxa é sobre o valor.
func fill(req OrderRequest, price decimal.Decimal) Execution {
	rate := decimal.RequireFromString(feeRate)
	var quantity, amount, fee decimal.Decimal

	if req.Amount != nil {
		budget := decimal.RequireFromString(*req.Amount)
		fee = budget.Mul(rate).Round(2)
		quantity = budget.Sub(fee).Div(price).Truncate(8)
		amount = quantity.Mul(price).Round(2)
	} else {
		quantity = decimal.RequireFromString(*req.Quantity)
		amount = quantity.Mul(price).Round(2)
		fee = amount.Mul(rate).Round(2)
	}

	return Execution{
		ExchangeOrderID: "ex-" + uuid.NewString(),
		ClientOrderID:   req.ClientOrderID,
		Symbol:          req.Symbol,
		Side:            req.Side,
		Quantity:        quantity.String(),
		Price:           price.StringFixed(2),
		Amount:          amount.StringFixed(2),
		Fee:             fee.StringFixed(2),
		ExecutedAt:      time.Now().UTC().Truncate(time.Millisecond),
	}
}

func validate(req OrderRequest) error {
	if !clientOrderIDRe.MatchString(req.ClientOrderID) {
		return fmt.Errorf("%w: clientOrderId", ErrInvalid)
	}
	switch req.Side {
	case "buy":
		// Por valor (o caso comum) ou por quantidade (para desfazer uma venda).
		if (req.Amount == nil) == (req.Quantity == nil) {
			return fmt.Errorf("%w: na compra, informe amount ou quantity, um dos dois", ErrInvalid)
		}
	case "sell":
		if req.Quantity == nil || req.Amount != nil {
			return fmt.Errorf("%w: na venda, informe só quantity", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: side deve ser buy ou sell", ErrInvalid)
	}
	if req.Amount != nil {
		if _, err := money.Amount(*req.Amount); err != nil {
			return fmt.Errorf("%w: amount: %w", ErrInvalid, err)
		}
	}
	if req.Quantity != nil {
		if _, err := money.Quantity(*req.Quantity); err != nil {
			return fmt.Errorf("%w: quantity: %w", ErrInvalid, err)
		}
	}
	return nil
}
