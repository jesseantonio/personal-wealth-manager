package chat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
	"github.com/jesseantonio/personal-wealth-manager/services/assistant/internal/tools"
)

// Limites de uma mensagem: o texto, os anexos e o corpo inteiro (os anexos
// vão em base64, um terço maiores).
const (
	maxText        = 20_000
	maxAttachments = 10
	maxFiles       = 20 << 20
	maxMessageBody = 30 << 20
)

// Os tipos de arquivo que a pessoa pode anexar: documentos, imagens e
// extratos em texto.
var mediaTypes = map[string]bool{
	"application/pdf": true, "image/png": true, "image/jpeg": true, "image/webp": true, "image/gif": true,
	"text/plain": true, "text/csv": true, "application/x-ofx": true, "application/ofx": true,
}

// Service é o chat: as rotas e o que elas usam.
type Service struct {
	Store  *Store
	Runner *Runner
	Tokens Tokens
	Core   *tools.Core
	Log    *slog.Logger
}

// Routes registra as rotas. As de /api/assistant chegam pelo Core (o painel);
// a de /internal só aceita chamadas do próprio contêiner: é por ela que o
// servidor MCP, rodando dentro do Claude Code, entrega as propostas.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/assistant/status", s.handleStatus)
	mux.HandleFunc("PUT /api/assistant/connection", s.handleConnect)
	mux.HandleFunc("DELETE /api/assistant/connection", s.handleDisconnect)
	mux.HandleFunc("POST /api/assistant/conversations", s.handleCreate)
	mux.HandleFunc("GET /api/assistant/conversations/{id}", s.handleGet)
	mux.HandleFunc("POST /api/assistant/conversations/{id}/messages", s.handleMessage)
	mux.HandleFunc("POST /api/assistant/conversations/{id}/proposals/{pid}/{decision}", s.handleDecision)
	mux.HandleFunc("POST /internal/proposals", s.handleProposal)
}

// ---------- Conexão ----------

type status struct {
	Connected bool     `json:"connected"`
	Models    []Option `json:"models"`
	Efforts   []Option `json:"efforts"`
}

func (s *Service) handleStatus(w http.ResponseWriter, r *http.Request) {
	token, err := s.Tokens.Get(r.Context())
	if err != nil {
		s.Log.Warn("chat: o segredo do token não respondeu", "error", err)
		svc.WriteError(w, http.StatusServiceUnavailable, "o cofre de segredos não respondeu; tente de novo")
		return
	}
	svc.WriteJSON(w, http.StatusOK, status{Connected: token != "", Models: Models, Efforts: Efforts})
}

