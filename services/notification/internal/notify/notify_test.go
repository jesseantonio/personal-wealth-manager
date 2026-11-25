package notify

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
)

func TestExecutedText(t *testing.T) {
	text := executedText(messages.OrderExecutedV2{
		Side: messages.OrderExecutedV2SideSell, Symbol: "ETH",
		Quantity: "0.01", Price: "21800.00", Amount: "218.00", Fee: "0.22", Total: "217.78", Currency: "BRL",
	})
	assert.Equal(t,
		"Ordem de venda executada: 0.01 ETH a R$ 21800.00 (valor R$ 218.00, taxa R$ 0.22; R$ 217.78 entraram na conta).",
		text)
	text = executedText(messages.OrderExecutedV2{
		Side: messages.OrderExecutedV2SideBuy, Symbol: "BTC",
		Quantity: "0.0002", Price: "378000.00", Amount: "99.90", Fee: "0.10", Total: "100.00", Currency: "BRL",
	})
	assert.Contains(t, text, "R$ 100.00 saíram da conta")
}

func TestFailedTextExplainsTheReason(t *testing.T) {
	for reason, want := range map[messages.OrderFailedV1Reason]string{
		messages.OrderFailedV1ReasonExchangeRejected:    "a corretora recusou o pedido",
		messages.OrderFailedV1ReasonExpired:             "o prazo venceu antes da execução",
		messages.OrderFailedV1ReasonExchangeUnavailable: "a corretora não respondeu em 5 tentativas",
	} {
		text := failedText(messages.OrderFailedV1{
			Side: messages.OrderFailedV1SideBuy, Symbol: "BTC", Reason: reason, Attempts: 5,
		})
		assert.Equal(t, "Ordem de compra de BTC não executada: "+want+".", text)
	}
}

// A compra devolve dinheiro; a venda, a quantidade do ativo.
func TestCompensatedTextSaysWhatCameBack(t *testing.T) {
	amount, quantity := "100.00", "0.005"

	buy := compensatedText(messages.OrderCompensatedV1{
		Side: messages.OrderCompensatedV1SideBuy, Symbol: "BTC",
		Reason: messages.OrderCompensatedV1ReasonTimeout, ReleasedAmount: &amount,
	})
	assert.Equal(t,
		"Ordem de compra de BTC cancelada (o prazo venceu sem resposta da corretora): R$ 100.00 voltaram para o saldo.", buy)

	sell := compensatedText(messages.OrderCompensatedV1{
		Side: messages.OrderCompensatedV1SideSell, Symbol: "ETH",
		Reason: messages.OrderCompensatedV1ReasonExecutionFailed, ReleasedQuantity: &quantity,
	})
	assert.Equal(t,
		"Ordem de venda de ETH cancelada (a execução falhou): 0.005 ETH voltaram para a carteira.", sell)
}

func TestReversedText(t *testing.T) {
	text := reversedText(messages.OrderReversedV1{
		Side: messages.OrderReversedV1SideBuy, Symbol: "BTC", Quantity: "0.00016",
		OriginalPrice: "612340.00", ReversalPrice: "612100.00", Result: "-0.24",
	})
	assert.Equal(t, "A compra de 0.00016 BTC foi executada depois do cancelamento e desfeita na corretora: "+
		"preço original R$ 612340.00, preço do estorno R$ 612100.00. Resultado: R$ -0.24.", text)
}

func TestSignalTextSaysWhatThePlanDid(t *testing.T) {
	raised := messages.StrategySignalRaisedV1{Symbol: "BTC", Amount: "500.00", DueOn: "2026-12-05",
		Status: messages.StrategySignalRaisedV1StatusAlerted}
	assert.Equal(t, "Plano DCA: hoje (2026-12-05) é dia de comprar R$ 500.00 de BTC.", signalText(raised))
	raised.Status = messages.StrategySignalRaisedV1StatusPending
	assert.Equal(t, "Plano DCA: compra de R$ 500.00 de BTC (data 2026-12-05) esperando a sua aprovação no painel.",
		signalText(raised))

	base := messages.StrategySignalDecidedV1{Symbol: "BTC", Amount: "500.00"}
	for status, want := range map[messages.StrategySignalDecidedV1Status]string{
		messages.StrategySignalDecidedV1StatusOrdered:   "Plano DCA: compra de R$ 500.00 de BTC aprovada; ordem enviada à corretora.",
		messages.StrategySignalDecidedV1StatusRejected:  "Plano DCA: compra de R$ 500.00 de BTC aprovada, mas não saiu: falta saldo na corretora.",
		messages.StrategySignalDecidedV1StatusDismissed: "Plano DCA: compra de R$ 500.00 de BTC dispensada.",
	} {
		p := base
		p.Status = status
		assert.Equal(t, want, decidedText(p))
	}
}
