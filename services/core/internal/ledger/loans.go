package ledger

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/money"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/outbox"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/balance"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/profile"
)

// LoanTerms são as condições do contrato de um financiamento: o corpo de
// PUT /api/loans/{id}, e parte do corpo de POST /api/loans.
type LoanTerms struct {
	Name string `json:"name"`
	// Lender é quem emprestou ("Caixa"). Opcional.
	Lender string `json:"lender,omitempty"`
	// System é "sac" ou "price".
	System string `json:"system"`
	// AnnualRate é a taxa efetiva ao ano, em porcento, como texto ("8.47").
	AnnualRate string `json:"annualRate"`
	// MonthlyFees são seguros e taxa de administração por mês, em reais. Opcional.
	MonthlyFees string `json:"monthlyFees,omitempty"`
	// OriginalAmount é o valor financiado no contrato, em reais. Opcional.
	OriginalAmount string `json:"originalAmount,omitempty"`
}

// LoanStatementRequest é um saldo devedor informado, como no demonstrativo
// do banco: o corpo de POST /api/loans/{id}/statements, e parte do corpo de
// POST /api/loans.
type LoanStatementRequest struct {
	// Outstanding é o saldo devedor em reais, como texto. Zero é quitado.
	Outstanding string `json:"outstanding"`
	// RemainingMonths é quantas parcelas faltam, a partir de NextDueDate.
	RemainingMonths int `json:"remainingMonths"`
	// NextDueDate é o vencimento da próxima parcela ("2026-12-10").
	NextDueDate string `json:"nextDueDate"`
	// AsOf é a data do saldo devedor ("2026-11-16").
	AsOf string `json:"asOf"`
}

// CreateLoanRequest é o corpo de POST /api/loans.
type CreateLoanRequest struct {
	// ID é opcional: repetir o pedido com o mesmo id não cadastra outro.
	ID string `json:"loanId,omitempty"`
	LoanTerms
	LoanStatementRequest
}