// tokenRe é a forma de um token: sem espaços, de tamanho razoável.
var tokenRe = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{20,1000}$`)

func (s *Service) handleConnect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if !svc.Decode(w, r, &req) {
		return
	}
	token := strings.TrimSpace(req.Token)
	if !tokenRe.MatchString(token) {
		svc.WriteError(w, http.StatusUnprocessableEntity,
			"isso não parece um token: cole a linha que o claude setup-token mostrou, inteira")
		return
	}
	// O token é testado com uma pergunta mínima antes de ser guardado.
	dir, err := os.MkdirTemp("", "check-")
	if err != nil {
		svc.Fail(w, r, s.Log, err)
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()
	check := *s.Runner
	check.Timeout = 90 * time.Second
	if _, err := check.Run(r.Context(), Turn{
		ConversationID: "check", Dir: dir, Prompt: "Responda apenas: ok", Model: "haiku", Effort: "low", Token: token,
	}); err != nil {
		s.Log.Warn("chat: o token não passou no teste", "error", err)
		message := "o teste do token falhou: " + err.Error()
		if errors.Is(err, ErrAuth) {
			message = "o Claude Code não aceitou o token: gere outro com claude setup-token e cole aqui"
		}
		svc.WriteError(w, http.StatusUnprocessableEntity, message)
		return
	}
	if err := s.Tokens.Set(r.Context(), token); err != nil {
		svc.Fail(w, r, s.Log, err)
		return
	}
	s.Log.Info("chat: assinatura do Claude conectada")
	svc.WriteJSON(w, http.StatusOK, status{Connected: true, Models: Models, Efforts: Efforts})
}

func (s *Service) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	if err := s.Tokens.Set(r.Context(), ""); err != nil {
		svc.Fail(w, r, s.Log, err)
		return
	}
	s.Log.Info("chat: assinatura do Claude desconectada")
	w.WriteHeader(http.StatusNoContent)
}

// ---------- Conversas ----------

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	// A conversa é do perfil escolhido no painel, que o Core repassa.
	profileID := strings.TrimSpace(r.Header.Get("X-Profile-Id"))
	if _, err := uuid.Parse(profileID); profileID != "" && err != nil {
		svc.WriteError(w, http.StatusUnprocessableEntity, "X-Profile-Id deve ser um UUID")
		return
	}
	c, err := s.Store.Create(profileID)
	if err != nil {
		svc.Fail(w, r, s.Log, err)
		return
	}
	svc.WriteJSON(w, http.StatusCreated, c)
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	c, _, err := s.Store.Get(r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, c)
}

func (s *Service) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, ErrNotFound) {
		svc.WriteError(w, http.StatusNotFound, err.Error())
		return
	}
	svc.Fail(w, r, s.Log, err)
}

type messageRequest struct {
	Text        string `json:"text"`
	Model       string `json:"model"`
	Effort      string `json:"effort"`
	Attachments []struct {
		Name      string `json:"name"`
		MediaType string `json:"mediaType"`
		Data      string `json:"data"` // base64
	} `json:"attachments"`
}

// safeName tira do nome do arquivo o que não serve num nome de arquivo.
var unsafeName = regexp.MustCompile(`[^\p{L}\p{N}._ -]+`)

func safeName(name string) string {
	name = unsafeName.ReplaceAllString(filepath.Base(strings.TrimSpace(name)), "_")
	if name == "" || name == "." || name == ".." {
		name = "anexo"
	}
	if len(name) > 100 {
		name = name[len(name)-100:]
	}
	return name
}

// handleMessage manda uma mensagem ao Claude e espera a resposta. Pode levar
// minutos: o Claude lê os anexos e consulta a carteira.
func (s *Service) handleMessage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req messageRequest
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMessageBody))
	if err == nil {
		err = json.Unmarshal(body, &req)
	}
	if err != nil {
		svc.WriteError(w, http.StatusBadRequest, "pedido inválido (ou maior que 30 MB): "+err.Error())
		return
	}
	text := strings.TrimSpace(req.Text)
	switch {
	case text == "" && len(req.Attachments) == 0:
		svc.WriteError(w, http.StatusUnprocessableEntity, "escreva uma mensagem ou anexe um arquivo")
		return
	case utf8.RuneCountInString(text) > maxText:
		svc.WriteError(w, http.StatusUnprocessableEntity, fmt.Sprintf("a mensagem tem no máximo %d caracteres", maxText))
		return
	case len(req.Attachments) > maxAttachments:
		svc.WriteError(w, http.StatusUnprocessableEntity, fmt.Sprintf("no máximo %d anexos por mensagem", maxAttachments))
		return
	case !valid(Models, req.Model) || !valid(Efforts, req.Effort):
		svc.WriteError(w, http.StatusUnprocessableEntity, "modelo ou esforço desconhecido")
		return
	}

	token, err := s.Tokens.Get(r.Context())
	if err != nil {
		svc.WriteError(w, http.StatusServiceUnavailable, "o cofre de segredos não respondeu; tente de novo")
		return
	}
	if token == "" {
		svc.WriteError(w, http.StatusConflict, "conecte a sua assinatura do Claude primeiro")
		return
	}
	if _, _, err := s.Store.Get(id); err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.Store.Begin(id) {
		svc.WriteError(w, http.StatusConflict, "o Claude ainda está respondendo a mensagem anterior")
		return
	}
	defer s.Store.End(id)

	// Os anexos vão para a pasta da conversa, de onde o Claude Code os lê.
	var attachments []Attachment
	total := 0
	for _, a := range req.Attachments {
		if !mediaTypes[a.MediaType] {
			svc.WriteError(w, http.StatusUnprocessableEntity,
				fmt.Sprintf("%s: tipo de arquivo não aceito (PDF, imagem, OFX, CSV ou texto)", a.Name))
			return
		}
		data, err := base64.StdEncoding.DecodeString(a.Data)
		if err != nil {
			svc.WriteError(w, http.StatusUnprocessableEntity, a.Name+": o conteúdo não está em base64")
			return
		}
		if total += len(data); total > maxFiles {
			svc.WriteError(w, http.StatusUnprocessableEntity, "os anexos passam de 20 MB")
			return
		}
		name := safeName(a.Name)
		if err := os.WriteFile(filepath.Join(s.Store.Files(id), name), data, 0o600); err != nil {
			svc.Fail(w, r, s.Log, err)
			return
		}
		attachments = append(attachments, Attachment{Name: name, MediaType: a.MediaType, Size: len(data)})
	}

	var (
		sessionID string
		profileID string
		decided   []string
	)
	if _, err := s.Store.Update(id, func(c *Conversation, session *string) error {
		profileID = c.ProfileID
		c.Messages = append(c.Messages, Message{
			ID: newID(), Role: "user", Text: text, Attachments: attachments, At: time.Now().UTC(),
		})
		sessionID = *session
		decided = report(c)
		return nil
	}); err != nil {
		svc.Fail(w, r, s.Log, err)
		return
	}

	prompt := text
	if len(decided) > 0 {
		// O Claude só sabe do que a pessoa decidiu no painel por aqui.
		prompt = "[Desde a última mensagem, no painel: " + strings.Join(decided, "; ") + "]\n\n" + prompt
	}
	if len(attachments) > 0 {
		var names []string
		for _, a := range attachments {
			names = append(names, "./"+a.Name)
		}
		prompt = strings.TrimSpace(prompt + "\n\nArquivos anexados (na pasta atual): " + strings.Join(names, ", "))
	}
	log := s.Log.With("correlationId", id, "conversationId", id)
	log.Info("chat: mensagem para o Claude", "model", req.Model, "effort", req.Effort, "attachments", len(attachments))
	started := time.Now()
	// A mensagem continua mesmo se o navegador desistir de esperar: a resposta
	// fica na conversa.
	reply, runErr := s.Runner.Run(context.WithoutCancel(r.Context()), Turn{
		ConversationID: id, ProfileID: profileID, SessionID: sessionID, Dir: s.Store.Files(id),
		Prompt: prompt, Model: req.Model, Effort: req.Effort, Token: token,
	})
	c, err := s.Store.Update(id, func(c *Conversation, session *string) error {
		if runErr != nil {
			c.Messages = append(c.Messages, Message{ID: newID(), Role: "error", Text: runErr.Error(), At: time.Now().UTC()})
			return nil
		}
		if reply.SessionID != "" {
			*session = reply.SessionID
		}
		c.Messages = append(c.Messages, Message{
			ID: newID(), Role: "assistant", Text: reply.Text, Tools: reply.Tools, Model: req.Model, At: time.Now().UTC(),
		})
		return nil
	})
	if err != nil {
		svc.Fail(w, r, s.Log, err)
		return
	}
	if runErr != nil {
		log.Warn("chat: o Claude não respondeu", "error", runErr, "seconds", time.Since(started).Seconds())
	} else {
		log.Info("chat: o Claude respondeu", "tools", len(reply.Tools), "seconds", time.Since(started).Seconds())
	}
	svc.WriteJSON(w, http.StatusOK, c)
}

// ---------- Propostas ----------

// handleProposal recebe uma proposta do servidor MCP, que roda dentro do
// Claude Code, neste contêiner. Só aceita chamadas de dentro dele.
func (s *Service) handleProposal(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		svc.WriteError(w, http.StatusForbidden, "só o servidor MCP do próprio assistente manda propostas")
		return
	}
	var req struct {
		ConversationID string          `json:"conversationId"`
		Tool           string          `json:"tool"`
		Title          string          `json:"title"`
		Input          json.RawMessage `json:"input"`
	}
	if !svc.Decode(w, r, &req) {
		return
	}
	proposal := Proposal{
		ID: newID(), Tool: req.Tool, Title: tools.Title(req.Tool), Input: req.Input,
		Status: ProposalPending, CreatedAt: time.Now().UTC(),
	}
	if _, err := s.Store.Update(req.ConversationID, func(c *Conversation, _ *string) error {
		c.Proposals = append(c.Proposals, proposal)
		return nil
	}); err != nil {
		s.fail(w, r, err)
		return
	}
	s.Log.Info("chat: proposta do Claude", "correlationId", req.ConversationID, "tool", req.Tool, "proposalId", proposal.ID)
	svc.WriteJSON(w, http.StatusCreated, proposal)
}

// handleDecision confirma (grava pela API do Core) ou recusa uma proposta.
// Uma proposta só é decidida uma vez: a segunda decisão responde 409.
func (s *Service) handleDecision(w http.ResponseWriter, r *http.Request) {
	id, pid, decision := r.PathValue("id"), r.PathValue("pid"), r.PathValue("decision")
	if decision != "confirm" && decision != "reject" {
		svc.WriteError(w, http.StatusNotFound, "decisão desconhecida: use confirm ou reject")
		return
	}
	// A proposta é marcada antes de gravar: dois cliques seguidos não gravam
	// duas vezes.
	var (
		proposal  Proposal
		profileID string
	)
	_, err := s.Store.Update(id, func(c *Conversation, _ *string) error {
		for i := range c.Proposals {
			if c.Proposals[i].ID != pid {
				continue
			}
			if c.Proposals[i].Status != ProposalPending {
				return errDecided
			}
			profileID = c.ProfileID
			now := time.Now().UTC()
			c.Proposals[i].DecidedAt = &now
			c.Proposals[i].Status = ProposalRejected
			if decision == "confirm" {
				c.Proposals[i].Status = ProposalConfirmed
			}
			proposal = c.Proposals[i]
			return nil
		}
		return fmt.Errorf("proposta %s: %w", pid, ErrNotFound)
	})
	switch {
	case errors.Is(err, errDecided):
		svc.WriteError(w, http.StatusConflict, "essa proposta já foi decidida")
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}

	if decision == "confirm" {
		// Grava no perfil da conversa, e não no que o painel mostra agora.
		result, execErr := tools.Execute(r.Context(), s.Core.WithProfile(profileID), proposal.Tool, proposal.Input)
		_, err = s.Store.Update(id, func(c *Conversation, _ *string) error {
			for i := range c.Proposals {
				if c.Proposals[i].ID == pid {
					if execErr != nil {
						c.Proposals[i].Status = ProposalFailed
						c.Proposals[i].Error = execErr.Error()
					} else {
						c.Proposals[i].Result = result
					}
				}
			}
			return nil
		})
		if err != nil {
			svc.Fail(w, r, s.Log, err)
			return
		}
		s.Log.Info("chat: proposta confirmada", "correlationId", id, "proposalId", pid, "tool", proposal.Tool,
			"ok", execErr == nil)
	}
	c, _, err := s.Store.Get(id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, c)
}

var errDecided = errors.New("proposta já decidida")

// report descreve as propostas decididas que o Claude ainda não conhece, e as
// marca como contadas.
func report(c *Conversation) []string {
	var lines []string
	for i := range c.Proposals {
		p := &c.Proposals[i]
		if p.Status == ProposalPending || p.Reported {
			continue
		}
		p.Reported = true
		switch p.Status {
		case ProposalConfirmed:
			lines = append(lines, p.Title+": confirmada e gravada")
		case ProposalRejected:
			lines = append(lines, p.Title+": recusada pela pessoa, nada foi gravado")
		case ProposalFailed:
			lines = append(lines, p.Title+": confirmada, mas o Core recusou ("+p.Error+")")
		}
	}
	return lines
}
