//go:build integration

package apitest

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	mainProfile = "0193a1c4-0000-7000-8000-000000000001"
	anaProfile  = "0193a1c4-0000-7000-8000-0000000000a1"
)

// ids devolve o campo idField de cada item da lista field da resposta.
func ids(out body, field, idField string) []string {
	var list []string
	for _, item := range out[field].([]any) {
		list = append(list, item.(body)[idField].(string))
	}
	return list
}

func TestProfiles(t *testing.T) {
	a := newAPI(t)

	_, out := a.call("GET", "/api/profiles", nil)
	assert.Equal(t, mainProfile, out["default"])
	require.Len(t, out["profiles"], 1, "a migração cria o perfil Principal")

	status, out := a.call("POST", "/api/profiles", body{"profileId": anaProfile, "name": "  Ana  "})
	require.Equal(t, http.StatusCreated, status, "%v", out)
	assert.Equal(t, "Ana", out["name"])
	status, out = a.call("POST", "/api/profiles", body{"profileId": anaProfile, "name": "Outra"})
	assert.Equal(t, http.StatusOK, status, "repetir o id devolve o que já existia")
	assert.Equal(t, "Ana", out["name"])
	status, _ = a.call("POST", "/api/profiles", body{"name": ""})
	assert.Equal(t, http.StatusUnprocessableEntity, status)
	_, out = a.call("GET", "/api/profiles", nil)
	assert.Len(t, out["profiles"], 2)

	// Sem o cabeçalho, vale o Principal; com ele, o perfil escolhido.
	mine := a.funded("checking", "100.00")
	ana := a.as(anaProfile)
	hers := ana.funded("checking", "50.00")
	_, out = a.call("GET", "/api/accounts", nil)
	assert.Equal(t, []string{mine}, ids(out, "accounts", "accountId"))
	_, out = ana.call("GET", "/api/accounts", nil)
	assert.Equal(t, []string{hers}, ids(out, "accounts", "accountId"))
	assert.Equal(t, anaProfile, out["accounts"].([]any)[0].(body)["profileId"])

	// O evento de saldo leva o perfil, para o Analytics separar os resumos.
	var last body
	for _, e := range a.events() {
		if e.Subject == "evt.balance.updated" && e.Payload["accountId"] == hers {
			last = e.Payload
		}
	}
	assert.Equal(t, anaProfile, last["profileId"])

	// Salário, assinatura e financiamento ficam no perfil de quem cadastrou.
	status, out = ana.call("POST", "/api/salaries", salaryRequest())
	require.Equal(t, http.StatusCreated, status, "%v", out)
	salary := out["salaryId"].(string)
	other := salaryRequest()
	other["accountId"] = mine
	status, out = ana.call("POST", "/api/salaries", other)
	assert.Equal(t, http.StatusUnprocessableEntity, status, "o salário cai numa conta do mesmo perfil: %v", out)
	_, out = a.call("GET", "/api/salaries", nil)
	assert.Empty(t, out["salaries"])
	assert.Equal(t, "0.00", out["monthlyNet"], "as somas também são do perfil")
	_, out = ana.call("GET", "/api/salaries", nil)
	assert.Len(t, out["salaries"], 1)
	assert.Equal(t, "6240.50", out["monthlyNet"])

	status, out = ana.call("POST", "/api/subscriptions", subscription(hers, "Streaming", "20.00", 3))
	require.Equal(t, http.StatusCreated, status, "%v", out)
	_, out = a.call("GET", "/api/subscriptions", nil)
	assert.Empty(t, out["subscriptions"])
	_, out = ana.call("GET", "/api/subscriptions", nil)
	assert.Len(t, out["subscriptions"], 1)

	status, out = ana.call("POST", "/api/loans", loanRequest())
	require.Equal(t, http.StatusCreated, status, "%v", out)
	_, out = a.call("GET", "/api/loans", nil)
	assert.Empty(t, out["loans"])
	_, out = ana.call("GET", "/api/loans", nil)
	assert.Len(t, out["loans"], 1)

	// Transferência só entre contas do mesmo perfil.
	status, out = a.call("POST", "/api/transfers",
		body{"fromAccountId": mine, "toAccountId": hers, "amount": "10.00", "occurredOn": today})
	assert.Equal(t, http.StatusUnprocessableEntity, status, "%v", out)
	available, _, _ := a.balance(mine)
	assert.Equal(t, "100.00", available, "nada mudou")

	// Num perfil que não existe, nada é criado; um cabeçalho que não é UUID é recusado.
	status, _ = a.as(unknownID).call("POST", "/api/accounts", body{"name": "X", "type": "checking"})
	assert.Equal(t, http.StatusUnprocessableEntity, status)
	status, _ = a.as("ana").call("GET", "/api/accounts", nil)
	assert.Equal(t, http.StatusUnprocessableEntity, status)

	// Mudar a conta de perfil: o saldo fica, a versão sobe e o evento leva o perfil novo.
	_, _, before := a.balance(mine)
	status, out = a.call("PUT", "/api/accounts/"+mine+"/profile", body{"profileId": anaProfile})
	require.Equal(t, http.StatusOK, status, "%v", out)
	assert.Equal(t, anaProfile, out["profileId"])
	assert.Equal(t, "100.00", out["available"])
	assert.Equal(t, before+1, out["accountVersion"])
	events := a.events()
	moved := events[len(events)-1]
	assert.Equal(t, "evt.balance.updated", moved.Subject)
	assert.Equal(t, "profile_changed", moved.Payload["reason"])
	assert.Equal(t, anaProfile, moved.Payload["profileId"])
	status, out = a.call("PUT", "/api/accounts/"+mine+"/profile", body{"profileId": anaProfile})
	require.Equal(t, http.StatusOK, status, "%v", out)
	assert.Equal(t, before+1, out["accountVersion"], "mudar para o mesmo perfil não muda nada")
	_, out = a.call("GET", "/api/accounts", nil)
	assert.Empty(t, out["accounts"])
	status, _ = a.call("PUT", "/api/accounts/"+unknownID+"/profile", body{"profileId": anaProfile})
	assert.Equal(t, http.StatusNotFound, status)

	// E o salário.
	status, out = a.call("PUT", "/api/salaries/"+salary+"/profile", body{"profileId": mainProfile})
	require.Equal(t, http.StatusOK, status, "%v", out)
	assert.Equal(t, mainProfile, out["profileId"])
	assert.EqualValues(t, 2, out["version"])
	events = a.events()
	assert.Equal(t, "evt.salary.updated", events[len(events)-1].Subject)
	assert.Equal(t, mainProfile, events[len(events)-1].Payload["profileId"])
	_, out = a.call("GET", "/api/salaries", nil)
	assert.Len(t, out["salaries"], 1)
	status, _ = a.call("PUT", "/api/salaries/"+salary+"/profile", body{"profileId": unknownID})
	assert.Equal(t, http.StatusUnprocessableEntity, status)
	status, _ = a.call("PUT", "/api/salaries/"+unknownID+"/profile", body{"profileId": mainProfile})
	assert.Equal(t, http.StatusNotFound, status)
}

func TestOrdersByProfile(t *testing.T) {
	a := newAPI(t)
	status, _ := a.call("POST", "/api/profiles", body{"profileId": anaProfile, "name": "Ana"})
	require.Equal(t, http.StatusCreated, status)
	ana := a.as(anaProfile)
	brokerage := ana.funded("brokerage", "500.00")

	status, out := ana.call("POST", "/api/orders", buy(brokerage, "100.00"))
	require.Equal(t, http.StatusAccepted, status, "%v", out)

	_, out = a.call("GET", "/api/orders", nil)
	assert.Empty(t, out["orders"])
	_, out = ana.call("GET", "/api/orders", nil)
	assert.Len(t, out["orders"], 1)
}
