//go:build integration

package apitest

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func salaryRequest() body {
	return body{"name": "Empresa X", "gross": "8000.00", "net": "6240.50", "payDay": 5, "vacationMonth": 1}
}

func TestSalaryLifecycle(t *testing.T) {
	a := newAPI(t)
	checking := a.account("checking")

	req := salaryRequest()
	req["accountId"] = checking
	status, out, header := a.callFull("POST", "/api/salaries", req)
	require.Equal(t, http.StatusCreated, status, "%v", out)
	id := out["salaryId"].(string)
	assert.Equal(t, "/api/salaries/"+id, header.Get("Location"))
	assert.Equal(t, true, out["fgts"], "sem o campo, o salário tem FGTS")
	assert.Equal(t, true, out["active"])
	assert.EqualValues(t, 1, out["version"])

	_, list := a.call("GET", "/api/salaries", nil)
	assert.Len(t, list["salaries"], 1)
	assert.Equal(t, "8000.00", list["monthlyGross"])
	assert.Equal(t, "6240.50", list["monthlyNet"])
	assert.Equal(t, "640.00", list["monthlyFgts"], "8% do bruto")

	update := salaryRequest()
	update["net"] = "6500.00"
	update["fgts"] = false
	update["accountId"] = checking
	status, out = a.call("PUT", "/api/salaries/"+id, update)
	require.Equal(t, http.StatusOK, status, "%v", out)
	assert.Equal(t, "6500.00", out["net"])
	assert.EqualValues(t, 2, out["version"])
	_, list = a.call("GET", "/api/salaries", nil)
	assert.Equal(t, "0.00", list["monthlyFgts"], "sem carteira assinada, sem FGTS")

	status, _ = a.call("DELETE", "/api/salaries/"+id, nil)
	assert.Equal(t, http.StatusNoContent, status)
	status, _ = a.call("DELETE", "/api/salaries/"+id, nil)
	assert.Equal(t, http.StatusNoContent, status, "encerrar de novo não muda nada")
	_, list = a.call("GET", "/api/salaries", nil)
	assert.Empty(t, list["salaries"])
	status, _ = a.call("PUT", "/api/salaries/"+id, update)
	assert.Equal(t, http.StatusNotFound, status, "um salário encerrado não muda mais")

	// Cada mudança publicou o estado inteiro, com a versão: 1, 2 e 3.
	var versions []any
	for _, e := range a.events() {
		if e.Subject == "evt.salary.updated" {
			assert.Equal(t, id, e.CorrelationID)
			versions = append(versions, e.Payload["version"])
		}
	}
	assert.Equal(t, []any{1.0, 2.0, 3.0}, versions)
	last := a.events()[len(a.events())-1]
	assert.Equal(t, false, last.Payload["active"])
	assert.Equal(t, checking, last.Payload["accountId"])
}

func TestCreateSalaryWithTheSameIDTwiceCreatesOne(t *testing.T) {
	a := newAPI(t)
	req := salaryRequest()
	req["salaryId"] = "0193a1c4-0000-7000-8000-00000000005a"
	status, _ := a.call("POST", "/api/salaries", req)
	require.Equal(t, http.StatusCreated, status)
	status, out := a.call("POST", "/api/salaries", req)
	assert.Equal(t, http.StatusOK, status, "%v", out)
	assert.Equal(t, 1, a.count(`SELECT count(*) FROM salary`))
	assert.Equal(t, 1, a.count(`SELECT count(*) FROM outbox WHERE subject = 'evt.salary.updated'`))
}

func TestSalaryRefusesInvalidRequests(t *testing.T) {
	a := newAPI(t)
	fgts := a.account("fgts")
	for name, req := range map[string]body{
		"líquido maior que o bruto": with(salaryRequest(), func(b body) { b["net"] = "9000.00" }),
		"bruto zero":                with(salaryRequest(), func(b body) { b["gross"] = "0" }),
		"dia 32":                    with(salaryRequest(), func(b body) { b["payDay"] = 32 }),
		"mês de férias 13":          with(salaryRequest(), func(b body) { b["vacationMonth"] = 13 }),
		"conta que não existe":      with(salaryRequest(), func(b body) { b["accountId"] = unknownID }),
		"conta sem extrato":         with(salaryRequest(), func(b body) { b["accountId"] = fgts }),
		"sem nome":                  with(salaryRequest(), func(b body) { delete(b, "name") }),
	} {
		status, out := a.call("POST", "/api/salaries", req)
		assert.Equal(t, http.StatusUnprocessableEntity, status, "%s: %v", name, out)
	}
	assert.Equal(t, 0, a.count(`SELECT count(*) FROM salary`))
}

