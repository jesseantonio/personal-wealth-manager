package ledger

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/money"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/balance"
)

// CreateSnapshotRequest é o corpo de POST /api/accounts/{id}/snapshots.
type CreateSnapshotRequest struct {
	// Balance é o saldo da conta na data, em reais, como texto ("18450.32").
	Balance string `json:"balance"`
	// AsOf é a data a que o saldo se refere ("2026-11-10").
	AsOf string `json:"asOf"`
}

// Snapshot é um saldo informado pelo usuário, numa data.
type Snapshot struct {
	AccountID uuid.UUID `json:"accountId"`
	AsOf      string    `json:"asOf"`
	Balance   string    `json:"balance"`
}

// RecordedSnapshot é a resposta de um saldo informado: o registro e a versão
// em que a conta ficou.
type RecordedSnapshot struct {
	Snapshot
	AccountVersion int64 `json:"accountVersion"`
}

// RecordSnapshot guarda o saldo informado de uma conta sem extrato (FGTS,
// previdência). O saldo da conta passa a ser o da data mais recente informada:
// lançar depois um saldo de uma data antiga não o muda. Informar de novo a
// mesma data corrige o valor.
func (s *Service) RecordSnapshot(ctx context.Context, accountID uuid.UUID, req CreateSnapshotRequest) (RecordedSnapshot, error) {
	if _, err := money.Balance(req.Balance); err != nil {
		return RecordedSnapshot{}, fmt.Errorf("%w: balance: %w", ErrInvalid, err)
	}
	// O saldo da conta é o da data mais recente: uma data futura, digitada por
	// engano, prenderia o saldo nela até aquele dia chegar.
	if err := checkDate("asOf", req.AsOf, false); err != nil {
		return RecordedSnapshot{}, err
	}
	asOf := req.AsOf

	recorded := RecordedSnapshot{Snapshot: Snapshot{AccountID: accountID, AsOf: asOf, Balance: req.Balance}}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// A trava vem antes: dois saldos informados ao mesmo tempo são
		// aplicados um depois do outro, e o segundo já enxerga o primeiro.
		if err := lockAccount(ctx, tx, accountID, trackSnapshot); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO balance_snapshot (account_id, as_of, balance)
			VALUES ($1, $2::date, $3::numeric)
			ON CONFLICT (account_id, as_of) DO UPDATE
			   SET balance = EXCLUDED.balance, updated_at = now()`,
			accountID, asOf, req.Balance); err != nil {
			return err
		}
		// O saldo da conta é o da data mais recente, que pode não ser a deste pedido.
		var latest string
		if err := tx.QueryRow(ctx, `
			SELECT balance::text FROM balance_snapshot
			 WHERE account_id = $1 ORDER BY as_of DESC LIMIT 1`, accountID).Scan(&latest); err != nil {
			return err
		}
		var err error
		recorded.AccountVersion, err = balance.Set(ctx, tx, s.reg, accountID, latest,
			messages.BalanceUpdatedV1ReasonSnapshot, accountID.String())
		return err
	})
	if err != nil {
		return RecordedSnapshot{}, err
	}
	s.log.Info("saldo informado", "correlationId", accountID, "accountId", accountID, "asOf", asOf, "balance", req.Balance)
	return recorded, nil
}

// ListSnapshots devolve os saldos informados da conta, do mais recente para o
// mais antigo.
func (s *Service) ListSnapshots(ctx context.Context, accountID uuid.UUID) ([]Snapshot, error) {
	if _, err := s.GetAccount(ctx, accountID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT account_id, as_of::text, balance::text
		  FROM balance_snapshot
		 WHERE account_id = $1
		 ORDER BY as_of DESC
		 LIMIT $2`, accountID, maxPage)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Snapshot, error) {
		var snap Snapshot
		err := row.Scan(&snap.AccountID, &snap.AsOf, &snap.Balance)
		return snap, err
	})
}
