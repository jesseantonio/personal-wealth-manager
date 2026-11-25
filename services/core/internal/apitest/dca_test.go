//go:build integration

package apitest

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func dcaPlan(account, mode string) body {
	return body{"accountId": account, "symbol": "BTC", "amount": "100.00", "frequency": "monthly", "day": 5, "mode": mode}
}

func TestDCAPlans(t *testing.T) {
	a := newAPI(t)
	brokerage := a.funded("brokerage", "250.00")

	status, plan, _ := a.callFull("POST", "/api/dca-plans", dcaPlan(brokerage, "order"))
	require.Equal(t, http.StatusCreated, status, "%v", plan)
	id := plan["planId"].(string)
	assert.Equal(t, true, plan["active"])
	assert.NotEmpty(t, plan["nextDueOn"])
	again := dcaPlan(brokerage, "order")
	again["planId"] = id
	status, _ = a.call("POST", "/api/dca-plans", again)
	assert.Equal(t, http.StatusOK, status, "repetir o id não cria outro plano")

	status, out := a.call("POST", "/api/dca-plans", dcaPlan(a.account("checking"), "alert"))
	assert.Equal(t, http.StatusUnprocessableEntity, status, "o plano compra numa corretora: %v", out)
	status, _ = a.as(anaProfile).call("POST", "/api/dca-plans", dcaPlan(brokerage, "alert"))
	assert.Equal(t, http.StatusUnprocessableEntity, status, "a conta é de outro perfil")

	// Rodar agora: a compra espera a aprovação; aprovada, sai pela saga.
	status, signal := a.call("POST", "/api/dca-plans/"+id+"/run", nil)
	require.Equal(t, http.StatusCreated, status, "%v", signal)
	assert.Equal(t, "pending", signal["status"])
	assert.Nil(t, signal["orderId"], "nada é comprado sem a aprovação")
	status, same := a.call("POST", "/api/dca-plans/"+id+"/run", nil)
	assert.Equal(t, http.StatusOK, status, "o mesmo dia não gera outro sinal")
	assert.Equal(t, signal["signalId"], same["signalId"])
	_, pending := a.call("GET", "/api/dca-signals?status=pending", nil)
	require.Len(t, pending["signals"], 1)
	_, pending = a.as(anaProfile).call("GET", "/api/dca-signals?status=pending", nil)
	assert.Empty(t, pending["signals"], "os sinais são do perfil da conta")

	signalID := signal["signalId"].(string)
	status, signal = a.call("POST", "/api/dca-signals/"+signalID+"/approve", nil)
	require.Equal(t, http.StatusOK, status, "%v", signal)
	assert.Equal(t, "ordered", signal["status"])
	status, order := a.call("GET", "/api/orders/"+signal["orderId"].(string), nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, []any{"reserved", "alert", "100.00"}, []any{order["status"], order["origin"], order["amount"]})
	available, reserved, _ := a.balance(brokerage)
	assert.Equal(t, []string{"150.00", "100.00"}, []string{available, reserved})
	status, _ = a.call("POST", "/api/dca-signals/"+signalID+"/approve", nil)
	assert.Equal(t, http.StatusConflict, status, "aprovar de novo não compra de novo")
	status, _ = a.call("POST", "/api/dca-signals/"+signalID+"/dismiss", nil)
	assert.Equal(t, http.StatusConflict, status)
	status, _ = a.call("POST", "/api/dca-signals/"+unknownID+"/approve", nil)
	assert.Equal(t, http.StatusNotFound, status)

	var raised []event
	for _, e := range a.events() {
		if e.Subject == "evt.strategy.signal.raised" {
			raised = append(raised, e)
		}
	}
	require.Len(t, raised, 1)
	assert.Equal(t, mainProfile, raised[0].Payload["profileId"])
	assert.Equal(t, "pending", raised[0].Payload["status"])
	events := a.events()
	decided := events[len(events)-1]
	for _, e := range events {
		if e.Subject == "evt.strategy.signal.decided" {
			decided = e
		}
	}
	assert.Equal(t, "evt.strategy.signal.decided", decided.Subject)
	assert.Equal(t, signal["orderId"], decided.Payload["orderId"])

	_, list := a.call("GET", "/api/dca-plans", nil)
	require.Len(t, list["plans"], 1)
	assert.EqualValues(t, 1, list["plans"].([]any)[0].(body)["signals"])
	_, list = a.as(anaProfile).call("GET", "/api/dca-plans", nil)
	assert.Empty(t, list["plans"], "os planos são do perfil da conta")

	status, _ = a.call("DELETE", "/api/dca-plans/"+id, nil)
	assert.Equal(t, http.StatusNoContent, status)
	_, list = a.call("GET", "/api/dca-plans", nil)
	closed := list["plans"].([]any)[0].(body)
	assert.Equal(t, false, closed["active"])
	assert.Nil(t, closed["nextDueOn"])
	status, _ = a.call("POST", "/api/dca-plans/"+id+"/run", nil)
	assert.Equal(t, http.StatusUnprocessableEntity, status, "um plano encerrado não roda")
	status, _ = a.call("DELETE", "/api/dca-plans/"+unknownID, nil)
	assert.Equal(t, http.StatusNotFound, status)
}
