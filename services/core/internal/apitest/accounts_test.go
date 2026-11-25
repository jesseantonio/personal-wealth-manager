//go:build integration

package apitest

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateAccount(t *testing.T) {
	a := newAPI(t)

	status, out, header := a.callFull("POST", "/api/accounts",
		body{"name": "  Conta corrente  ", "institution": "Banco X", "type": "checking"})
	require.Equal(t, http.StatusCreated, status, "%v", out)
	id := out["accountId"].(string)
	assert.Equal(t, "/api/accounts/"+id, header.Get("Location"))
	assert.Equal(t, "Conta corrente", out["name"], "os espaços das pontas saem")
	assert.Equal(t, "Banco X", out["institution"])
	assert.Equal(t, "transactions", out["trackingMode"])
	assert.Equal(t, "BRL", out["currency"])
	assert.Equal(t, "0.00", out["available"])
	assert.Equal(t, "0.00", out["reserved"])
	assert.EqualValues(t, 1, out["accountVersion"], "a conta nasce na versão 1")

	// O primeiro balance.updated sai na mesma transação da criação.
	events := a.events()
	require.Len(t, events, 1)
	assert.Equal(t, "evt.balance.updated", events[0].Subject)
	assert.Equal(t, id, events[0].CorrelationID)
	assert.Equal(t, "account_opened", events[0].Payload["reason"])
	assert.Equal(t, "Conta corrente", events[0].Payload["name"])
	assert.Equal(t, "0.00", events[0].Payload["available"])
	assert.EqualValues(t, 1, events[0].Payload["accountVersion"])
}

// O saldo inicial entra na criação: a conta nasce com ele, na versão 1, e não
// há lançamento nenhum. Não é receita.
func TestCreateAccountWithOpeningBalance(t *testing.T) {
	a := newAPI(t)

	status, out := a.call("POST", "/api/accounts",
		body{"name": "Conta corrente", "type": "checking", "openingBalance": "2500.00"})
	require.Equal(t, http.StatusCreated, status, "%v", out)
	assert.Equal(t, "2500.00", out["available"])
	assert.EqualValues(t, 1, out["accountVersion"])

	events := a.events()
	require.Len(t, events, 1, "só o balance.updated: nenhum transaction.recorded")
	assert.Equal(t, "account_opened", events[0].Payload["reason"])
	assert.Equal(t, "2500.00", events[0].Payload["available"])
	assert.Equal(t, 0, a.count(`SELECT count(*) FROM cash_transaction`))
}

func TestCreateAccountTrackingModeComesFromTheType(t *testing.T) {
	a := newAPI(t)
	for accountType, tracking := range map[string]string{
		"checking": "transactions", "savings": "transactions", "brokerage": "transactions",
		"credit_card": "transactions", "fgts": "balance_snapshot", "pension": "balance_snapshot",
	} {
		_, out := a.call("GET", "/api/accounts/"+a.account(accountType), nil)
		assert.Equal(t, tracking, out["trackingMode"], accountType)
	}
}

func TestCreateAccountWithTheSameIDTwiceCreatesOne(t *testing.T) {
	a := newAPI(t)
	req := body{"accountId": "0193a1c4-0000-7000-8000-00000000000a", "name": "Corretora", "type": "brokerage"}

	status, first := a.call("POST", "/api/accounts", req)
	require.Equal(t, http.StatusCreated, status, "%v", first)

	req["name"] = "Outro nome"
	status, second := a.call("POST", "/api/accounts", req)
	require.Equal(t, http.StatusOK, status, "o id já existia: 200, e não 201")
	assert.Equal(t, "Corretora", second["name"], "a conta devolvida é a que já estava lá")

	assert.Equal(t, 1, a.count(`SELECT count(*) FROM account`))
	assert.Len(t, a.events(), 1, "só a criação publica")
}

func TestCreateAccountRefusesInvalidRequests(t *testing.T) {
	a := newAPI(t)
	for name, req := range map[string]body{
		"sem nome":                  {"type": "checking"},
		"nome em branco":            {"name": "   ", "type": "checking"},
		"tipo desconhecido":         {"name": "x", "type": "poupanca"},
		"tipo fora da API":          {"name": "x", "type": "loan"},
		"limite numa conta comum":   {"name": "x", "type": "checking", "creditLimit": "100.00"},
		"saldo inicial negativo":    {"name": "x", "type": "checking", "openingBalance": "-1.00"},
		"saldo inicial no FGTS":     {"name": "x", "type": "fgts", "openingBalance": "100.00"},
		"cartão sem limite":         {"name": "x", "type": "credit_card"},
		"cartão com limite zero":    {"name": "x", "type": "credit_card", "creditLimit": "0.00"},
		"limite como número errado": {"name": "x", "type": "credit_card", "creditLimit": "1e3"},
		"id que não é UUID":         {"accountId": "abc", "name": "x", "type": "checking"},
	} {
		status, out := a.call("POST", "/api/accounts", req)
		assert.Equal(t, http.StatusUnprocessableEntity, status, "%s: %v", name, out)
		assert.NotEmpty(t, out["error"], name)
	}

	for name, raw := range map[string]string{
		"JSON malformado":    `{"name": `,
		"campo desconhecido": `{"name": "x", "type": "checking", "saldo": "10.00"}`,
		"dois objetos":       `{"name": "x", "type": "checking"} {}`,
	} {
		status, _ := a.call("POST", "/api/accounts", raw)
		assert.Equal(t, http.StatusBadRequest, status, name)
	}

	// "ção" em Latin-1, e não em UTF-8: é o que um cliente mal configurado manda.
	status, out := a.call("POST", "/api/accounts", "{\"name\": \"Demonstra\xe7\xe3o\", \"type\": \"checking\"}")
	assert.Equal(t, http.StatusBadRequest, status, "%v", out)
	assert.Equal(t, 0, a.count(`SELECT count(*) FROM account`), "nenhum pedido inválido criou conta")
}

func TestGetAccount(t *testing.T) {
	a := newAPI(t)
	id := a.funded("checking", "250.00")

	status, out := a.call("GET", "/api/accounts/"+id, nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, id, out["accountId"])
	assert.Equal(t, "250.00", out["available"])
	assert.EqualValues(t, 2, out["accountVersion"])

	status, _ = a.call("GET", "/api/accounts/"+unknownID, nil)
	assert.Equal(t, http.StatusNotFound, status)
	status, _ = a.call("GET", "/api/accounts/abc", nil)
	assert.Equal(t, http.StatusBadRequest, status)
}

func TestListAccounts(t *testing.T) {
	a := newAPI(t)
	status, out := a.call("GET", "/api/accounts", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, []any{}, out["accounts"], "sem contas, a lista vem vazia, e não nula")

	first, second := a.account("checking"), a.account("fgts")
	_, out = a.call("GET", "/api/accounts", nil)
	accounts := out["accounts"].([]any)
	require.Len(t, accounts, 2)
	assert.Equal(t, first, accounts[0].(body)["accountId"], "da mais antiga para a mais nova")
	assert.Equal(t, second, accounts[1].(body)["accountId"])
}
