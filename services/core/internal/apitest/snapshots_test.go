//go:build integration

package apitest

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func snapshot(balance, asOf string) body {
	return body{"balance": balance, "asOf": asOf}
}

func TestRecordSnapshot(t *testing.T) {
	a := newAPI(t)
	fgts := a.account("fgts")

	status, out := a.call("POST", "/api/accounts/"+fgts+"/snapshots", snapshot("18450.32", "2026-11-10"))
	require.Equal(t, http.StatusCreated, status, "%v", out)
	assert.Equal(t, "18450.32", out["balance"])
	assert.Equal(t, "2026-11-10", out["asOf"])
	assert.EqualValues(t, 2, out["accountVersion"])

	available, _, version := a.balance(fgts)
	assert.Equal(t, "18450.32", available)
	assert.EqualValues(t, 2, version)

	events := a.events()
	require.Len(t, events, 2)
	assert.Equal(t, "evt.balance.updated", events[1].Subject)
	assert.Equal(t, "snapshot", events[1].Payload["reason"])
	assert.Equal(t, "18450.32", events[1].Payload["available"])
	assert.EqualValues(t, 2, events[1].Payload["accountVersion"])
}

func TestAccountBalanceIsTheMostRecentSnapshot(t *testing.T) {
	a := newAPI(t)
	fgts := a.account("fgts")
	post := func(balance, asOf string) {
		status, out := a.call("POST", "/api/accounts/"+fgts+"/snapshots", snapshot(balance, asOf))
		require.Equal(t, http.StatusCreated, status, "%v", out)
	}

	post("2000.00", "2026-10-10")
	post("1000.00", "2026-09-10") // uma data mais antiga, informada depois
	available, _, _ := a.balance(fgts)
	assert.Equal(t, "2000.00", available, "vale o saldo da data mais recente")

	post("2100.50", "2026-10-10") // a mesma data de novo: corrige o valor
	available, _, version := a.balance(fgts)
	assert.Equal(t, "2100.50", available)
	assert.EqualValues(t, 4, version, "todo saldo informado sobe a versão")
	assert.Equal(t, 2, a.count(`SELECT count(*) FROM balance_snapshot`), "um registro por data")

	post("0", "2026-11-01")
	available, _, _ = a.balance(fgts)
	assert.Equal(t, "0.00", available, "zero é um saldo válido")
}

func TestRecordSnapshotRefusesInvalidRequests(t *testing.T) {
	a := newAPI(t)
	fgts := a.account("fgts")

	for name, req := range map[string]body{
		"saldo negativo": snapshot("-1.00", today),
		"três casas":     snapshot("1.001", today),
		"sem saldo":      {"asOf": today},
		"data errada":    snapshot("10.00", "10/11/2026"),
		"data futura":    snapshot("10.00", time.Now().AddDate(0, 0, 3).Format("2006-01-02")),
		"sem data":       {"balance": "10.00"},
	} {
		status, out := a.call("POST", "/api/accounts/"+fgts+"/snapshots", req)
		assert.Equal(t, http.StatusUnprocessableEntity, status, "%s: %v", name, out)
	}

	status, _ := a.call("POST", "/api/accounts/"+a.account("checking")+"/snapshots", snapshot("10.00", today))
	assert.Equal(t, http.StatusUnprocessableEntity, status, "conta com extrato não aceita saldo informado")
	status, _ = a.call("POST", "/api/accounts/"+unknownID+"/snapshots", snapshot("10.00", today))
	assert.Equal(t, http.StatusNotFound, status)
	status, _ = a.call("POST", "/api/accounts/abc/snapshots", snapshot("10.00", today))
	assert.Equal(t, http.StatusBadRequest, status)
	status, _ = a.call("POST", "/api/accounts/"+fgts+"/snapshots", `{"balance": 10}`)
	assert.Equal(t, http.StatusBadRequest, status, "o saldo é texto, e não número")

	_, _, version := a.balance(fgts)
	assert.EqualValues(t, 1, version)
}

func TestListSnapshots(t *testing.T) {
	a := newAPI(t)
	fgts := a.account("fgts")
	for asOf, balance := range map[string]string{"2026-09-10": "1000.00", "2026-11-10": "3000.00", "2026-10-10": "2000.00"} {
		status, _ := a.call("POST", "/api/accounts/"+fgts+"/snapshots", snapshot(balance, asOf))
		require.Equal(t, http.StatusCreated, status)
	}

	status, out := a.call("GET", "/api/accounts/"+fgts+"/snapshots", nil)
	require.Equal(t, http.StatusOK, status)
	var balances []string
	for _, item := range out["snapshots"].([]any) {
		balances = append(balances, item.(body)["balance"].(string))
	}
	assert.Equal(t, []string{"3000.00", "2000.00", "1000.00"}, balances, "do mais recente para o mais antigo")

	status, _ = a.call("GET", "/api/accounts/"+unknownID+"/snapshots", nil)
	assert.Equal(t, http.StatusNotFound, status)
	_, out = a.call("GET", "/api/accounts/"+a.account("pension")+"/snapshots", nil)
	assert.Equal(t, []any{}, out["snapshots"])
}
