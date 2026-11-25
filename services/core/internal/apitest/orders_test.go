//go:build integration

package apitest

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func buy(account, amount string) body {
	return body{"accountId": account, "symbol": "BTC", "side": "buy", "amount": amount}
}

func TestCreateOrderReservesTheBalance(t *testing.T) {
	a := newAPI(t)
	brokerage := a.funded("brokerage", "1000.00")
	before := len(a.events())

	status, out, header := a.callFull("POST", "/api/orders", buy(brokerage, "100.00"))
	require.Equal(t, http.StatusAccepted, status, "%v", out)
	id := out["orderId"].(string)
	assert.Equal(t, "reserved", out["status"])
	assert.Equal(t, "/api/orders/"+id, header.Get("Location"))

	available, reserved, version := a.balance(brokerage)
	assert.Equal(t, "900.00", available)
	assert.Equal(t, "100.00", reserved)
	assert.EqualValues(t, 3, version)

	// A reserva, o saldo novo e o comando para o Trading Engine, numa transação só.
	events := a.events()[before:]
	require.Len(t, events, 2)
	assert.Equal(t, "evt.balance.updated", events[0].Subject)
	assert.Equal(t, "order_reserved", events[0].Payload["reason"])
	assert.Equal(t, "900.00", events[0].Payload["available"])
	assert.Equal(t, "100.00", events[0].Payload["reserved"])
	assert.EqualValues(t, 3, events[0].Payload["accountVersion"])
	assert.Equal(t, "cmd.order.execution.requested", events[1].Subject)
	for _, e := range events {
		assert.Equal(t, id, e.CorrelationID, "o correlationId de uma ordem é o id dela")
	}
}

func TestCreateOrderWithoutBalanceIsRejected(t *testing.T) {
	a := newAPI(t)
	brokerage := a.funded("brokerage", "50.00")
	before := len(a.events())

	status, out := a.call("POST", "/api/orders", buy(brokerage, "50.01"))
	require.Equal(t, http.StatusConflict, status, "%v", out)
	assert.Equal(t, "rejected", out["status"])
	assert.NotEmpty(t, out["orderId"], "a ordem recusada fica registrada")

	available, reserved, version := a.balance(brokerage)
	assert.Equal(t, "50.00", available)
	assert.Equal(t, "0.00", reserved)
	assert.EqualValues(t, 2, version)
	assert.Len(t, a.events(), before, "nada reservado, nenhuma mensagem")

	status, order := a.call("GET", "/api/orders/"+out["orderId"].(string), nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, "rejected", order["status"])
	assert.Equal(t, "insufficient_funds", order["failureReason"])
}

func TestSellWithoutPositionIsRejected(t *testing.T) {
	a := newAPI(t)
	brokerage := a.funded("brokerage", "50.00")

	status, out := a.call("POST", "/api/orders",
		body{"accountId": brokerage, "symbol": "BTC", "side": "sell", "quantity": "0.001"})
	require.Equal(t, http.StatusConflict, status, "%v", out)
	assert.Equal(t, "rejected", out["status"])
	_, _, version := a.balance(brokerage)
	assert.EqualValues(t, 2, version, "uma venda recusada não toca no saldo")
}

func TestCreateOrderRefusesInvalidRequests(t *testing.T) {
	a := newAPI(t)
	brokerage, checking := a.funded("brokerage", "1000.00"), a.funded("checking", "1000.00")
	valid := func(change func(body)) body { return with(buy(brokerage, "100.00"), change) }

	for name, req := range map[string]body{
		"conta que não é corretora": valid(func(b body) { b["accountId"] = checking }),
		"conta desconhecida":        valid(func(b body) { b["accountId"] = unknownID }),
		"conta sem UUID":            valid(func(b body) { b["accountId"] = "abc" }),
		"ativo desconhecido":        valid(func(b body) { b["symbol"] = "XYZ" }),
		"ativo fora do padrão":      valid(func(b body) { b["symbol"] = "btc" }),
		"lado desconhecido":         valid(func(b body) { b["side"] = "hold" }),
		"valor zero":                valid(func(b body) { b["amount"] = "0.00" }),
		"compra com quantidade":     valid(func(b body) { b["quantity"] = "1" }),
		"venda com valor":           valid(func(b body) { b["side"] = "sell" }),
	} {
		status, out := a.call("POST", "/api/orders", req)
		assert.Equal(t, http.StatusUnprocessableEntity, status, "%s: %v", name, out)
	}
	status, _ := a.call("POST", "/api/orders", `{"accountId": `)
	assert.Equal(t, http.StatusBadRequest, status)
	status, _ = a.call("POST", "/api/orders", `{"amount": 100}`)
	assert.Equal(t, http.StatusBadRequest, status, "o valor é texto, e não número")

	assert.Equal(t, 0, a.count(`SELECT count(*) FROM orders`))
	available, _, _ := a.balance(checking)
	assert.Equal(t, "1000.00", available, "a conta corrente não teve saldo reservado")
}

func TestGetOrder(t *testing.T) {
	a := newAPI(t)
	brokerage := a.funded("brokerage", "1000.00")
	_, created := a.call("POST", "/api/orders", buy(brokerage, "100.00"))

	status, out := a.call("GET", "/api/orders/"+created["orderId"].(string), nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, created["orderId"], out["orderId"])
	assert.Equal(t, brokerage, out["accountId"])
	assert.Equal(t, "BTC", out["symbol"])
	assert.Equal(t, "buy", out["side"])
	assert.Equal(t, "100.00", out["amount"])
	assert.Equal(t, "reserved", out["status"])
	assert.NotContains(t, out, "quantity", "a compra não tem quantidade pedida")

	status, _ = a.call("GET", "/api/orders/"+unknownID, nil)
	assert.Equal(t, http.StatusNotFound, status)
	status, _ = a.call("GET", "/api/orders/abc", nil)
	assert.Equal(t, http.StatusBadRequest, status)
}

func TestListOrders(t *testing.T) {
	a := newAPI(t)
	status, out := a.call("GET", "/api/orders", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, []any{}, out["orders"], "sem ordens, a lista vem vazia, e não nula")

	brokerage := a.funded("brokerage", "150.00")
	_, first := a.call("POST", "/api/orders", buy(brokerage, "100.00"))
	_, second := a.call("POST", "/api/orders", buy(brokerage, "100.00")) // sem saldo: recusada
	_, third := a.call("POST", "/api/orders", buy(brokerage, "50.00"))

	_, out = a.call("GET", "/api/orders", nil)
	var ids, statuses []any
	for _, item := range out["orders"].([]any) {
		ids = append(ids, item.(body)["orderId"])
		statuses = append(statuses, item.(body)["status"])
	}
	assert.Equal(t, []any{third["orderId"], second["orderId"], first["orderId"]}, ids, "da mais nova para a mais antiga")
	assert.Equal(t, []any{"reserved", "rejected", "reserved"}, statuses, "a recusada também aparece")

	_, out = a.call("GET", "/api/orders?limit=2", nil)
	assert.Len(t, out["orders"], 2)
	for _, limit := range []string{"0", "201", "dez"} {
		status, _ = a.call("GET", "/api/orders?limit="+limit, nil)
		assert.Equal(t, http.StatusBadRequest, status, limit)
	}
}

func TestListAssets(t *testing.T) {
	a := newAPI(t)

	status, out := a.call("GET", "/api/assets", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, []any{
		body{"symbol": "BTC", "name": "Bitcoin", "class": "crypto"},
		body{"symbol": "ETH", "name": "Ethereum", "class": "crypto"},
	}, out["assets"])
}
