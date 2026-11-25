package chat

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/services/assistant/internal/tools"
)

// TestFakeClaude não é um teste: é o Claude Code falso. O Runner roda o
// próprio binário de teste com -test.run=TestFakeClaude, e o token
// ("fake-...") diz o que fazer. Fora disso, não faz nada.
func TestFakeClaude(t *testing.T) {
	token := os.Getenv("CLAUDE_CODE_OAUTH_TOKEN")
	if !strings.HasPrefix(token, "fake-") {
		return
	}
	args := os.Args
	value := func(flag string) string {
		for i, a := range args {
			if a == flag && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}
	var config struct {
		MCPServers map[string]struct {
			Env map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	_ = json.Unmarshal([]byte(value("--mcp-config")), &config)
	env := config.MCPServers["carteira"].Env
	// O que o Claude Code recebeu fica na pasta da conversa, para o teste conferir.
	_ = os.WriteFile("received.json", must(json.Marshal(map[string]any{
		"prompt": value("-p"), "resume": value("--resume"), "model": value("--model"), "tools": value("--tools"),
		"allowed": value("--allowedTools"), "home": os.Getenv("HOME"), "apiKey": os.Getenv("ANTHROPIC_API_KEY"),
		"profile": env["PROFILE_ID"],
	})), 0o600)

	emit := func(v any) { fmt.Println(string(must(json.Marshal(v)))) }
	if strings.Contains(token, "bad") {
		emit(map[string]any{"type": "result", "is_error": true, "result": "Invalid OAuth token · Please run /login"})
		os.Exit(1)
	}
	emit(map[string]any{"type": "system", "subtype": "init", "session_id": "sess-1"})
	if strings.Contains(value("-p"), "holerite") {
		// O que o servidor MCP faria, em modo de proposta.
		body := must(json.Marshal(map[string]any{
			"conversationId": env["CONVERSATION_ID"], "tool": "save_salary", "title": "Salvar salário",
			"input": map[string]any{"name": "Empresa X", "gross": "8000.00", "net": "6240.50", "payDay": 5},
		}))
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, env["PROPOSALS_URL"], bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = res.Body.Close()
		}
		if err != nil || res.StatusCode != http.StatusCreated {
			emit(map[string]any{"type": "result", "is_error": true, "result": "proposta recusada"})
			os.Exit(1)
		}
		emit(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{
			{"type": "tool_use", "name": "Read"},
			{"type": "tool_use", "name": "mcp__carteira__list_salaries"},
			{"type": "tool_use", "name": "mcp__carteira__save_salary"},
			{"type": "text", "text": "Propus o salário."},
		}}})
		emit(map[string]any{"type": "result", "result": "Propus o salário de R$ 6.240,50. Confirme no painel.", "session_id": "sess-1"})
		os.Exit(0)
	}
	emit(map[string]any{"type": "result", "result": "ok", "session_id": "sess-1"})
	os.Exit(0)
}

func must(raw []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return raw
}

type memoryTokens struct {
	mu    sync.Mutex
	token string
}

func (m *memoryTokens) Get(context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.token, nil
}

func (m *memoryTokens) Set(_ context.Context, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.token = token
	return nil
}

