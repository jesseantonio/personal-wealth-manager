//go:build integration

package apitest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/db"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/testenv"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/ledger"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/orders"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/profile"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/strategy"
	"github.com/jesseantonio/personal-wealth-manager/services/core/migrations"
)

const (
	today = "2026-11-16"
	// unknownID é um UUID válido que não é de nenhuma conta, ordem ou assinatura.
	unknownID = "0193a1c4-0000-7000-8000-0000000000ff"
)

// api é o Core de um teste: as rotas de verdade, num schema só dele.
type api struct {
	t    *testing.T
	mux  *http.ServeMux
	pool *pgxpool.Pool
	// profile, se não for vazio, vai no cabeçalho X-Profile-Id.
	profile string
}

// as devolve o mesmo Core, chamado no perfil dado.
func (a *api) as(profileID string) *api {
	other := *a
	other.profile = profileID
	return &other
}

func newAPI(t *testing.T) *api {
	t.Helper()
	pool := testenv.Postgres(t)
	require.NoError(t, db.Migrate(context.Background(), pool, migrations.FS))

	log := testenv.Logger(t)
	mux := http.NewServeMux()
	ledger.New(pool, envelope.Default, log).Routes(mux)
	saga := orders.New(pool, envelope.Default, log, time.Minute)
	saga.Routes(mux)
	strategy.New(pool, envelope.Default, log, saga, time.UTC).Routes(mux)
	profile.New(pool, log).Routes(mux)
	return &api{t: t, mux: mux, pool: pool}
}

// body é o corpo JSON de uma resposta.
type body = map[string]any

// with devolve base depois de change mexer nele: um pedido válido com um
// campo trocado, para os testes de pedido inválido.
func with(base body, change func(body)) body {
	change(base)
	return base
}

// call faz a requisição e devolve o status e o corpo. payload pode ser um
// valor que vira JSON, um texto que vai como está, ou nil.
func (a *api) call(method, path string, payload any) (int, body) {
	a.t.Helper()
	status, out, _ := a.callFull(method, path, payload)
	return status, out
}

func (a *api) callFull(method, path string, payload any) (int, body, http.Header) {
	a.t.Helper()
	var raw []byte
	switch p := payload.(type) {
	case nil:
	case string:
		raw = []byte(p)
	default:
		var err error
		raw, err = json.Marshal(p)
		require.NoError(a.t, err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(a.t.Context(), method, path, bytes.NewReader(raw))
	if a.profile != "" {
		req.Header.Set(profile.Header, a.profile)
	}
	a.mux.ServeHTTP(rec, req)

	var out body
	if rec.Body.Len() > 0 {
		require.NoError(a.t, json.Unmarshal(rec.Body.Bytes(), &out), "resposta: %s", rec.Body.String())
	}
	return rec.Code, out, rec.Header()
}

// account cria uma conta do tipo dado e devolve o id.
func (a *api) account(accountType string) string {
	a.t.Helper()
	req := body{"name": "Conta " + accountType, "type": accountType}
	if accountType == "credit_card" {
		req["creditLimit"] = "500.00"
	}
	status, out := a.call("POST", "/api/accounts", req)
	require.Equal(a.t, http.StatusCreated, status, "%v", out)
	return out["accountId"].(string)
}

// funded cria uma conta com extrato e lança uma receita de amount nela.
func (a *api) funded(accountType, amount string) string {
	a.t.Helper()
	id := a.account(accountType)
	status, out := a.call("POST", "/api/accounts/"+id+"/transactions",
		body{"kind": "income", "amount": amount, "category": "salário", "occurredOn": today})
	require.Equal(a.t, http.StatusCreated, status, "%v", out)
	return id
}

// balance devolve o saldo disponível, o reservado e a versão da conta.
func (a *api) balance(id string) (available, reserved string, version float64) {
	a.t.Helper()
	status, out := a.call("GET", "/api/accounts/"+id, nil)
	require.Equal(a.t, http.StatusOK, status, "%v", out)
	return out["available"].(string), out["reserved"].(string), out["accountVersion"].(float64)
}

// event é uma mensagem gravada na outbox.
type event struct {
	Subject       string
	CorrelationID string
	Payload       body
}

// events devolve as mensagens da outbox, na ordem em que foram gravadas.
func (a *api) events() []event {
	a.t.Helper()
	rows, err := a.pool.Query(context.Background(), `
		SELECT subject, envelope->>'correlationId', envelope->'payload' FROM outbox ORDER BY id`)
	require.NoError(a.t, err)
	events, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (event, error) {
		var (
			e   event
			raw []byte
		)
		if err := row.Scan(&e.Subject, &e.CorrelationID, &raw); err != nil {
			return e, err
		}
		return e, json.Unmarshal(raw, &e.Payload)
	})
	require.NoError(a.t, err)
	return events
}

// count devolve o resultado de um SELECT count(*).
func (a *api) count(query string, args ...any) int {
	a.t.Helper()
	var n int
	require.NoError(a.t, a.pool.QueryRow(context.Background(), query, args...).Scan(&n))
	return n
}
