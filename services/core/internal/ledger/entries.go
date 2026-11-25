package ledger

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/outbox"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/balance"
)

// Tipos de lançamento. Os dois primeiros entram pela API; os outros dois são
// as pontas de uma transferência.
const (
	kindIncome      = "income"
	kindExpense     = "expense"
	kindTransferIn  = "transfer_in"
	kindTransferOut = "transfer_out"
)

const (
	defaultPage = 50
	maxPage     = 200
)

// CreateTransactionRequest é o corpo de POST /api/accounts/{id}/transactions.
type CreateTransactionRequest struct {
	// Kind é "income" (receita) ou "expense" (gasto).
	Kind string `json:"kind"`
	// Amount é o valor em reais, sempre positivo, como texto ("59.90").
	Amount      string `json:"amount"`
	Category    string `json:"category"`
	Description string `json:"description,omitempty"`
	// OccurredOn é a data do lançamento ("2026-11-16").
	OccurredOn string `json:"occurredOn"`
}

// Transaction é uma linha do extrato.
type Transaction struct {
	ID          uuid.UUID  `json:"transactionId"`
	AccountID   uuid.UUID  `json:"accountId"`
	Kind        string     `json:"kind"`
	Amount      string     `json:"amount"`
	Category    *string    `json:"category,omitempty"`
	Description string     `json:"description"`
	TransferID  *uuid.UUID `json:"transferId,omitempty"`
	OccurredOn  string     `json:"occurredOn"`
	// ExternalID é o id da transação no banco, nos lançamentos importados de
	// um extrato (o FITID do OFX).
	ExternalID *string `json:"externalId,omitempty"`
	// AccountVersion é a versão da conta depois deste lançamento.
	AccountVersion int64     `json:"accountVersion"`
	CreatedAt      time.Time `json:"createdAt"`
}

// CreateTransferRequest é o corpo de POST /api/transfers.
type CreateTransferRequest struct {
	FromAccountID string `json:"fromAccountId"`
	ToAccountID   string `json:"toAccountId"`
	Amount        string `json:"amount"`
	Description   string `json:"description,omitempty"`
	OccurredOn    string `json:"occurredOn"`
}

// Transfer é uma transferência entre duas contas: um lançamento de saída
// numa e um de entrada na outra, com o mesmo transferId.
type Transfer struct {
	ID          uuid.UUID `json:"transferId"`
	FromAccount uuid.UUID `json:"fromAccountId"`
	ToAccount   uuid.UUID `json:"toAccountId"`
	Amount      string    `json:"amount"`
	Description string    `json:"description"`
	OccurredOn  string    `json:"occurredOn"`
	// As versões em que as duas contas ficaram.
	FromAccountVersion int64     `json:"fromAccountVersion"`
	ToAccountVersion   int64     `json:"toAccountVersion"`
	CreatedAt          time.Time `json:"createdAt"`
}

// RecordTransaction lança uma receita ou um gasto na conta.
func (s *Service) RecordTransaction(ctx context.Context, accountID uuid.UUID, req CreateTransactionRequest) (Transaction, error) {
	if req.Kind != kindIncome && req.Kind != kindExpense {
		return Transaction{}, fmt.Errorf(`%w: kind deve ser "income" ou "expense"`, ErrInvalid)
	}
	if _, err := parseAmount("amount", req.Amount); err != nil {
		return Transaction{}, err
	}
	category, err := parseText("category", req.Category, maxCategory, true)
	if err != nil {
		return Transaction{}, err
	}
	description, err := parseText("description", req.Description, maxDescription, false)
	if err != nil {
		return Transaction{}, err
	}
	if err := checkDate("occurredOn", req.OccurredOn, true); err != nil {
		return Transaction{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Transaction{}, err
	}

	t := Transaction{
		ID: id, AccountID: accountID, Kind: req.Kind, Amount: req.Amount,
		Category: &category, Description: description, OccurredOn: req.OccurredOn,
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockAccount(ctx, tx, accountID, trackTransactions); err != nil {
			return err
		}
		return s.post(ctx, tx, &t, messages.BalanceUpdatedV1ReasonTransaction, id.String())
	})
	if err != nil {
		return Transaction{}, err
	}
	s.log.Info("lançamento registrado",
		"correlationId", id, "accountId", accountID, "kind", t.Kind, "amount", t.Amount, "category", category)
	return t, nil
}

