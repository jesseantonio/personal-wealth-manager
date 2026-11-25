package tools

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// session liga um cliente MCP ao servidor, em memória, com um Core falso.
func session(t *testing.T, core http.HandlerFunc) *mcp.ClientSession {
	t.Helper()
	fake := httptest.NewServer(core)
	t.Cleanup(fake.Close)

	serverSide, clientSide := mcp.NewInMemoryTransports()
	server := NewServer(NewCore(fake.URL), "test", nil)
	_, err := server.Connect(t.Context(), serverSide, nil)
	require.NoError(t, err)
	client := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	cs, err := client.Connect(t.Context(), clientSide, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func resultText(t *testing.T, r *mcp.CallToolResult) string {
	t.Helper()
	require.Len(t, r.Content, 1)
	return r.Content[0].(*mcp.TextContent).Text
}

func TestReadToolsAreMarkedReadOnly(t *testing.T) {
	cs := session(t, func(http.ResponseWriter, *http.Request) {})
	list, err := cs.ListTools(t.Context(), nil)
	require.NoError(t, err)

	readOnly := map[string]bool{}
	for _, tool := range list.Tools {
		readOnly[tool.Name] = tool.Annotations.ReadOnlyHint
	}
	assert.True(t, readOnly["get_projection"])
	assert.True(t, readOnly["simulate_prepayment"])
	assert.False(t, readOnly["record_transaction"], "quem grava pede confirmação")
	assert.False(t, readOnly["create_loan"])
	assert.Len(t, list.Tools, 32)
}

func TestProjectionGoesYearByYear(t *testing.T) {
	var query string
	cs := session(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/analytics/projection", r.URL.Path)
		query = r.URL.RawQuery
		months := make([]map[string]string, 24)
		for i := range months {
			months[i] = map[string]string{"month": "m"}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"months": months, "start": "2026-12"})
	})
	r, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "get_projection", Arguments: map[string]any{"years": 2, "expenses": "3000.00"},
	})
	require.NoError(t, err)
	require.False(t, r.IsError, resultText(t, r))
	assert.Contains(t, query, "months=24")
	assert.Contains(t, query, "expenses=3000.00")

	var body struct {
		Months []any `json:"months"`
	}
	require.NoError(t, json.Unmarshal([]byte(resultText(t, r)), &body))
	assert.Len(t, body.Months, 2, "o fim de cada ano")
}

func TestWriteToolsSendTheBodyAndReportCoreErrors(t *testing.T) {
	var got map[string]any
	cs := session(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/accounts/abc/transactions", r.URL.Path)
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &got)
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error": "saldo insuficiente"}`))
	})
	r, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "record_transaction",
		Arguments: map[string]any{
			"accountId": "abc", "kind": "expense", "amount": "50.00", "category": "mercado", "occurredOn": "2026-11-16",
		},
	})
	require.NoError(t, err)
	assert.True(t, r.IsError, "o erro do Core volta como erro da ferramenta")
	assert.Contains(t, resultText(t, r), "saldo insuficiente")
	assert.Equal(t, "50.00", got["amount"])
	assert.Equal(t, "mercado", got["category"])
}

func TestSaveSalaryUpdateKeepsWhatWasNotGiven(t *testing.T) {
	var method, path string
	var sent map[string]any
	cs := session(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"salaries": [{"salaryId": "s1", "fgts": false, "vacationMonth": 3}]}`))
			return
		}
		method, path = r.Method, r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &sent)
		_, _ = w.Write([]byte(`{"salaryId": "s1"}`))
	})
	r, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "save_salary",
		Arguments: map[string]any{
			"salaryId": "s1", "name": "Empresa", "gross": "8000.00", "net": "7000.00", "payDay": 5,
		},
	})
	require.NoError(t, err)
	require.False(t, r.IsError, resultText(t, r))
	assert.Equal(t, http.MethodPut, method)
	assert.Equal(t, "/api/salaries/s1", path)
	assert.Equal(t, false, sent["fgts"], "sem carteira continua sem carteira")
	assert.EqualValues(t, 3, sent["vacationMonth"])
	assert.Equal(t, "7000.00", sent["net"])

	r, err = cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "save_salary",
		Arguments: map[string]any{"salaryId": "outro", "name": "x", "gross": "1.00", "net": "1.00", "payDay": 1},
	})
	require.NoError(t, err)
	assert.True(t, r.IsError, "um salário que não existe")
}

func TestCoreDown(t *testing.T) {
	serverSide, clientSide := mcp.NewInMemoryTransports()
	_, err := NewServer(NewCore("http://127.0.0.1:1"), "test", nil).Connect(t.Context(), serverSide, nil)
	require.NoError(t, err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(t.Context(), clientSide, nil)
	require.NoError(t, err)
	defer func() { _ = cs.Close() }()

	r, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_accounts", Arguments: map[string]any{}})
	require.NoError(t, err)
	assert.True(t, r.IsError)
	assert.Contains(t, resultText(t, r), "o Core não respondeu")
}

// No chat do painel, gravar vira proposta: o Core não é chamado.
func TestWriteToolsOnlyProposeInsideTheChat(t *testing.T) {
	coreCalled := false
	core := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { coreCalled = true }))
	defer core.Close()
	var proposal map[string]any
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &proposal)
		w.WriteHeader(http.StatusCreated)
	}))
	defer panel.Close()

	serverSide, clientSide := mcp.NewInMemoryTransports()
	_, err := NewServer(NewCore(core.URL), "test", NewProposals(panel.URL, "c1")).Connect(t.Context(), serverSide, nil)
	require.NoError(t, err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(t.Context(), clientSide, nil)
	require.NoError(t, err)
	defer func() { _ = cs.Close() }()

	r, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "record_balance",
		Arguments: map[string]any{"accountId": "a1", "balance": "18450.32", "asOf": "2026-11-16"},
	})
	require.NoError(t, err)
	require.False(t, r.IsError, resultText(t, r))
	assert.Contains(t, resultText(t, r), "NÃO gravada")
	assert.False(t, coreCalled)
	assert.Equal(t, "c1", proposal["conversationId"])
	assert.Equal(t, "record_balance", proposal["tool"])
	assert.Equal(t, "18450.32", proposal["input"].(map[string]any)["balance"])

	// Confirmada no painel, a mesma ferramenta grava.
	_, err = Execute(t.Context(), NewCore(core.URL), "record_balance", json.RawMessage(`{"accountId":"a1","balance":"1.00","asOf":"2026-11-16"}`))
	require.NoError(t, err)
	assert.True(t, coreCalled)
}
