package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/money"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/balance"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/profile"
)

const typeCreditCard = "credit_card"

// trackingByType diz como cada tipo de conta é acompanhado. Um tipo que não
// está aqui não pode ser criado pela API.
var trackingByType = map[string]string{
	"checking":     trackTransactions,
	"savings":      trackTransactions,
	"brokerage":    trackTransactions,
	typeCreditCard: trackTransactions,
	"fgts":         trackSnapshot,
	"pension":      trackSnapshot,
}

// CreateAccountRequest é o corpo de POST /api/accounts.
type CreateAccountRequest struct {
	// ID é opcional. Quem cria pode escolher o id: repetir o pedido com o
	// mesmo id não cria outra conta.
	ID          string `json:"accountId,omitempty"`
	Name        string `json:"name"`
	Institution string `json:"institution,omitempty"`
	Type        string `json:"type"`
	// OpeningBalance é o saldo com que a conta começa, em reais. Não é
	// receita: não entra no extrato nem nos gastos por categoria. Só nas
	// contas com extrato; nas outras, o saldo é informado em /snapshots.
	OpeningBalance string `json:"openingBalance,omitempty"`
	// CreditLimit é o limite do cartão, em reais. Só no cartão de crédito.
	CreditLimit string `json:"creditLimit,omitempty"`
}

// Account é a conta como a API a devolve, com o saldo. Valores são decimais
// em texto.
type Account struct {
	ID           uuid.UUID `json:"accountId"`
	Name         string    `json:"name"`
	Institution  string    `json:"institution"`
	Type         string    `json:"type"`
	Currency     string    `json:"currency"`
	TrackingMode string    `json:"trackingMode"`
	// ProfileID é o perfil (a pessoa) dono da conta (ADR-036).
	ProfileID uuid.UUID `json:"profileId"`
	// Available é o saldo disponível. Negativo é dívida (cartão de crédito).
	Available string `json:"available"`
	// Reserved é o que está reservado por ordens de compra em andamento.
	Reserved    string `json:"reserved"`
	CreditLimit string `json:"creditLimit"`
	// Version sobe a cada mudança de saldo. O modelo de leitura do Analytics
	// alcançou esta conta quando mostra a mesma versão.
	Version   int64     `json:"accountVersion"`
	CreatedAt time.Time `json:"createdAt"`
}

const selectAccount = `
	SELECT a.id, a.name, a.institution, a.type, a.currency, a.tracking_mode, a.profile_id,
	       b.available::text, b.reserved::text, b.credit_limit::text, b.version, a.created_at
	  FROM account a
	  JOIN cash_balance b ON b.account_id = a.id`

func scanAccount(row pgx.CollectableRow) (Account, error) {
	var a Account
	err := row.Scan(&a.ID, &a.Name, &a.Institution, &a.Type, &a.Currency, &a.TrackingMode, &a.ProfileID,
		&a.Available, &a.Reserved, &a.CreditLimit, &a.Version, &a.CreatedAt)
	return a, err
}

// CreateAccount cria a conta no perfil dado e publica o primeiro
// balance.updated dela.
// Devolve created = false, com a conta que já existia, se o id do pedido já
// estava em uso.
func (s *Service) CreateAccount(ctx context.Context, profileID uuid.UUID, req CreateAccountRequest) (account Account, created bool, err error) {
	id, err := uuid.NewV7()
	if err != nil {
		return Account{}, false, err
	}
	if req.ID != "" {
		if id, err = parseID("accountId", req.ID); err != nil {
			return Account{}, false, err
		}
	}
	name, err := parseText("name", req.Name, maxName, true)
	if err != nil {
		return Account{}, false, err
	}
	institution, err := parseText("institution", req.Institution, maxName, false)
	if err != nil {
		return Account{}, false, err
	}
	tracking, ok := trackingByType[req.Type]
	if !ok {
		return Account{}, false, fmt.Errorf(
			"%w: type deve ser checking, savings, brokerage, credit_card, fgts ou pension (financiamentos: /api/loans)",
			ErrInvalid)
	}
	opening, creditLimit := "0", "0"
	switch {
	case req.OpeningBalance == "":
	case tracking != trackTransactions:
		return Account{}, false, fmt.Errorf(
			"%w: esta conta só tem saldo informado; use /snapshots em vez de openingBalance", ErrInvalid)
	default:
		if _, err := money.Balance(req.OpeningBalance); err != nil {
			return Account{}, false, fmt.Errorf("%w: openingBalance: %w", ErrInvalid, err)
		}
		opening = req.OpeningBalance
	}
	switch {
	case req.Type == typeCreditCard:
		if _, err := parseAmount("creditLimit", req.CreditLimit); err != nil {
			return Account{}, false, err
		}
		creditLimit = req.CreditLimit
	case req.CreditLimit != "":
		return Account{}, false, fmt.Errorf("%w: só o cartão de crédito tem creditLimit", ErrInvalid)
	}

	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := profile.Check(ctx, tx, profileID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			INSERT INTO account (id, name, institution, type, tracking_mode, profile_id)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (id) DO NOTHING`, id, name, institution, req.Type, tracking, profileID)
		if err != nil {
			return err
		}
		if created = tag.RowsAffected() > 0; !created {
			return nil
		}
		return balance.Open(ctx, tx, s.reg, id, opening, creditLimit)
	})
	if err != nil {
		return Account{}, false, err
	}
	if created {
		s.log.Info("conta criada", "correlationId", id, "accountId", id, "type", req.Type, "openingBalance", opening)
	}
	account, err = s.GetAccount(ctx, id)
	return account, created, err
}

// GetAccount devolve a conta, com o saldo.
func (s *Service) GetAccount(ctx context.Context, id uuid.UUID) (Account, error) {
	rows, err := s.pool.Query(ctx, selectAccount+` WHERE a.id = $1`, id)
	if err != nil {
		return Account{}, err
	}
	account, err := pgx.CollectExactlyOneRow(rows, scanAccount)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, fmt.Errorf("%w: conta %s", ErrNotFound, id)
	}
	return account, err
}

// ListAccounts devolve as contas do perfil, da mais antiga para a mais nova.
func (s *Service) ListAccounts(ctx context.Context, profileID uuid.UUID) ([]Account, error) {
	rows, err := s.pool.Query(ctx, selectAccount+`
		 WHERE a.archived_at IS NULL AND a.profile_id = $1
		 ORDER BY a.created_at, a.id`, profileID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanAccount)
}

// lockAccount trava o saldo da conta para a transação e confere que ela é
// acompanhada do jeito que a operação exige: quem lança no extrato precisa de
// uma conta com extrato; quem informa o saldo, de uma conta sem.
func lockAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID, tracking string) error {
	var mode string
	err := tx.QueryRow(ctx, `
		SELECT a.tracking_mode
		  FROM account a
		  JOIN cash_balance b ON b.account_id = a.id
		 WHERE a.id = $1
		   FOR UPDATE OF b`, id).Scan(&mode)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("%w: conta %s", ErrNotFound, id)
	case err != nil:
		return err
	case mode == tracking:
		return nil
	case mode == trackLoan:
		return fmt.Errorf("%w: a conta %s é um financiamento; informe o saldo devedor em /api/loans/%s/statements",
			ErrInvalid, id, id)
	case tracking == trackTransactions:
		return fmt.Errorf("%w: a conta %s só tem saldo informado; use /snapshots", ErrInvalid, id)
	default:
		return fmt.Errorf("%w: a conta %s tem extrato; registre lançamentos em vez de informar o saldo", ErrInvalid, id)
	}
}
