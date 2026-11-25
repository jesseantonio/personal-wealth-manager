package execution

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/services/trading/internal/exchange"
)

// O order.executed v2 leva o total que a ordem movimentou na conta (ADR-038):
// com a taxa somada na compra e descontada na venda.
func TestExecutedV2CarriesTheTotalWithTheFee(t *testing.T) {
	result := exchange.Execution{
		ExchangeOrderID: "ex-1", Quantity: "0.00026432", Price: "377950.35",
		Amount: "99.90", Fee: "0.10", ExecutedAt: time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC),
	}
	for side, total := range map[messages.OrderExecutionRequestedV1Side]string{
		messages.OrderExecutionRequestedV1SideBuy:  "100.00",
		messages.OrderExecutionRequestedV1SideSell: "99.80",
	} {
		p := messages.OrderExecutionRequestedV1{
			OrderID: "0193a1c4-71aa-7c41-9f0a-3b5d2e8c1f77", AccountID: "0193a1c4-0000-7000-8000-000000000001",
			Symbol: "BTC", Side: side,
		}
		env, err := executedV2(p, result, "notes/x.json", p.OrderID, envelope.Default)
		require.NoError(t, err)
		assert.Equal(t, 2, env.Version)
		assert.Equal(t, "evt.order.executed.v2", env.Subject)
		var payload messages.OrderExecutedV2
		require.NoError(t, json.Unmarshal(env.Payload, &payload))
		assert.Equal(t, total, payload.Total, string(side))
		assert.Equal(t, "BRL", payload.Currency)
		assert.Equal(t, "99.90", payload.Amount, "o valor da execução é o mesmo da v1")
	}
}