func loanRequest() body {
	return body{
		"name": "Apartamento", "lender": "Caixa", "system": "sac", "annualRate": "8.47",
		"monthlyFees": "62.30", "originalAmount": "300000.00",
		"outstanding": "245000.00", "remainingMonths": 300, "nextDueDate": "2026-12-10", "asOf": today,
	}
}

func TestLoanIsADebtAccount(t *testing.T) {
	a := newAPI(t)

	status, out := a.call("POST", "/api/loans", loanRequest())
	require.Equal(t, http.StatusCreated, status, "%v", out)
	id := out["loanId"].(string)
	assert.Equal(t, "8.47", out["annualRate"])
	assert.Equal(t, "245000.00", out["outstanding"])
	assert.EqualValues(t, 1, out["version"])
	assert.EqualValues(t, 1, out["accountVersion"])

	// A conta do financiamento é a dívida: o saldo é o saldo devedor, negativo.
	_, account := a.call("GET", "/api/accounts/"+id, nil)
	assert.Equal(t, "loan", account["type"])
	assert.Equal(t, "loan", account["trackingMode"])
	assert.Equal(t, "-245000.00", account["available"])
	assert.Equal(t, "Caixa", account["institution"])

	subjects := []string{}
	for _, e := range a.events() {
		subjects = append(subjects, e.Subject)
	}
	assert.Equal(t, []string{"evt.balance.updated", "evt.loan.updated"}, subjects)

	// Não se lança gasto nem saldo informado numa conta de financiamento.
	status, _ = a.call("POST", "/api/accounts/"+id+"/transactions",
		body{"kind": "expense", "amount": "10.00", "category": "x", "occurredOn": today})
	assert.Equal(t, http.StatusUnprocessableEntity, status)
	status, _ = a.call("POST", "/api/accounts/"+id+"/snapshots", body{"balance": "1.00", "asOf": today})
	assert.Equal(t, http.StatusUnprocessableEntity, status)
}

func TestLoanStatementsKeepTheMostRecent(t *testing.T) {
	a := newAPI(t)
	_, out := a.call("POST", "/api/loans", loanRequest())
	id := out["loanId"].(string)

	status, out := a.call("POST", "/api/loans/"+id+"/statements",
		body{"outstanding": "244100.55", "remainingMonths": 299, "nextDueDate": "2027-01-10", "asOf": today})
	require.Equal(t, http.StatusCreated, status, "%v", out)
	assert.Equal(t, "244100.55", out["outstanding"])
	assert.EqualValues(t, 299, out["remainingMonths"])
	assert.EqualValues(t, 2, out["version"])

	// Um demonstrativo mais antigo, informado depois, fica no histórico, mas o
	// saldo atual continua o mais recente.
	status, out = a.call("POST", "/api/loans/"+id+"/statements",
		body{"outstanding": "250000.00", "remainingMonths": 305, "nextDueDate": "2026-07-10", "asOf": "2026-06-16"})
	require.Equal(t, http.StatusCreated, status, "%v", out)
	assert.Equal(t, "244100.55", out["outstanding"])
	available, _, _ := a.balance(id)
	assert.Equal(t, "-244100.55", available)

	// Quitado: saldo zero e nenhuma parcela.
	status, out = a.call("POST", "/api/loans/"+id+"/statements",
		body{"outstanding": "0", "remainingMonths": 0, "nextDueDate": today, "asOf": today})
	require.Equal(t, http.StatusCreated, status, "%v", out)
	available, _, _ = a.balance(id)
	assert.Equal(t, "0.00", available)

	// Um saldo devedor maior que todos os anteriores (correção pela TR) também vale.
	status, out = a.call("POST", "/api/loans/"+id+"/statements",
		body{"outstanding": "400000.00", "remainingMonths": 360, "nextDueDate": today, "asOf": today})
	require.Equal(t, http.StatusCreated, status, "%v", out)
	available, _, _ = a.balance(id)
	assert.Equal(t, "-400000.00", available)
}