// Loan é um financiamento, com o último saldo devedor informado.
type Loan struct {
	// ID é também o id da conta do financiamento.
	ID              uuid.UUID `json:"loanId"`
	Name            string    `json:"name"`
	Lender          string    `json:"lender"`
	System          string    `json:"system"`
	AnnualRate      string    `json:"annualRate"`
	MonthlyFees     string    `json:"monthlyFees"`
	OriginalAmount  *string   `json:"originalAmount,omitempty"`
	Outstanding     string    `json:"outstanding"`
	RemainingMonths int       `json:"remainingMonths"`
	NextDueDate     string    `json:"nextDueDate"`
	AsOf            string    `json:"asOf"`
	// Version sobe a cada mudança do financiamento; AccountVersion, a cada
	// mudança do saldo devedor na conta.
	Version        int64     `json:"version"`
	AccountVersion int64     `json:"accountVersion"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// rateRe é a taxa ao ano em porcento: até 99.9999.
var rateRe = regexp.MustCompile(`^[0-9]{1,2}(\.[0-9]{1,4})?$`)

const selectLoan = `
	SELECT l.account_id, a.name, a.institution, l.system, trim_scale(l.annual_rate)::text,
	       l.monthly_fees::text, l.original_amount::text, l.outstanding::text, l.remaining_months,
	       l.next_due_date::text, l.as_of::text, l.version, b.version, l.updated_at
	  FROM loan l
	  JOIN account a ON a.id = l.account_id
	  JOIN cash_balance b ON b.account_id = l.account_id`

func scanLoan(row pgx.CollectableRow) (Loan, error) {
	var l Loan
	err := row.Scan(&l.ID, &l.Name, &l.Lender, &l.System, &l.AnnualRate, &l.MonthlyFees, &l.OriginalAmount,
		&l.Outstanding, &l.RemainingMonths, &l.NextDueDate, &l.AsOf, &l.Version, &l.AccountVersion, &l.UpdatedAt)
	return l, err
}

// parseTerms confere as condições do contrato e preenche os padrões.
func parseTerms(t LoanTerms) (LoanTerms, error) {
	var err error
	if t.Name, err = parseText("name", t.Name, maxName, true); err != nil {
		return t, err
	}
	if t.Lender, err = parseText("lender", t.Lender, maxName, false); err != nil {
		return t, err
	}
	if t.System != "sac" && t.System != "price" {
		return t, fmt.Errorf(`%w: system deve ser "sac" ou "price"`, ErrInvalid)
	}
	if !rateRe.MatchString(t.AnnualRate) {
		return t, fmt.Errorf(`%w: annualRate é a taxa efetiva ao ano em porcento, como "8.47" (até 4 casas)`, ErrInvalid)
	}
	if t.MonthlyFees == "" {
		t.MonthlyFees = "0"
	}
	if _, err := money.Balance(t.MonthlyFees); err != nil {
		return t, fmt.Errorf("%w: monthlyFees: %w", ErrInvalid, err)
	}
	if t.OriginalAmount != "" {
		if _, err := parseAmount("originalAmount", t.OriginalAmount); err != nil {
			return t, err
		}
	}
	return t, nil
}

// parseStatement confere um saldo devedor informado.
func parseStatement(r LoanStatementRequest) error {
	outstanding, err := money.Balance(r.Outstanding)
	if err != nil {
		return fmt.Errorf("%w: outstanding: %w", ErrInvalid, err)
	}
	if r.RemainingMonths < 0 || r.RemainingMonths > 600 {
		return fmt.Errorf("%w: remainingMonths deve ser de 0 a 600", ErrInvalid)
	}
	if outstanding.IsZero() != (r.RemainingMonths == 0) {
		return fmt.Errorf("%w: saldo devedor zero (quitado) e nenhuma parcela restante andam juntos", ErrInvalid)
	}
	if err := checkDate("nextDueDate", r.NextDueDate, true); err != nil {
		return err
	}
	// O saldo do financiamento é o da data mais recente, como no FGTS.
	return checkDate("asOf", r.AsOf, false)
}

// CreateLoan cadastra um financiamento: a conta de dívida (tipo loan), as
// condições e o primeiro saldo devedor. Publica o balance.updated da conta e o
// loan.updated. Devolve created = false, com o que já existia, se o id do
// pedido já estava em uso.
func (s *Service) CreateLoan(ctx context.Context, profileID uuid.UUID, req CreateLoanRequest) (loan Loan, created bool, err error) {
	id, err := uuid.NewV7()
	if err != nil {
		return Loan{}, false, err
	}
	if req.ID != "" {
		if id, err = parseID("loanId", req.ID); err != nil {
			return Loan{}, false, err
		}
	}
	terms, err := parseTerms(req.LoanTerms)
	if err != nil {
		return Loan{}, false, err
	}
	if err := parseStatement(req.LoanStatementRequest); err != nil {
		return Loan{}, false, err
	}
	if _, err := parseAmount("outstanding", req.Outstanding); err != nil {
		return Loan{}, false, fmt.Errorf("%w (um financiamento novo ainda deve alguma coisa)", err)
	}
	st := req.LoanStatementRequest

	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := profile.Check(ctx, tx, profileID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			INSERT INTO account (id, name, institution, type, tracking_mode, profile_id)
			VALUES ($1, $2, $3, 'loan', $4, $5)
			ON CONFLICT (id) DO NOTHING`, id, terms.Name, terms.Lender, trackLoan, profileID)
		if err != nil {
			return err
		}
		if created = tag.RowsAffected() > 0; !created {
			// O id já existia: tem de ser de um financiamento.
			var isLoan bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM loan WHERE account_id = $1)`, id).
				Scan(&isLoan); err != nil {
				return err
			}
			if !isLoan {
				return fmt.Errorf("%w: o id %s já é de uma conta que não é um financiamento", svc.ErrConflict, id)
			}
			return nil
		}
		// A conta nasce devendo o saldo devedor: é a dívida no patrimônio.
		if err := balance.Open(ctx, tx, s.reg, id, "-"+st.Outstanding, st.Outstanding); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO loan (account_id, system, annual_rate, monthly_fees, original_amount,
			                  outstanding, remaining_months, next_due_date, as_of)
			VALUES ($1, $2, $3::numeric, $4::numeric, nullif($5, '')::numeric,
			        $6::numeric, $7, $8::date, $9::date)`,
			id, terms.System, terms.AnnualRate, terms.MonthlyFees, terms.OriginalAmount,
			st.Outstanding, st.RemainingMonths, st.NextDueDate, st.AsOf); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO loan_statement (account_id, as_of, outstanding, remaining_months, next_due_date)
			VALUES ($1, $2::date, $3::numeric, $4, $5::date)`,
			id, st.AsOf, st.Outstanding, st.RemainingMonths, st.NextDueDate); err != nil {
			return err
		}
		return s.publishLoan(ctx, tx, id)
	})
	if err != nil {
		return Loan{}, false, err
	}
	if created {
		s.log.Info("financiamento cadastrado", "correlationId", id, "accountId", id,
			"system", terms.System, "outstanding", st.Outstanding)
	}
	loan, err = s.GetLoan(ctx, id)
	return loan, created, err
}

// UpdateLoanTerms troca as condições do contrato (nome, banco, sistema, taxa,
// encargos). O saldo devedor não muda: ele só muda por um demonstrativo.
func (s *Service) UpdateLoanTerms(ctx context.Context, id uuid.UUID, req LoanTerms) (Loan, error) {
	terms, err := parseTerms(req)
	if err != nil {
		return Loan{}, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// A conta primeiro, e depois o financiamento: a mesma ordem do saldo
		// devedor informado. Na ordem contrária, os dois ao mesmo tempo
		// esperariam um pelo outro (deadlock).
		if err := lockAccount(ctx, tx, id, trackLoan); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			UPDATE loan
			   SET system = $2, annual_rate = $3::numeric, monthly_fees = $4::numeric,
			       original_amount = nullif($5, '')::numeric, version = version + 1, updated_at = now()
			 WHERE account_id = $1`,
			id, terms.System, terms.AnnualRate, terms.MonthlyFees, terms.OriginalAmount)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: financiamento %s", ErrNotFound, id)
		}
		// O nome e o banco ficam na conta: uma versão nova da conta leva o
		// nome novo ao Analytics, sem mudar o saldo.
		if _, err := tx.Exec(ctx, `UPDATE account SET name = $2, institution = $3 WHERE id = $1`,
			id, terms.Name, terms.Lender); err != nil {
			return err
		}
		if _, err := balance.Touch(ctx, tx, s.reg, id, messages.BalanceUpdatedV1ReasonSnapshot, id.String()); err != nil {
			return err
		}
		return s.publishLoan(ctx, tx, id)
	})
	if err != nil {
		return Loan{}, err
	}
	s.log.Info("financiamento alterado", "correlationId", id, "accountId", id, "annualRate", terms.AnnualRate)
	return s.GetLoan(ctx, id)
}

