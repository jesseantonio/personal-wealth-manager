package ledger

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/balance"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/profile"
)

// MoveRequest é o corpo de PUT /api/accounts/{id}/profile e de
// PUT /api/salaries/{id}/profile.
type MoveRequest struct {
	ProfileID string `json:"profileId"`
}

// profileOf lê o perfil da requisição; com o cabeçalho inválido, responde 422.
func (s *Service) profileOf(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := profile.From(r)
	if err != nil {
		s.fail(w, r, err)
		return uuid.Nil, false
	}
	return id, true
}

// MoveAccount passa a conta para outro perfil (ADR-036). Com ela vão o
// extrato, as ordens, as assinaturas e, se for um financiamento, o contrato:
// tudo isso é do perfil pela conta. O saldo não muda; o balance.updated de
// uma versão nova leva o perfil novo, e o Analytics fica com a maior versão.
func (s *Service) MoveAccount(ctx context.Context, id uuid.UUID, req MoveRequest) (Account, error) {
	to, err := parseID("profileId", req.ProfileID)
	if err != nil {
		return Account{}, err
	}
	moved := false
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := profile.Check(ctx, tx, to); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			UPDATE account SET profile_id = $2 WHERE id = $1 AND profile_id <> $2`, id, to)
		if err != nil {
			return err
		}
		if moved = tag.RowsAffected() > 0; !moved {
			return nil // já estava no perfil, ou não existe (GetAccount responde)
		}
		_, err = balance.Touch(ctx, tx, s.reg, id, messages.BalanceUpdatedV1ReasonProfileChanged, id.String())
		return err
	})
	if err != nil {
		return Account{}, err
	}
	if moved {
		s.log.Info("conta mudou de perfil", "correlationId", id, "accountId", id, "profileId", to)
	}
	return s.GetAccount(ctx, id)
}

// MoveSalary passa o salário para outro perfil, numa versão nova.
func (s *Service) MoveSalary(ctx context.Context, id uuid.UUID, req MoveRequest) (Salary, error) {
	to, err := parseID("profileId", req.ProfileID)
	if err != nil {
		return Salary{}, err
	}
	var salary Salary
	moved := false
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := profile.Check(ctx, tx, to); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			UPDATE salary
			   SET profile_id = $2, version = version + 1, updated_at = now()
			 WHERE id = $1 AND profile_id <> $2
			RETURNING `+salaryColumns, id, to)
		if err != nil {
			return err
		}
		salary, err = pgx.CollectExactlyOneRow(rows, scanSalary)
		if errors.Is(err, pgx.ErrNoRows) {
			// Já estava no perfil, ou não existe.
			salary, err = s.getSalary(ctx, tx, id)
			return err
		}
		if err != nil {
			return err
		}
		moved = true
		return s.publishSalary(ctx, tx, salary)
	})
	if err == nil && moved {
		s.log.Info("salário mudou de perfil", "correlationId", id, "salaryId", id, "profileId", to)
	}
	return salary, err
}

func (s *Service) handleMoveAccount(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	var req MoveRequest
	if !svc.Decode(w, r, &req) {
		return
	}
	account, err := s.MoveAccount(r.Context(), id, req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, account)
}

func (s *Service) handleMoveSalary(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	var req MoveRequest
	if !svc.Decode(w, r, &req) {
		return
	}
	salary, err := s.MoveSalary(r.Context(), id, req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, salary)
}
