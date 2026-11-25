package strategy

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/outbox"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/orders"
)

// A compra de um plano no modo order espera a aprovação da pessoa (ADR-037):
// o sinal nasce pendente, e só Decide cria a ordem.

// ErrDecided é um sinal que não está mais pendente: já foi decidido, ou é só
// um alerta. Nada muda.
var ErrDecided = fmt.Errorf("%w: este sinal não está esperando aprovação", svc.ErrConflict)

const selectSignal = `
	SELECT s.id, s.plan_id, s.due_on, s.status, s.order_id, p.account_id, a.symbol, p.amount::text, s.created_at
	  FROM dca_signal s
	  JOIN dca_plan p ON p.id = s.plan_id
	  JOIN asset a ON a.id = p.asset_id`

func scanSignal(row pgx.CollectableRow) (Signal, error) {
	var (
		s   Signal
		due time.Time
	)
	err := row.Scan(&s.ID, &s.PlanID, &due, &s.Status, &s.OrderID, &s.AccountID, &s.Symbol, &s.Amount, &s.CreatedAt)
	s.DueOn = due.Format(time.DateOnly)
	return s, err
}

// Signals devolve os sinais dos planos do perfil, do mais novo para o mais
// velho; com pending, só os que esperam aprovação.
func (s *Service) Signals(ctx context.Context, profileID uuid.UUID, pending bool, limit int) ([]Signal, error) {
	rows, err := s.pool.Query(ctx, selectSignal+`
		 WHERE p.account_id IN (SELECT id FROM account WHERE profile_id = $1)
		   AND (NOT $2 OR s.status = 'pending')
		 ORDER BY s.created_at DESC, s.id DESC
		 LIMIT $3`, profileID, pending, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanSignal)
}

// Decide aprova ou dispensa um sinal pendente. Aprovado, cria a ordem de
// compra pela saga, na mesma transação da decisão: a reserva do saldo, a
// ordem e o pedido ao Trading Engine, ou a ordem recusada, sem saldo.
// Dispensado, nada é comprado. Um sinal é decidido uma vez só: decidir de
// novo é ErrDecided (409), e nada muda.
func (s *Service) Decide(ctx context.Context, id uuid.UUID, approve bool) (Signal, error) {
	var signal Signal
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, selectSignal+` WHERE s.id = $1 FOR UPDATE OF s`, id)
		if err != nil {
			return err
		}
		signal, err = pgx.CollectExactlyOneRow(rows, scanSignal)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("%w: sinal %s", svc.ErrNotFound, id)
		case err != nil:
			return err
		case signal.Status != statusPending:
			return ErrDecided
		}

		signal.Status = statusDismissed
		if approve {
			orderID, err := uuid.NewV7()
			if err != nil {
				return err
			}
			status, err := s.orders.CreateTx(ctx, tx, orderID, orders.CreateRequest{
				AccountID: signal.AccountID.String(), Symbol: signal.Symbol, Side: "buy", Amount: signal.Amount,
			}, orders.OriginAlert)
			if err != nil {
				return err
			}
			signal.OrderID, signal.Status = &orderID, statusOrdered
			if status == orders.StatusRejected {
				signal.Status = statusRefused
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE dca_signal SET status = $2, order_id = $3, decided_at = now() WHERE id = $1`,
			id, signal.Status, signal.OrderID); err != nil {
			return err
		}

		var profile uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT profile_id FROM account WHERE id = $1`, signal.AccountID).Scan(&profile); err != nil {
			return err
		}
		event := messages.StrategySignalDecidedV1{
			SignalID: id.String(), PlanID: signal.PlanID.String(), ProfileID: profile.String(),
			AccountID: signal.AccountID.String(), Symbol: signal.Symbol, Amount: signal.Amount,
			Status:    messages.StrategySignalDecidedV1Status(signal.Status),
			DecidedAt: s.now().UTC().Truncate(time.Millisecond),
		}
		if signal.OrderID != nil {
			orderID := signal.OrderID.String()
			event.OrderID = &orderID
		}
		env, err := s.reg.New("strategy.signal.decided", 1, id.String(), event)
		if err != nil {
			return err
		}
		return outbox.Write(ctx, tx, env)
	})
	if err != nil {
		return Signal{}, err
	}
	attrs := []any{"correlationId", id, "signalId", id, "planId", signal.PlanID, "status", signal.Status}
	if signal.OrderID != nil {
		attrs = append(attrs, "orderId", *signal.OrderID)
	}
	s.log.Info("plano DCA: sinal decidido", attrs...)
	return signal, nil
}
