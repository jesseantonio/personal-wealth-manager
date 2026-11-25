// Package chat é o chat do painel com o Claude (ADR-032): cada mensagem roda
// o Claude Code neste computador, com a assinatura da pessoa, e as
// ferramentas da carteira (o mesmo servidor MCP do Claude Desktop).
//
// As ferramentas que gravam viram propostas: nada muda na carteira até a
// pessoa confirmar no painel. Quem grava, então, é este serviço, pela API do
// Core, como o navegador.
package chat

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Os estados de uma proposta.
const (
	ProposalPending   = "pending"
	ProposalConfirmed = "confirmed"
	ProposalRejected  = "rejected"
	ProposalFailed    = "failed"
)

// Attachment é um arquivo mandado numa mensagem. O conteúdo fica na pasta da
// conversa, de onde o Claude Code o lê.
type Attachment struct {
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	Size      int    `json:"size"`
}

// ToolUse é uma ferramenta que o Claude usou num turno, para a tela mostrar o
// que ele consultou.
type ToolUse struct {
	Name  string `json:"name"`
	Title string `json:"title"`
}

// Message é uma mensagem da conversa, como a tela mostra.
type Message struct {
	ID          string       `json:"id"`
	Role        string       `json:"role"` // user, assistant ou error
	Text        string       `json:"text"`
	Attachments []Attachment `json:"attachments,omitempty"`
	Tools       []ToolUse    `json:"tools,omitempty"`
	Model       string       `json:"model,omitempty"`
	At          time.Time    `json:"at"`
}

// Proposal é uma gravação que o Claude propôs e que espera a pessoa.
type Proposal struct {
	ID        string          `json:"id"`
	Tool      string          `json:"tool"`
	Title     string          `json:"title"`
	Input     json.RawMessage `json:"input"`
	Status    string          `json:"status"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     string          `json:"error,omitempty"`
	CreatedAt time.Time       `json:"createdAt"`
	DecidedAt *time.Time      `json:"decidedAt,omitempty"`
	// Reported diz se o Claude já soube da decisão (vai na mensagem seguinte).
	Reported bool `json:"reported,omitempty"`
}

// Conversation é uma conversa com o Claude.
type Conversation struct {
	ID string `json:"conversationId"`
	// SessionID é a sessão do Claude Code: a mensagem seguinte a retoma, com o
	// que já foi dito e lido.
	SessionID string     `json:"-"`
	Messages  []Message  `json:"messages"`
	Proposals []Proposal `json:"proposals"`
	// ProfileID é o perfil (a pessoa) da conversa (ADR-036): o Claude lê e
	// propõe nesse perfil. Vazio é o Principal.
	ProfileID string    `json:"profileId,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	// Busy diz se o Claude está trabalhando numa mensagem desta conversa.
	Busy bool `json:"busy"`
}

// stored é a conversa como fica no disco (com a sessão do Claude Code).
type stored struct {
	Conversation
	SessionID string `json:"sessionId"`
}

// maxConversations limita quantas conversas ficam guardadas: as mais antigas
// saem, com os anexos.
const maxConversations = 30

// ErrNotFound é uma conversa ou proposta que não existe.
var ErrNotFound = errors.New("não encontrado")

// Store guarda as conversas em disco, uma pasta por conversa, no volume do
// serviço: elas continuam depois de um reinício.
type Store struct {
	dir string

	mu   sync.Mutex
	busy map[string]bool
}

// NewStore abre o armazenamento em dir.
func NewStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{dir: dir, busy: map[string]bool{}}, nil
}

func (s *Store) path(id string) string { return filepath.Join(s.dir, id) }

// Files é a pasta dos anexos da conversa: é a pasta de trabalho do Claude
// Code, que só lê dela.
func (s *Store) Files(id string) string { return filepath.Join(s.path(id), "files") }

// Create começa uma conversa nova, e apaga as mais antigas além do limite.
func (s *Store) Create(profileID string) (Conversation, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return Conversation{}, err
	}
	now := time.Now().UTC()
	c := Conversation{
		ID: id.String(), Messages: []Message{}, Proposals: []Proposal{}, ProfileID: profileID,
		CreatedAt: now, UpdatedAt: now,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.Files(c.ID), 0o700); err != nil {
		return Conversation{}, err
	}
	if err := s.save(c, ""); err != nil {
		return Conversation{}, err
	}
	s.prune()
	return c, nil
}

// prune apaga as conversas mais antigas além de maxConversations. Os ids são
// UUID v7: a ordem do nome é a ordem de criação.
func (s *Store) prune() {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	var ids []string
	for _, e := range entries {
		if _, err := uuid.Parse(e.Name()); e.IsDir() && err == nil {
			ids = append(ids, e.Name())
		}
	}
	slices.Sort(ids)
	for len(ids) > maxConversations {
		if !s.busy[ids[0]] {
			_ = os.RemoveAll(s.path(ids[0]))
		}
		ids = ids[1:]
	}
}

// Get devolve a conversa.
func (s *Store) Get(id string) (Conversation, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load(id)
}

func (s *Store) load(id string) (Conversation, string, error) {
	if _, err := uuid.Parse(id); err != nil {
		return Conversation{}, "", fmt.Errorf("conversa %s: %w", id, ErrNotFound)
	}
	raw, err := os.ReadFile(filepath.Join(s.path(id), "conversation.json"))
	if errors.Is(err, os.ErrNotExist) {
		return Conversation{}, "", fmt.Errorf("conversa %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return Conversation{}, "", err
	}
	var st stored
	if err := json.Unmarshal(raw, &st); err != nil {
		return Conversation{}, "", err
	}
	st.Busy = s.busy[id]
	return st.Conversation, st.SessionID, nil
}

// save grava a conversa: num arquivo novo e depois troca, para uma queda no
// meio nunca deixar o arquivo pela metade. Quem chama tem a trava.
func (s *Store) save(c Conversation, sessionID string) error {
	c.Busy = false
	raw, err := json.Marshal(stored{Conversation: c, SessionID: sessionID})
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.path(c.ID), "conversation.json.tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(s.path(c.ID), "conversation.json"))
}

// Update muda a conversa com change e grava, com a trava: duas mudanças ao
// mesmo tempo (uma proposta chegando enquanto a resposta é gravada) não se
// perdem.
func (s *Store) Update(id string, change func(c *Conversation, sessionID *string) error) (Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, sessionID, err := s.load(id)
	if err != nil {
		return Conversation{}, err
	}
	if err := change(&c, &sessionID); err != nil {
		return Conversation{}, err
	}
	c.UpdatedAt = time.Now().UTC()
	if err := s.save(c, sessionID); err != nil {
		return Conversation{}, err
	}
	c.Busy = s.busy[id]
	return c, nil
}

// Begin marca a conversa como ocupada. Devolve false se o Claude já está
// trabalhando nela: uma mensagem por vez em cada conversa.
func (s *Store) Begin(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy[id] {
		return false
	}
	s.busy[id] = true
	return true
}

// End desmarca a conversa.
func (s *Store) End(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.busy, id)
}

// newID é o id de uma mensagem ou proposta.
func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Sprint(time.Now().UnixNano())
	}
	return id.String()
}