// RecordLoanStatement guarda um saldo devedor informado. Vale o da data mais
// recente: informar depois uma data antiga não muda o saldo atual, e informar
// a mesma data de novo corrige o valor.
func (s *Service) RecordLoanStatement(ctx context.Context, id uuid.UUID, req LoanStatementRequest) (Loan, error) {
	if err := parseStatement(req); err != nil {
		return Loan{}, err
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// A trava vem antes: dois demonstrativos ao mesmo tempo são aplicados
		// um depois do outro.
		if err := lockAccount(ctx, tx, id, trackLoan); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO loan_statement (account_id, as_of, outstanding, remaining_months, next_due_date)
			VALUES ($1, $2::date, $3::numeric, $4, $5::date)
			ON CONFLICT (account_id, as_of) DO UPDATE
			   SET outstanding = EXCLUDED.outstanding, remaining_months = EXCLUDED.remaining_months,
			       next_due_date = EXCLUDED.next_due_date, updated_at = now()`,
			id, req.AsOf, req.Outstanding, req.RemainingMonths, req.NextDueDate); err != nil {
			return err
		}
		var outstanding string
		if err := tx.QueryRow(ctx, `
			WITH latest AS (
			    SELECT * FROM loan_statement WHERE account_id = $1 ORDER BY as_of DESC LIMIT 1
			)
			UPDATE loan l
			   SET outstanding = latest.outstanding, remaining_months = latest.remaining_months,
			       next_due_date = latest.next_due_date, as_of = latest.as_of,
			       version = l.version + 1, updated_at = now()
			  FROM latest
			 WHERE l.account_id = latest.account_id
			RETURNING l.outstanding::text`, id).Scan(&outstanding); err != nil {
			return err
		}
		if _, err := balance.SetDebt(ctx, tx, s.reg, id, outstanding, id.String()); err != nil {
			return err
		}
		return s.publishLoan(ctx, tx, id)
	})
	if err != nil {
		return Loan{}, err
	}
	s.log.Info("saldo devedor informado", "correlationId", id, "accountId", id,
		"asOf", req.AsOf, "outstanding", req.Outstanding)
	return s.GetLoan(ctx, id)
}

// GetLoan devolve um financiamento.
func (s *Service) GetLoan(ctx context.Context, id uuid.UUID) (Loan, error) {
	return getLoan(ctx, s.pool, id)
}

// ListLoans devolve os financiamentos do perfil, do mais antigo para o mais novo.
func (s *Service) ListLoans(ctx context.Context, profileID uuid.UUID) ([]Loan, error) {
	rows, err := s.pool.Query(ctx, selectLoan+`
		 WHERE a.archived_at IS NULL AND a.profile_id = $1
		 ORDER BY l.created_at, l.account_id`, profileID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanLoan)
}

// querier é o que getLoan precisa: o pool ou uma transação.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func getLoan(ctx context.Context, q querier, id uuid.UUID) (Loan, error) {
	rows, err := q.Query(ctx, selectLoan+` WHERE l.account_id = $1`, id)
	if err != nil {
		return Loan{}, err
	}
	loan, err := pgx.CollectExactlyOneRow(rows, scanLoan)
	if errors.Is(err, pgx.ErrNoRows) {
		return Loan{}, fmt.Errorf("%w: financiamento %s", ErrNotFound, id)
	}
	return loan, err
}

// publishLoan grava o loan.updated com o estado do financiamento como ficou,
// lido na própria transação.
func (s *Service) publishLoan(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	loan, err := getLoan(ctx, tx, id)
	if err != nil {
		return err
	}
	payload := messages.LoanUpdatedV1{
		LoanID:          loan.ID.String(),
		Version:         int(loan.Version),
		Name:            loan.Name,
		Lender:          loan.Lender,
		System:          messages.LoanUpdatedV1System(loan.System),
		AnnualRate:      loan.AnnualRate,
		MonthlyFees:     loan.MonthlyFees,
		OriginalAmount:  loan.OriginalAmount,
		Outstanding:     loan.Outstanding,
		RemainingMonths: loan.RemainingMonths,
		NextDueDate:     loan.NextDueDate,
		AsOf:            loan.AsOf,
		UpdatedAt:       loan.UpdatedAt.UTC().Truncate(time.Millisecond),
	}
	env, err := s.reg.New("loan.updated", 1, id.String(), payload)
	if err != nil {
		return err
	}
	return outbox.Write(ctx, tx, env)
}
