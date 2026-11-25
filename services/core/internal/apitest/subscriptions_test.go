//go:build integration

package apitest

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func subscription(account, name, amount string, day int) body {
	return body{"accountId": account, "name": name, "amount": amount, "category": "streaming", "billingDay": day}
}

func TestSubscriptions(t *testing.T) {
	a := newAPI(t)
	card := a.account("credit_card")

	status, out := a.call("GET", "/api/subscriptions", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, []any{}, out["subscriptions"])
	assert.Equal(t, "0.00", out["monthlyTotal"])

	status, video := a.call("POST", "/api/subscriptions", subscription(card, "Vídeo", "55.90", 20))
	require.Equal(t, http.StatusCreated, status, "%v", video)
	assert.Equal(t, "Vídeo", video["name"])
	assert.Equal(t, "55.90", video["amount"])
	assert.EqualValues(t, 20, video["billingDay"])
	status, music := a.call("POST", "/api/subscriptions", subscription(card, "Música", "21.90", 5))
	require.Equal(t, http.StatusCreated, status, "%v", music)

	_, out = a.call("GET", "/api/subscriptions", nil)
	list := out["subscriptions"].([]any)
	require.Len(t, list, 2)
	assert.Equal(t, "Música", list[0].(body)["name"], "pelo dia da cobrança")
	assert.Equal(t, "77.80", out["monthlyTotal"])

	// Cadastrar uma assinatura não muda saldo nem publica mensagem.
	_, _, version := a.balance(card)
	assert.EqualValues(t, 1, version)
	assert.Len(t, a.events(), 1, "só a criação da conta")

	// Cancelar tira da lista e do total.
	status, _ = a.call("DELETE", "/api/subscriptions/"+video["subscriptionId"].(string), nil)
	require.Equal(t, http.StatusNoContent, status)
	_, out = a.call("GET", "/api/subscriptions", nil)
	assert.Len(t, out["subscriptions"], 1)
	assert.Equal(t, "21.90", out["monthlyTotal"])
	assert.Equal(t, 2, a.count(`SELECT count(*) FROM subscription`), "o registro cancelado fica guardado")

	status, _ = a.call("DELETE", "/api/subscriptions/"+video["subscriptionId"].(string), nil)
	assert.Equal(t, http.StatusNotFound, status, "já estava cancelada")
	status, _ = a.call("DELETE", "/api/subscriptions/"+unknownID, nil)
	assert.Equal(t, http.StatusNotFound, status)
	status, _ = a.call("DELETE", "/api/subscriptions/abc", nil)
	assert.Equal(t, http.StatusBadRequest, status)
}

func TestCreateSubscriptionRefusesInvalidRequests(t *testing.T) {
	a := newAPI(t)
	card := a.account("credit_card")
	valid := func(change func(body)) body { return with(subscription(card, "Vídeo", "55.90", 20), change) }

	for name, req := range map[string]body{
		"conta desconhecida": valid(func(b body) { b["accountId"] = unknownID }),
		"conta sem UUID":     valid(func(b body) { b["accountId"] = "abc" }),
		"sem nome":           valid(func(b body) { b["name"] = " " }),
		"valor zero":         valid(func(b body) { b["amount"] = "0" }),
		"sem categoria":      valid(func(b body) { delete(b, "category") }),
		"dia zero":           valid(func(b body) { b["billingDay"] = 0 }),
		"dia 32":             valid(func(b body) { b["billingDay"] = 32 }),
	} {
		status, out := a.call("POST", "/api/subscriptions", req)
		assert.Equal(t, http.StatusUnprocessableEntity, status, "%s: %v", name, out)
	}
	status, _ := a.call("POST", "/api/subscriptions", `{"billingDay": "vinte"}`)
	assert.Equal(t, http.StatusBadRequest, status)

	assert.Equal(t, 0, a.count(`SELECT count(*) FROM subscription`))
}