type fixture struct {
	t   *testing.T
	api *httptest.Server
	// profile, se não for vazio, vai no cabeçalho X-Profile-Id.
	profile string
	store   *Store
	tokens  *memoryTokens
	// O que o Core falso recebeu.
	mu        sync.Mutex
	coreCalls []string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, tokens: &memoryTokens{}}
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		call := r.Method + " " + r.URL.Path + " " + string(raw)
		if profile := r.Header.Get("X-Profile-Id"); profile != "" {
			call += " [perfil " + profile + "]"
		}
		f.coreCalls = append(f.coreCalls, call)
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"salaryId": "s1", "version": 1}`))
	}))
	t.Cleanup(core.Close)

	var err error
	f.store, err = NewStore(t.TempDir())
	require.NoError(t, err)
	service := &Service{
		Store:  f.store,
		Tokens: f.tokens,
		Core:   tools.NewCore(core.URL),
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	mux := http.NewServeMux()
	service.Routes(mux)
	f.api = httptest.NewServer(mux)
	t.Cleanup(f.api.Close)
	service.Runner = &Runner{
		Bin: os.Args[0], Args: []string{"-test.run=^TestFakeClaude$", "--"},
		Home: t.TempDir(), MCPBin: "/app/mcp", CoreURL: core.URL,
		ProposalsURL: f.api.URL + "/internal/proposals", Timeout: 30 * time.Second,
	}
	return f
}

func (f *fixture) call(method, path string, body any) (int, map[string]any) {
	f.t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(must(json.Marshal(body)))
	}
	req, err := http.NewRequestWithContext(f.t.Context(), method, f.api.URL+path, reader)
	require.NoError(f.t, err)
	if f.profile != "" {
		req.Header.Set("X-Profile-Id", f.profile)
	}
	res, err := http.DefaultClient.Do(req)
	require.NoError(f.t, err)
	defer func() { _ = res.Body.Close() }()
	var out map[string]any
	raw, _ := io.ReadAll(res.Body)
	if len(raw) > 0 {
		require.NoError(f.t, json.Unmarshal(raw, &out), string(raw))
	}
	return res.StatusCode, out
}

func (f *fixture) received(conversation string) map[string]any {
	var out map[string]any
	raw, err := os.ReadFile(filepath.Join(f.store.Files(conversation), "received.json"))
	require.NoError(f.t, err)
	require.NoError(f.t, json.Unmarshal(raw, &out))
	return out
}

func TestConnectTestsTheTokenBeforeKeepingIt(t *testing.T) {
	f := newFixture(t)
	_, out := f.call("GET", "/api/assistant/status", nil)
	assert.Equal(t, false, out["connected"])

	status, out := f.call("PUT", "/api/assistant/connection", map[string]string{"token": "não é um token"})
	assert.Equal(t, http.StatusUnprocessableEntity, status, "%v", out)

	status, out = f.call("PUT", "/api/assistant/connection", map[string]string{"token": "fake-bad-0123456789abcdef"})
	assert.Equal(t, http.StatusUnprocessableEntity, status, "%v", out)
	assert.Contains(t, out["error"], "não aceitou")
	assert.Empty(t, f.tokens.token, "um token recusado não é guardado")

	status, out = f.call("PUT", "/api/assistant/connection", map[string]string{"token": " fake-ok-0123456789abcdef "})
	require.Equal(t, http.StatusOK, status, "%v", out)
	assert.Equal(t, true, out["connected"])
	assert.Equal(t, "fake-ok-0123456789abcdef", f.tokens.token)
	assert.NotContains(t, fmt.Sprint(out), "fake-ok", "o token nunca volta numa resposta")

	status, _ = f.call("DELETE", "/api/assistant/connection", nil)
	assert.Equal(t, http.StatusNoContent, status)
	assert.Empty(t, f.tokens.token)
}

func TestMessageWithoutConnectionIsRefused(t *testing.T) {
	f := newFixture(t)
	_, c := f.call("POST", "/api/assistant/conversations", nil)
	status, out := f.call("POST", "/api/assistant/conversations/"+c["conversationId"].(string)+"/messages",
		map[string]any{"text": "oi", "model": "opus", "effort": "medium"})
	assert.Equal(t, http.StatusConflict, status, "%v", out)
}

func TestDocumentBecomesAProposalThatThePersonConfirms(t *testing.T) {
	f := newFixture(t)
	f.tokens.token = "fake-ok-0123456789abcdef"
	status, c := f.call("POST", "/api/assistant/conversations", nil)
	require.Equal(t, http.StatusCreated, status)
	id := c["conversationId"].(string)

	pdf := base64.StdEncoding.EncodeToString([]byte("%PDF-1.4 holerite"))
	status, c = f.call("POST", "/api/assistant/conversations/"+id+"/messages", map[string]any{
		"text": "segue meu holerite", "model": "sonnet", "effort": "high",
		"attachments": []map[string]string{{"name": "../holerite nov.pdf", "mediaType": "application/pdf", "data": pdf}},
	})
	require.Equal(t, http.StatusOK, status, "%v", c)

	messages := c["messages"].([]any)
	require.Len(t, messages, 2)
	reply := messages[1].(map[string]any)
	assert.Equal(t, "assistant", reply["role"])
	assert.Contains(t, reply["text"], "Confirme no painel")
	assert.Equal(t, []any{"leu um anexo", "consultou os salários", "propôs: salvar salário"},
		titles(reply["tools"].([]any)))

	// O anexo foi para a pasta da conversa, sem sair dela pelo nome.
	saved, err := os.ReadFile(filepath.Join(f.store.Files(id), "holerite nov.pdf"))
	require.NoError(t, err)
	assert.Equal(t, "%PDF-1.4 holerite", string(saved))
	got := f.received(id)
	assert.Contains(t, got["prompt"], "./holerite nov.pdf")
	assert.Equal(t, "sonnet", got["model"])
	assert.Equal(t, "Read", got["tools"], "das ferramentas do Claude Code, só a leitura")
	assert.Equal(t, "mcp__carteira__*", got["allowed"])
	assert.Empty(t, got["apiKey"], "nenhuma chave de API na frente do token")

	// Nada foi gravado: há uma proposta esperando.
	proposals := c["proposals"].([]any)
	require.Len(t, proposals, 1)
	proposal := proposals[0].(map[string]any)
	assert.Equal(t, "pending", proposal["status"])
	assert.Equal(t, "Salvar salário", proposal["title"])
	assert.Empty(t, f.coreCalls)

	pid := proposal["id"].(string)
	status, c = f.call("POST", "/api/assistant/conversations/"+id+"/proposals/"+pid+"/confirm", nil)
	require.Equal(t, http.StatusOK, status, "%v", c)
	assert.Equal(t, "confirmed", c["proposals"].([]any)[0].(map[string]any)["status"])
	require.Len(t, f.coreCalls, 1)
	assert.Contains(t, f.coreCalls[0], "POST /api/salaries")
	assert.Contains(t, f.coreCalls[0], `"net":"6240.50"`)

	status, _ = f.call("POST", "/api/assistant/conversations/"+id+"/proposals/"+pid+"/confirm", nil)
	assert.Equal(t, http.StatusConflict, status, "confirmar de novo não grava de novo")
	assert.Len(t, f.coreCalls, 1)

	// A mensagem seguinte retoma a sessão e conta ao Claude o que foi decidido.
	status, _ = f.call("POST", "/api/assistant/conversations/"+id+"/messages",
		map[string]any{"text": "e agora?", "model": "opus", "effort": "medium"})
	require.Equal(t, http.StatusOK, status)
	got = f.received(id)
	assert.Equal(t, "sess-1", got["resume"])
	assert.Contains(t, got["prompt"], "Salvar salário: confirmada e gravada")
}

func TestConversationStaysInItsProfile(t *testing.T) {
	const ana = "0193a1c4-0000-7000-8000-0000000000a1"
	f := newFixture(t)
	f.tokens.token = "fake-ok-0123456789abcdef"
	f.profile = "ana"
	status, _ := f.call("POST", "/api/assistant/conversations", nil)
	assert.Equal(t, http.StatusUnprocessableEntity, status, "o perfil é um UUID")

	f.profile = ana
	status, c := f.call("POST", "/api/assistant/conversations", nil)
	require.Equal(t, http.StatusCreated, status, "%v", c)
	assert.Equal(t, ana, c["profileId"])
	id := c["conversationId"].(string)

	// O painel muda de perfil no meio da conversa: ela continua no da Ana.
	f.profile = ""
	_, c = f.call("POST", "/api/assistant/conversations/"+id+"/messages",
		map[string]any{"text": "holerite em texto", "model": "haiku", "effort": "low"})
	assert.Equal(t, ana, f.received(id)["profile"], "o servidor MCP lê e propõe no perfil da conversa")
	pid := c["proposals"].([]any)[0].(map[string]any)["id"].(string)
	status, _ = f.call("POST", "/api/assistant/conversations/"+id+"/proposals/"+pid+"/confirm", nil)
	require.Equal(t, http.StatusOK, status)
	require.Len(t, f.coreCalls, 1)
	assert.Contains(t, f.coreCalls[0], "POST /api/salaries")
	assert.Contains(t, f.coreCalls[0], "[perfil "+ana+"]", "e grava no perfil da conversa")
}

func titles(items []any) []any {
	var out []any
	for _, item := range items {
		out = append(out, item.(map[string]any)["title"])
	}
	return out
}

func TestProposalsOnlyFromInsideTheContainer(t *testing.T) {
	f := newFixture(t)
	mux := http.NewServeMux()
	(&Service{Store: f.store, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}).Routes(mux)
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/internal/proposals", strings.NewReader(`{}`))
	req.RemoteAddr = "172.18.0.5:41000"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestRejectedProposalWritesNothing(t *testing.T) {
	f := newFixture(t)
	f.tokens.token = "fake-ok-0123456789abcdef"
	_, c := f.call("POST", "/api/assistant/conversations", nil)
	id := c["conversationId"].(string)
	_, c = f.call("POST", "/api/assistant/conversations/"+id+"/messages",
		map[string]any{"text": "holerite em texto", "model": "haiku", "effort": "low"})
	pid := c["proposals"].([]any)[0].(map[string]any)["id"].(string)

	status, c := f.call("POST", "/api/assistant/conversations/"+id+"/proposals/"+pid+"/reject", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, "rejected", c["proposals"].([]any)[0].(map[string]any)["status"])
	assert.Empty(t, f.coreCalls)
}

func TestInvalidMessages(t *testing.T) {
	f := newFixture(t)
	f.tokens.token = "fake-ok-0123456789abcdef"
	_, c := f.call("POST", "/api/assistant/conversations", nil)
	path := "/api/assistant/conversations/" + c["conversationId"].(string) + "/messages"
	for name, body := range map[string]map[string]any{
		"vazia":            {"text": " ", "model": "opus", "effort": "low"},
		"modelo estranho":  {"text": "oi", "model": "gpt", "effort": "low"},
		"tipo de arquivo":  {"text": "oi", "model": "opus", "effort": "low", "attachments": []map[string]string{{"name": "a.exe", "mediaType": "application/x-msdownload", "data": "AA=="}}},
		"base64 estragado": {"text": "oi", "model": "opus", "effort": "low", "attachments": []map[string]string{{"name": "a.pdf", "mediaType": "application/pdf", "data": "%%%"}}},
	} {
		status, out := f.call("POST", path, body)
		assert.Equal(t, http.StatusUnprocessableEntity, status, "%s: %v", name, out)
	}
	status, _ := f.call("POST", "/api/assistant/conversations/0193a1c4-0000-7000-8000-0000000000ff/messages",
		map[string]any{"text": "oi", "model": "opus", "effort": "low"})
	assert.Equal(t, http.StatusNotFound, status)
}

func TestParseKeepsTheResultAndTheSession(t *testing.T) {
	stream := strings.Join([]string{
		`{"type":"system","subtype":"init","session_id":"abc","mcp_servers":[{"name":"carteira","status":"connected"}]}`,
		`não é JSON`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Olhando..."},{"type":"tool_use","name":"mcp__carteira__get_projection"}]}}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"Em 10 anos: R$ 1,4 mi.","session_id":"abc"}`,
	}, "\n")
	reply, state := parse(strings.NewReader(stream))
	assert.False(t, state.isError)
	assert.Equal(t, "abc", reply.SessionID)
	assert.Equal(t, "Em 10 anos: R$ 1,4 mi.", reply.Text)
	assert.Equal(t, []ToolUse{{Name: "get_projection", Title: "consultou a projeção"}}, reply.Tools)
}
