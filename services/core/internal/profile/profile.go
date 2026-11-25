// Package profile é o perfil (a pessoa) de uma requisição (ADR-036).
//
// O painel diz o perfil escolhido no cabeçalho X-Profile-Id. Sem o
// cabeçalho, vale o perfil Principal: é o de quem não diz nada (os scripts,
// o seed, os cenários de falha), e o de tudo o que existia antes dos perfis.
package profile

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
)

// Header é o cabeçalho com o perfil escolhido.
const Header = "X-Profile-Id"

// Default é o perfil Principal, criado pela migração 00004.
var Default = uuid.MustParse("0193a1c4-0000-7000-8000-000000000001")

// From devolve o perfil da requisição: o do cabeçalho, ou o Principal.
func From(r *http.Request) (uuid.UUID, error) {
	raw := strings.TrimSpace(r.Header.Get(Header))
	if raw == "" {
		return Default, nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: %s deve ser um UUID", svc.ErrInvalid, Header)
	}
	return id, nil
}

// Querier é o que Check precisa: o pool ou uma transação.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Check confere que o perfil existe: gravar num perfil que não existe é um
// pedido inválido, e não um erro do banco.
func Check(ctx context.Context, q Querier, id uuid.UUID) error {
	var exists bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM profile WHERE id = $1)`, id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w: o perfil %s não existe", svc.ErrInvalid, id)
	}
	return nil
}

// Profile é um perfil.
type Profile struct {
	ID        uuid.UUID `json:"profileId"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
}

// Service é a API dos perfis.
type Service struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

// New cria o serviço.
func New(pool *pgxpool.Pool, log *slog.Logger) *Service { return &Service{pool: pool, log: log} }

func (s *Service) fail(w http.ResponseWriter, r *http.Request, err error) {
	svc.Fail(w, r, s.log, err)
}

// Routes registra GET e POST /api/profiles.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/profiles", func(w http.ResponseWriter, r *http.Request) {
		profiles, err := s.List(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		svc.WriteJSON(w, http.StatusOK, map[string]any{"profiles": profiles, "default": Default})
	})
	mux.HandleFunc("POST /api/profiles", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID   string `json:"profileId,omitempty"`
			Name string `json:"name"`
		}
		if !svc.Decode(w, r, &req) {
			return
		}
		p, created, err := s.Create(r.Context(), req.ID, req.Name)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		status := http.StatusCreated
		if !created {
			status = http.StatusOK
		}
		svc.WriteJSON(w, status, p)
	})
}

// List devolve os perfis, do mais antigo para o mais novo.
func (s *Service) List(ctx context.Context) ([]Profile, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, created_at FROM profile ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Profile])
}

// Create cria um perfil. Com um id que já existe, devolve o que estava lá
// (created = false): repetir o pedido não cria outro.
func (s *Service) Create(ctx context.Context, rawID, name string) (Profile, bool, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 60 {
		return Profile{}, false, fmt.Errorf("%w: name é obrigatório, com até 60 caracteres", svc.ErrInvalid)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Profile{}, false, err
	}
	if rawID != "" {
		if id, err = uuid.Parse(rawID); err != nil {
			return Profile{}, false, fmt.Errorf("%w: profileId deve ser um UUID", svc.ErrInvalid)
		}
	}
	var p Profile
	err = s.pool.QueryRow(ctx, `
		INSERT INTO profile (id, name) VALUES ($1, $2)
		ON CONFLICT (id) DO NOTHING
		RETURNING id, name, created_at`, id, name).Scan(&p.ID, &p.Name, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		err = s.pool.QueryRow(ctx, `SELECT id, name, created_at FROM profile WHERE id = $1`, id).
			Scan(&p.ID, &p.Name, &p.CreatedAt)
		return p, false, err
	}
	return p, err == nil, err
}
