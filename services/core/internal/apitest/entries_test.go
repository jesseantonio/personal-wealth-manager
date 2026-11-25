//go:build integration

package apitest

import (
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func expense(amount string) body {
	return body{"kind": "expense", "amount": amount, "category": "mercado", "occurredOn": today}
}

func TestRecordTransaction(t *testing.T) {
	a := newAPI(t)
	id := a.funded("checking", "1000.00")

	status, out := a.call("POST", "/api/accounts/"+id+"/transactions", body{
		"kind": "expense", "amount": "59.90", "category": "  mercado ", "description": "feira", "occurredOn": "2026-11-10",
	})
	require.Equal(t, http.StatusCreated, status, "%v", out)
	assert.Equal(t, "expense", out["kind"])
	assert.Equal(t, "59.90", out["amount"])
	assert.Equal(t, "mercado", out["category"])
	assert.Equal(t, "2026-11-10", out["occurredOn"])
	assert.EqualValues(t, 3, out["accountVersion"], "criação, receita e gasto")

	available, _, version := a.balance(id)
	assert.Equal(t, "940.10", available)
	assert.EqualValues(t, 3, version)

	// O gasto gravou as duas mensagens, com a mesma versão da conta e o id do
	// lançamento como correlationId.
	events := a.events()
	require.Len(t, events, 5, "criação (1), receita (2) e gasto (2)")
	updated, recorded := events[3], events[4]
	assert.Equal(t, "evt.balance.updated", updated.Subject)
	assert.Equal(t, "transaction", updated.Payload["reason"])
	assert.Equal(t, "940.10", updated.Payload["available"])
	assert.Equal(t, "evt.transaction.recorded", recorded.Subject)
	assert.Equal(t, out["transactionId"], recorded.Payload["transactionId"])
	assert.Equal(t, "mercado", recorded.Payload["category"])
	assert.Equal(t, "feira", recorded.Payload["description"])
	assert.Equal(t, updated.Payload["accountVersion"], recorded.Payload["accountVersion"])
	assert.Equal(t, out["transactionId"], recorded.CorrelationID)
	assert.Equal(t, recorded.CorrelationID, updated.CorrelationID)
}

func TestExpenseWithoutBalanceChangesNothing(t *testing.T) {
	a := newAPI(t)
	id := a.funded("checking", "100.00")
	before := len(a.events())

	status, out := a.call("POST", "/api/accounts/"+id+"/transactions", expense("100.01"))
	assert.Equal(t, http.StatusConflict, status, "%v", out)

	available, _, version := a.balance(id)
	assert.Equal(t, "100.00", available)
	assert.EqualValues(t, 2, version, "a versão não sobe num pedido recusado")
	assert.Equal(t, 1, a.count(`SELECT count(*) FROM cash_transaction`), "só a receita")
	assert.Len(t, a.events(), before, "nenhuma mensagem")

	status, _ = a.call("POST", "/api/accounts/"+id+"/transactions", expense("100.00"))
	assert.Equal(t, http.StatusCreated, status, "o saldo exato pode ser gasto")
}

func TestCreditCardGoesNegativeUpToTheLimit(t *testing.T) {
	a := newAPI(t)
	card := a.account("credit_card") // limite de R$ 500

	status, _ := a.call("POST", "/api/accounts/"+card+"/transactions", expense("450.00"))
	require.Equal(t, http.StatusCreated, status)
	available, _, _ := a.balance(card)
	assert.Equal(t, "-450.00", available, "a dívida do cartão é saldo negativo")

	status, _ = a.call("POST", "/api/accounts/"+card+"/transactions", expense("50.01"))
	assert.Equal(t, http.StatusConflict, status, "passaria do limite")
	status, _ = a.call("POST", "/api/accounts/"+card+"/transactions", expense("50.00"))
	assert.Equal(t, http.StatusCreated, status, "até o limite, vale")
}

// A mesma garantia do F5, no extrato: 20 gastos de R$ 100 ao mesmo tempo, com
// R$ 1.000 de saldo, são exatamente 10 aceitos e 10 recusados.
func TestConcurrentExpensesNeverOverspend(t *testing.T) {
	a := newAPI(t)
	id := a.funded("checking", "1000.00")

	const requests = 20
	statuses := make([]int, requests)
	var wg sync.WaitGroup
	for i := range requests {
		wg.Go(func() {
			statuses[i], _ = a.call("POST", "/api/accounts/"+id+"/transactions", expense("100.00"))
		})
	}
	wg.Wait()

	counts := map[int]int{}
	for _, status := range statuses {
		counts[status]++
	}
	assert.Equal(t, map[int]int{http.StatusCreated: 10, http.StatusConflict: 10}, counts)
	available, _, version := a.balance(id)
	assert.Equal(t, "0.00", available)
	assert.EqualValues(t, 12, version, "criação, receita e 10 gastos")
	assert.Equal(t, 10, a.count(`SELECT count(*) FROM cash_transaction WHERE kind = 'expense'`))
}

func TestRecordTransactionRefusesInvalidRequests(t *testing.T) {
	a := newAPI(t)
	id := a.funded("checking", "100.00")
	valid := func(change func(body)) body { return with(expense("10.00"), change) }

	for name, req := range map[string]body{
		"tipo de transferência": valid(func(b body) { b["kind"] = "transfer_in" }),
		"valor zero":            valid(func(b body) { b["amount"] = "0.00" }),
		"valor negativo":        valid(func(b body) { b["amount"] = "-5.00" }),
		"três casas":            valid(func(b body) { b["amount"] = "1.001" }),
		"sem categoria":         valid(func(b body) { delete(b, "category") }),
		"data errada":           valid(func(b body) { b["occurredOn"] = "16/11/2026" }),
		"dia que não existe":    valid(func(b body) { b["occurredOn"] = "2026-02-30" }),
		"sem data":              valid(func(b body) { delete(b, "occurredOn") }),
	} {
		status, out := a.call("POST", "/api/accounts/"+id+"/transactions", req)
		assert.Equal(t, http.StatusUnprocessableEntity, status, "%s: %v", name, out)
	}

	status, _ := a.call("POST", "/api/accounts/"+a.account("fgts")+"/transactions", expense("10.00"))
	assert.Equal(t, http.StatusUnprocessableEntity, status, "conta de saldo informado não tem extrato")
	status, _ = a.call("POST", "/api/accounts/"+unknownID+"/transactions", expense("10.00"))
	assert.Equal(t, http.StatusNotFound, status)
	status, _ = a.call("POST", "/api/accounts/abc/transactions", expense("10.00"))
	assert.Equal(t, http.StatusBadRequest, status)
	status, _ = a.call("POST", "/api/accounts/"+id+"/transactions", `{"kind": `)
	assert.Equal(t, http.StatusBadRequest, status)

	assert.Equal(t, 1, a.count(`SELECT count(*) FROM cash_transaction`), "só a receita inicial")
}

func TestListTransactions(t *testing.T) {
	a := newAPI(t)
	id := a.funded("checking", "1000.00") // lançada em today
	for _, day := range []string{"2026-11-01", "2026-11-20", "2026-11-05"} {
		req := expense("10.00")
		req["occurredOn"] = day
		status, _ := a.call("POST", "/api/accounts/"+id+"/transactions", req)
		require.Equal(t, http.StatusCreated, status)
	}

	status, out := a.call("GET", "/api/accounts/"+id+"/transactions", nil)
	require.Equal(t, http.StatusOK, status)
	var days []string
	for _, item := range out["transactions"].([]any) {
		days = append(days, item.(body)["occurredOn"].(string))
	}
	assert.Equal(t, []string{"2026-11-20", today, "2026-11-05", "2026-11-01"}, days, "da data mais recente para a mais antiga")

	_, out = a.call("GET", "/api/accounts/"+id+"/transactions?limit=2", nil)
	assert.Len(t, out["transactions"], 2)

	for _, limit := range []string{"0", "201", "dez"} {
		status, _ = a.call("GET", "/api/accounts/"+id+"/transactions?limit="+limit, nil)
		assert.Equal(t, http.StatusBadRequest, status, limit)
	}
	status, _ = a.call("GET", "/api/accounts/"+unknownID+"/transactions", nil)
	assert.Equal(t, http.StatusNotFound, status)

	_, out = a.call("GET", "/api/accounts/"+a.account("savings")+"/transactions", nil)
	assert.Equal(t, []any{}, out["transactions"])
}

func TestTransfer(t *testing.T) {
	a := newAPI(t)
	checking, brokerage := a.funded("checking", "1000.00"), a.account("brokerage")
	before := len(a.events())

	status, out := a.call("POST", "/api/transfers", body{
		"fromAccountId": checking, "toAccountId": brokerage, "amount": "300.00",
		"description": "aporte", "occurredOn": today,
	})
	require.Equal(t, http.StatusCreated, status, "%v", out)
	transferID := out["transferId"].(string)
	assert.EqualValues(t, 3, out["fromAccountVersion"])
	assert.EqualValues(t, 2, out["toAccountVersion"])

	available, _, _ := a.balance(checking)
	assert.Equal(t, "700.00", available)
	available, _, _ = a.balance(brokerage)
	assert.Equal(t, "300.00", available, "a transferência para a corretora aumenta o disponível")

	assert.Equal(t, 2, a.count(`SELECT count(*) FROM cash_transaction WHERE transfer_id = $1`, transferID),
		"uma saída e uma entrada, com o mesmo transferId")

	// Quatro mensagens na mesma transação, todas com o id da transferência.
	events := a.events()[before:]
	var subjects []string
	for _, e := range events {
		subjects = append(subjects, e.Subject)
		assert.Equal(t, transferID, e.CorrelationID)
	}
	assert.Equal(t, []string{
		"evt.balance.updated", "evt.transaction.recorded", // saída
		"evt.balance.updated", "evt.transaction.recorded", // entrada
	}, subjects)
	assert.Equal(t, "transfer_out", events[1].Payload["kind"])
	assert.Equal(t, "transfer_in", events[3].Payload["kind"])
	assert.Equal(t, transferID, events[3].Payload["transferId"])
	assert.NotContains(t, events[3].Payload, "category", "transferência não é gasto nem receita")
}

func TestTransferWithoutBalanceChangesNothing(t *testing.T) {
	a := newAPI(t)
	checking, savings := a.funded("checking", "100.00"), a.account("savings")
	before := len(a.events())

	status, out := a.call("POST", "/api/transfers", body{
		"fromAccountId": checking, "toAccountId": savings, "amount": "100.01", "occurredOn": today,
	})
	assert.Equal(t, http.StatusConflict, status, "%v", out)

	available, _, _ := a.balance(checking)
	assert.Equal(t, "100.00", available)
	available, _, version := a.balance(savings)
	assert.Equal(t, "0.00", available)
	assert.EqualValues(t, 1, version)
	assert.Len(t, a.events(), before)
}

func TestTransferRefusesInvalidRequests(t *testing.T) {
	a := newAPI(t)
	checking, savings, fgts := a.funded("checking", "100.00"), a.account("savings"), a.account("fgts")
	transfer := func(from, to, amount string) body {
		return body{"fromAccountId": from, "toAccountId": to, "amount": amount, "occurredOn": today}
	}

	for name, req := range map[string]body{
		"mesma conta":           transfer(checking, checking, "10.00"),
		"origem desconhecida":   transfer(unknownID, savings, "10.00"),
		"destino desconhecido":  transfer(checking, unknownID, "10.00"),
		"destino sem extrato":   transfer(checking, fgts, "10.00"),
		"origem sem extrato":    transfer(fgts, checking, "10.00"),
		"valor zero":            transfer(checking, savings, "0"),
		"id que não é UUID":     transfer("abc", savings, "10.00"),
		"sem data":              {"fromAccountId": checking, "toAccountId": savings, "amount": "10.00"},
		"data em outro formato": {"fromAccountId": checking, "toAccountId": savings, "amount": "10.00", "occurredOn": "hoje"},
		"descrição grande demais": func() body {
			req := transfer(checking, savings, "10.00")
			req["description"] = string(make([]byte, 201))
			return req
		}(),
	} {
		status, out := a.call("POST", "/api/transfers", req)
		assert.Equal(t, http.StatusUnprocessableEntity, status, "%s: %v", name, out)
	}
	status, _ := a.call("POST", "/api/transfers", `[]`)
	assert.Equal(t, http.StatusBadRequest, status)

	available, _, _ := a.balance(checking)
	assert.Equal(t, "100.00", available, "nenhum pedido inválido moveu dinheiro")
}

// Transferências cruzadas (A para B e B para A) ao mesmo tempo terminam todas,
// sem uma esperar pela outra para sempre, e o dinheiro total não muda.
func TestCrossedTransfersDoNotDeadlock(t *testing.T) {
	a := newAPI(t)
	first, second := a.funded("checking", "1000.00"), a.funded("savings", "1000.00")

	const pairs = 10
	statuses := make([]int, 2*pairs)
	var wg sync.WaitGroup
	for i := range pairs {
		wg.Go(func() {
			statuses[2*i], _ = a.call("POST", "/api/transfers",
				body{"fromAccountId": first, "toAccountId": second, "amount": "10.00", "occurredOn": today})
		})
		wg.Go(func() {
			statuses[2*i+1], _ = a.call("POST", "/api/transfers",
				body{"fromAccountId": second, "toAccountId": first, "amount": "7.00", "occurredOn": today})
		})
	}
	wg.Wait()

	for _, status := range statuses {
		assert.Equal(t, http.StatusCreated, status)
	}
	available, _, _ := a.balance(first)
	assert.Equal(t, "970.00", available)
	available, _, _ = a.balance(second)
	assert.Equal(t, "1030.00", available)
}
