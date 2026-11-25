package ledger

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/contracts"
)

// O que a API aceita precisa caber nos contratos das mensagens. Se um schema
// ficar mais apertado e a validação daqui não acompanhar, o pedido passaria na
// API e falharia ao montar o evento, com 500 em vez de 422.
func TestLimitsMatchTheMessageContracts(t *testing.T) {
	type property struct {
		MaxLength int      `json:"maxLength"`
		Enum      []string `json:"enum"`
	}
	properties := func(file string) map[string]property {
		raw, err := contracts.Schemas.ReadFile("messages/" + file)
		require.NoError(t, err)
		var schema struct {
			Properties map[string]property `json:"properties"`
		}
		require.NoError(t, json.Unmarshal(raw, &schema))
		return schema.Properties
	}

	account := properties("balance.updated.v1.schema.json")
	assert.Equal(t, account["name"].MaxLength, maxName)
	assert.Equal(t, account["institution"].MaxLength, maxName)
	for accountType := range trackingByType {
		assert.Contains(t, account["type"].Enum, accountType)
	}

	entry := properties("transaction.recorded.v1.schema.json")
	assert.Equal(t, entry["category"].MaxLength, maxCategory)
	assert.Equal(t, entry["description"].MaxLength, maxDescription)
	assert.ElementsMatch(t, entry["kind"].Enum, []string{kindIncome, kindExpense, kindTransferIn, kindTransferOut})
}