func TestLoanTermsChangeWithoutTouchingTheDebt(t *testing.T) {
	a := newAPI(t)
	_, out := a.call("POST", "/api/loans", loanRequest())
	id := out["loanId"].(string)

	status, out := a.call("PUT", "/api/loans/"+id,
		body{"name": "Casa", "lender": "Caixa", "system": "price", "annualRate": "9", "monthlyFees": "70.00"})
	require.Equal(t, http.StatusOK, status, "%v", out)
	assert.Equal(t, "price", out["system"])
	assert.Equal(t, "9", out["annualRate"])
	assert.Equal(t, "Casa", out["name"])
	assert.Nil(t, out["originalAmount"], "o valor financiado saiu do pedido")
	assert.Equal(t, "245000.00", out["outstanding"])
	available, _, _ := a.balance(id)
	assert.Equal(t, "-245000.00", available)
}

func TestLoanRefusesInvalidRequests(t *testing.T) {
	a := newAPI(t)
	for name, req := range map[string]body{
		"sistema desconhecido":      with(loanRequest(), func(b body) { b["system"] = "sacre" }),
		"taxa com vírgula":          with(loanRequest(), func(b body) { b["annualRate"] = "8,47" }),
		"taxa de 100%":              with(loanRequest(), func(b body) { b["annualRate"] = "100" }),
		"saldo devedor zero":        with(loanRequest(), func(b body) { b["outstanding"] = "0"; b["remainingMonths"] = 0 }),
		"parcelas sem saldo":        with(loanRequest(), func(b body) { b["remainingMonths"] = 0 }),
		"601 parcelas":              with(loanRequest(), func(b body) { b["remainingMonths"] = 601 }),
		"saldo de uma data futura":  with(loanRequest(), func(b body) { b["asOf"] = "2099-01-01" }),
		"vencimento que não é data": with(loanRequest(), func(b body) { b["nextDueDate"] = "10/12/2026" }),
		"encargos negativos":        with(loanRequest(), func(b body) { b["monthlyFees"] = "-1" }),
	} {
		status, out := a.call("POST", "/api/loans", req)
		assert.Equal(t, http.StatusUnprocessableEntity, status, "%s: %v", name, out)
	}
	assert.Equal(t, 0, a.count(`SELECT count(*) FROM loan`))
	status, _ := a.call("POST", "/api/loans/"+unknownID+"/statements",
		body{"outstanding": "1.00", "remainingMonths": 1, "nextDueDate": today, "asOf": today})
	assert.Equal(t, http.StatusNotFound, status)
}

// A alteração troca o salário inteiro: sem fgts, ela é recusada, em vez de
// virar "com FGTS" em silêncio.
func TestUpdateSalaryRequiresFGTS(t *testing.T) {
	a := newAPI(t)
	req := salaryRequest()
	req["fgts"] = false
	_, out := a.call("POST", "/api/salaries", req)
	id := out["salaryId"].(string)

	status, out := a.call("PUT", "/api/salaries/"+id, salaryRequest())
	assert.Equal(t, http.StatusUnprocessableEntity, status, "%v", out)
	_, list := a.call("GET", "/api/salaries", nil)
	assert.Equal(t, false, list["salaries"].([]any)[0].(map[string]any)["fgts"])
}

func TestCreateLoanWithTheIDOfAnotherAccountIsAConflict(t *testing.T) {
	a := newAPI(t)
	checking := a.account("checking")
	req := loanRequest()
	req["loanId"] = checking
	status, out := a.call("POST", "/api/loans", req)
	assert.Equal(t, http.StatusConflict, status, "%v", out)

	req["loanId"] = "0193a1c4-0000-7000-8000-00000000010b"
	status, _ = a.call("POST", "/api/loans", req)
	require.Equal(t, http.StatusCreated, status)
	status, _ = a.call("POST", "/api/loans", req)
	assert.Equal(t, http.StatusOK, status, "o mesmo financiamento de novo")
}
