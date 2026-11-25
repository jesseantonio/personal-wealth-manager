// Package exchangeapi tem os tipos da API HTTP da corretora. São usados pelos
// dois lados da chamada: a corretora simulada (servidor) e o Trading Engine
// e o Collector (clientes). Um campo mudado aqui muda em todos ao mesmo tempo.
//
// A descrição completa da API está em contracts/http/exchange-sim.openapi.yaml.
package exchangeapi

import (
	"net/http"
	"time"
)

// Status com que a corretora recusa um pedido de vez.
const (
	// StatusMalformed: o corpo não é o JSON esperado.
	StatusMalformed = http.StatusBadRequest
	// StatusInvalid: o pedido é inválido ou o ativo não é negociado.
	StatusInvalid = http.StatusUnprocessableEntity
)

// Rejected diz se o status de uma resposta significa que a corretora recusou
// o pedido de vez: repetir a chamada não muda o resultado. Qualquer outro
// status diferente de 200 (um 5xx, ou um 4xx de um proxy no caminho) é falha
// passageira, e vale tentar de novo.
func Rejected(status int) bool {
	return status == StatusMalformed || status == StatusInvalid
}

// OrderRequest é o corpo de POST /orders.
type OrderRequest struct {
	// ClientOrderID identifica o pedido. Repetir o mesmo id devolve a mesma
	// execução, sem executar de novo: é o que deixa a chamada segura para repetir.
	ClientOrderID string `json:"clientOrderId"`
	Symbol        string `json:"symbol"`
	Side          string `json:"side"`
	// Amount é o valor em reais a gastar, com a taxa incluída. Só na compra.
	Amount *string `json:"amount,omitempty"`
	// Quantity é a quantidade exata do ativo. Obrigatória na venda. Na compra,
	// substitui Amount (é como se desfaz uma venda).
	Quantity *string `json:"quantity,omitempty"`
}

// SourceSimulated é a fonte de um preço simulado pela própria corretora, que
// ela usa enquanto não recebe nenhuma cotação real (sem internet, ou nos
// cenários de falha).
const SourceSimulated = "simulated"

// Price é o preço de um ativo (ou, no símbolo USD, a cotação do dólar).
type Price struct {
	Symbol string `json:"symbol"`
	// Price é o preço atual, em reais. Decimal em texto.
	Price string    `json:"price"`
	At    time.Time `json:"at"`
	// Source é de onde veio o preço: "binance", "awesomeapi" ou "simulated".
	Source string `json:"source,omitempty"`
}

// DailyClose é o fechamento de um dia (UTC), em reais.
type DailyClose struct {
	Day   string `json:"day"`   // AAAA-MM-DD
	Close string `json:"close"` // decimal em texto
}

// History é a resposta de GET /history/{symbol}: os fechamentos diários de um
// ativo negociado, do mais antigo ao último dia fechado (ADR-037).
type History struct {
	Symbol   string       `json:"symbol"`
	Currency string       `json:"currency"`
	Source   string       `json:"source"`
	Closes   []DailyClose `json:"closes"`
}

// Prices é a resposta de GET /prices: o preço atual de todos os ativos que a
// corretora negocia, em ordem de símbolo.
type Prices struct {
	Prices []Price `json:"prices"`
}

// Execution é a resposta de uma ordem executada. Os valores são decimais em texto.
type Execution struct {
	ExchangeOrderID string    `json:"exchangeOrderId"`
	ClientOrderID   string    `json:"clientOrderId"`
	Symbol          string    `json:"symbol"`
	Side            string    `json:"side"`
	Quantity        string    `json:"quantity"`
	Price           string    `json:"price"`
	Amount          string    `json:"amount"`
	Fee             string    `json:"fee"`
	ExecutedAt      time.Time `json:"executedAt"`
}