// Transfer move dinheiro entre duas contas. As duas pontas são gravadas na
// mesma transação: ou o dinheiro sai de uma e entra na outra, ou nada muda.
func (s *Service) Transfer(ctx context.Context, req CreateTransferRequest) (Transfer, error) {
	from, err := parseID("fromAccountId", req.FromAccountID)
	if err != nil {
		return Transfer{}, err
	}
	to, err := parseID("toAccountId", req.ToAccountID)
	if err != nil {
		return Transfer{}, err
	}
	if from == to {
		return Transfer{}, fmt.Errorf("%w: a transferência precisa de duas contas diferentes", ErrInvalid)
	}
	if _, err := parseAmount("amount", req.Amount); err != nil {
		return Transfer{}, err
	}
	description, err := parseText("description", req.Description, maxDescription, false)
	if err != nil {
		return Transfer{}, err
	}
	if err := checkDate("occurredOn", req.OccurredOn, true); err != nil {
		return Transfer{}, err
	}
	ids := make([]uuid.UUID, 3)
	for i := range ids {
		if ids[i], err = uuid.NewV7(); err != nil {
			return Transfer{}, err
		}
	}
	transferID := ids[0]

	out := Transaction{
		ID: ids[1], AccountID: from, Kind: kindTransferOut, Amount: req.Amount,
		Description: description, TransferID: &transferID, OccurredOn: req.OccurredOn,
	}
	in := out
	in.ID, in.AccountID, in.Kind = ids[2], to, kindTransferIn

	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockPair(ctx, tx, from, to); err != nil {
			return err
		}
		// Uma transferência é entre contas da mesma pessoa (ADR-036): entre
		// perfis, são um gasto num e uma receita no outro.
		var profiles int
		if err := tx.QueryRow(ctx, `SELECT count(DISTINCT profile_id) FROM account WHERE id IN ($1, $2)`,
			from, to).Scan(&profiles); err != nil {
			return err
		}
		if profiles > 1 {
			return fmt.Errorf("%w: as duas contas da transferência devem ser do mesmo perfil", ErrInvalid)
		}
		// A saída primeiro: sem saldo, nada mais acontece.
		for _, leg := range []*Transaction{&out, &in} {
			if err := s.post(ctx, tx, leg, messages.BalanceUpdatedV1ReasonTransfer, transferID.String()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Transfer{}, err
	}
	s.log.Info("transferência registrada",
		"correlationId", transferID, "fromAccountId", from, "toAccountId", to, "amount", req.Amount)
	return Transfer{
		ID: transferID, FromAccount: from, ToAccount: to, Amount: req.Amount,
		Description: description, OccurredOn: req.OccurredOn,
		FromAccountVersion: out.AccountVersion, ToAccountVersion: in.AccountVersion,
		CreatedAt: out.CreatedAt,
	}, nil
}

// lockPair trava o saldo das duas contas de uma transferência, sempre na
// ordem dos ids: duas transferências cruzadas (A para B e B para A) nunca
// esperam uma pela outra para sempre.
func lockPair(ctx context.Context, tx pgx.Tx, from, to uuid.UUID) error {
	ids := []uuid.UUID{from, to}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	for _, id := range ids {
		err := lockAccount(ctx, tx, id, trackTransactions)
		if errors.Is(err, ErrNotFound) {
			// A conta veio no corpo do pedido, e não no caminho: é um pedido
			// inválido, e não um recurso que não existe.
			return fmt.Errorf("%w: a conta %s não existe", ErrInvalid, id)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// post aplica um lançamento na transação tx: muda o saldo, grava a linha do
// extrato e escreve na outbox as duas mensagens que contam o que aconteceu
// (balance.updated e transaction.recorded). Preenche em t a versão em que a
// conta ficou e a hora da gravação.
//
// A saída de dinheiro só acontece se couber no saldo (requisito R2): a
// conferência e a baixa são uma instrução só, em balance.Apply.
func (s *Service) post(
	ctx context.Context, tx pgx.Tx, t *Transaction, reason balance.Reason, correlationID string,
) error {
	amount, err := decimal.NewFromString(t.Amount)
	if err != nil {
		return err
	}
	if t.Kind == kindExpense || t.Kind == kindTransferOut {
		amount = amount.Neg()
	}
	version, ok, err := balance.Apply(ctx, tx, s.reg, t.AccountID, amount, decimal.Zero, reason, correlationID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w na conta %s", ErrInsufficient, t.AccountID)
	}
	t.AccountVersion = version

	if err := tx.QueryRow(ctx, `
		INSERT INTO cash_transaction
		       (id, account_id, kind, amount, category, description, transfer_id, occurred_on, account_version,
		        external_id)
		VALUES ($1, $2, $3, $4::numeric, $5, $6, $7, $8::date, $9, $10)
		RETURNING created_at`,
		t.ID, t.AccountID, t.Kind, t.Amount, t.Category, t.Description, t.TransferID, t.OccurredOn, t.AccountVersion,
		t.ExternalID).
		Scan(&t.CreatedAt); err != nil {
		return err
	}

	payload := messages.TransactionRecordedV1{
		TransactionID:  t.ID.String(),
		AccountID:      t.AccountID.String(),
		Kind:           messages.TransactionRecordedV1Kind(t.Kind),
		Amount:         t.Amount,
		Category:       t.Category,
		OccurredOn:     t.OccurredOn,
		AccountVersion: int(t.AccountVersion),
		RecordedAt:     t.CreatedAt.UTC().Truncate(time.Millisecond),
	}
	if t.Description != "" {
		payload.Description = &t.Description
	}
	if t.TransferID != nil {
		transferID := t.TransferID.String()
		payload.TransferID = &transferID
	}
	env, err := s.reg.New("transaction.recorded", 1, correlationID, payload)
	if err != nil {
		return err
	}
	return outbox.Write(ctx, tx, env)
}

// ListTransactions devolve os limit lançamentos mais recentes da conta.
func (s *Service) ListTransactions(ctx context.Context, accountID uuid.UUID, limit int) ([]Transaction, error) {
	if _, err := s.GetAccount(ctx, accountID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, account_id, kind, amount::text, category, description, transfer_id,
		       occurred_on::text, external_id, account_version, created_at
		  FROM cash_transaction
		 WHERE account_id = $1
		 ORDER BY occurred_on DESC, id DESC
		 LIMIT $2`, accountID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Transaction, error) {
		var t Transaction
		err := row.Scan(&t.ID, &t.AccountID, &t.Kind, &t.Amount, &t.Category, &t.Description, &t.TransferID,
			&t.OccurredOn, &t.ExternalID, &t.AccountVersion, &t.CreatedAt)
		return t, err
	})
}
