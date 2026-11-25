package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/outbox"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/profile"
)

// SalaryRequest é o corpo de POST /api/salaries e de PUT /api/salaries/{id}.
type SalaryRequest struct {
	// ID é opcional, e só vale na criação: repetir o pedido com o mesmo id não
	// cadastra outro salário.
	ID   string `json:"salaryId,omitempty"`
	Name string `json:"name"`
	// Gross e Net são o bruto e o líquido mensais, em reais, como texto.
	Gross string `json:"gross"`
	Net   string `json:"net"`
	// PayDay é o dia do pagamento, de 1 a 31.
	PayDay int `json:"payDay"`
	// AccountID é a conta em que o salário cai. Opcional.
	AccountID string `json:"accountId,omitempty"`
	// FGTS diz se o salário tem FGTS (carteira assinada). Sem o campo, sim.
	FGTS *bool `json:"fgts,omitempty"`
	// VacationMonth é o mês das férias (1 a 12), em que entra o terço. Opcional.
	VacationMonth *int `json:"vacationMonth,omitempty"`
}

// Salary é um salário cadastrado.
type Salary struct {
	ID            uuid.UUID  `json:"salaryId"`
	Name          string     `json:"name"`
	Gross         string     `json:"gross"`
	Net           string     `json:"net"`
	PayDay        int        `json:"payDay"`
	AccountID     *uuid.UUID `json:"accountId,omitempty"`
	FGTS          bool       `json:"fgts"`
	VacationMonth *int       `json:"vacationMonth,omitempty"`
	// ProfileID é o perfil (a pessoa) que recebe o salário (ADR-036).
	ProfileID uuid.UUID `json:"profileId"`
	// Version sobe a cada mudança. O Analytics alcançou o salário quando
	// mostra a mesma versão.
	Version   int64     `json:"version"`
	Active    bool      `json:"active"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// SalaryList é a resposta de GET /api/salaries: os salários ativos e as somas
// do mês.
type SalaryList struct {
	Salaries     []Salary `json:"salaries"`
	MonthlyGross string   `json:"monthlyGross"`
	MonthlyNet   string   `json:"monthlyNet"`
	// MonthlyFGTS é o depósito mensal no FGTS: 8% do bruto dos salários com FGTS.
	MonthlyFGTS string `json:"monthlyFgts"`
}

// fgtsRate é a parte do bruto que o empregador deposita no FGTS todo mês.
const fgtsRate = "0.08"

// As colunas de um salário como a API o devolve, e a leitura delas.
const salaryColumns = `id, name, gross::text, net::text, pay_day, account_id, fgts, vacation_month,
	profile_id, version, ended_at IS NULL, updated_at`

const selectSalary = `SELECT ` + salaryColumns + ` FROM salary`

func scanSalary(row pgx.CollectableRow) (Salary, error) {
	var s Salary
	err := row.Scan(&s.ID, &s.Name, &s.Gross, &s.Net, &s.PayDay, &s.AccountID, &s.FGTS, &s.VacationMonth,
		&s.ProfileID, &s.Version, &s.Active, &s.UpdatedAt)
	return s, err
}

// salaryFields é o pedido já conferido.
type salaryFields struct {
	name, gross, net string
	payDay           int
	accountID        *uuid.UUID
	fgts             bool
	vacationMonth    *int
}

// parseSalary confere o pedido. A conta em que o salário cai tem de ser do
// perfil do salário (profileID).
func (s *Service) parseSalary(ctx context.Context, profileID uuid.UUID, req SalaryRequest) (salaryFields, error) {
	var f salaryFields
	var err error
	if f.name, err = parseText("name", req.Name, maxName, true); err != nil {
		return f, err
	}
	gross, err := parseAmount("gross", req.Gross)
	if err != nil {
		return f, err
	}
	net, err := parseAmount("net", req.Net)
	if err != nil {
		return f, err
	}
	if net.GreaterThan(gross) {
		return f, fmt.Errorf("%w: o líquido (net) não pode ser maior que o bruto (gross)", ErrInvalid)
	}
	f.gross, f.net = req.Gross, req.Net
	if req.PayDay < 1 || req.PayDay > 31 {
		return f, fmt.Errorf("%w: payDay deve ser um dia de 1 a 31", ErrInvalid)
	}
	f.payDay = req.PayDay
	f.fgts = req.FGTS == nil || *req.FGTS
	if req.VacationMonth != nil && (*req.VacationMonth < 1 || *req.VacationMonth > 12) {
		return f, fmt.Errorf("%w: vacationMonth deve ser um mês de 1 a 12", ErrInvalid)
	}
	f.vacationMonth = req.VacationMonth
	if req.AccountID != "" {
		id, err := parseID("accountId", req.AccountID)
		if err != nil {
			return f, err
		}
		var (
			mode  string
			owner uuid.UUID
		)
		err = s.pool.QueryRow(ctx, `SELECT tracking_mode, profile_id FROM account WHERE id = $1`, id).
			Scan(&mode, &owner)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return f, fmt.Errorf("%w: a conta %s não existe", ErrInvalid, id)
		case err != nil:
			return f, err
		case mode != trackTransactions:
			return f, fmt.Errorf("%w: o salário cai numa conta com extrato, e a conta %s não tem", ErrInvalid, id)
		case owner != profileID:
			return f, fmt.Errorf("%w: a conta %s é de outro perfil", ErrInvalid, id)
		}
		f.accountID = &id
	}
	return f, nil
}

// CreateSalary cadastra um salário e publica o salary.updated dele. Devolve
// created = false, com o salário que já existia, se o id do pedido já estava
// em uso. O salário é do perfil dado.
func (s *Service) CreateSalary(ctx context.Context, profileID uuid.UUID, req SalaryRequest) (salary Salary, created bool, err error) {
	id, err := uuid.NewV7()
	if err != nil {
		return Salary{}, false, err
	}
	if req.ID != "" {
		if id, err = parseID("salaryId", req.ID); err != nil {
			return Salary{}, false, err
		}
	}
	f, err := s.parseSalary(ctx, profileID, req)
	if err != nil {
		return Salary{}, false, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := profile.Check(ctx, tx, profileID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			INSERT INTO salary (id, name, gross, net, pay_day, account_id, fgts, vacation_month, profile_id)
			VALUES ($1, $2, $3::numeric, $4::numeric, $5, $6, $7, $8, $9)
			ON CONFLICT (id) DO NOTHING
			RETURNING `+salaryColumns,
			id, f.name, f.gross, f.net, f.payDay, f.accountID, f.fgts, f.vacationMonth, profileID)
		if err != nil {
			return err
		}
		salary, err = pgx.CollectExactlyOneRow(rows, scanSalary)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // o id já existia
		}
		if err != nil {
			return err
		}
		created = true
		return s.publishSalary(ctx, tx, salary)
	})
	if err != nil {
		return Salary{}, false, err
	}
	if !created {
		salary, err = s.GetSalary(ctx, id)
		return salary, false, err
	}
	s.log.Info("salário cadastrado", "correlationId", id, "salaryId", id, "net", salary.Net)
	return salary, true, nil
}

// UpdateSalary troca os dados de um salário ativo.
func (s *Service) UpdateSalary(ctx context.Context, id uuid.UUID, req SalaryRequest) (Salary, error) {
	if req.ID != "" && req.ID != id.String() {
		return Salary{}, fmt.Errorf("%w: salaryId do corpo é diferente do caminho", ErrInvalid)
	}
	// A alteração troca o salário inteiro: sem o campo, "fgts" viraria "sim"
	// em silêncio, e um salário sem carteira ganharia 13º e FGTS na projeção.
	if req.FGTS == nil {
		return Salary{}, fmt.Errorf("%w: informe fgts na alteração (o salário é trocado inteiro)", ErrInvalid)
	}
	current, err := s.GetSalary(ctx, id)
	if err != nil {
		return Salary{}, err
	}
	f, err := s.parseSalary(ctx, current.ProfileID, req)
	if err != nil {
		return Salary{}, err
	}
	var salary Salary
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			UPDATE salary
			   SET name = $2, gross = $3::numeric, net = $4::numeric, pay_day = $5, account_id = $6,
			       fgts = $7, vacation_month = $8, version = version + 1, updated_at = now()
			 WHERE id = $1 AND ended_at IS NULL
			RETURNING `+salaryColumns,
			id, f.name, f.gross, f.net, f.payDay, f.accountID, f.fgts, f.vacationMonth)
		if err != nil {
			return err
		}
		salary, err = pgx.CollectExactlyOneRow(rows, scanSalary)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: salário %s (ou já encerrado)", ErrNotFound, id)
		}
		if err != nil {
			return err
		}
		return s.publishSalary(ctx, tx, salary)
	})
	if err != nil {
		return Salary{}, err
	}
	s.log.Info("salário alterado", "correlationId", id, "salaryId", id, "version", salary.Version)
	return salary, nil
}

// EndSalary encerra um salário (saiu do emprego): ele deixa de entrar nas
// projeções. Encerrar de novo não muda nada.
func (s *Service) EndSalary(ctx context.Context, id uuid.UUID) error {
	ended := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			UPDATE salary
			   SET ended_at = now(), version = version + 1, updated_at = now()
			 WHERE id = $1 AND ended_at IS NULL
			RETURNING `+salaryColumns, id)
		if err != nil {
			return err
		}
		salary, err := pgx.CollectExactlyOneRow(rows, scanSalary)
		if errors.Is(err, pgx.ErrNoRows) {
			// Já encerrado, ou não existe.
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM salary WHERE id = $1)`, id).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return fmt.Errorf("%w: salário %s", ErrNotFound, id)
			}
			return nil
		}
		if err != nil {
			return err
		}
		ended = true
		return s.publishSalary(ctx, tx, salary)
	})
	if ended {
		s.log.Info("salário encerrado", "correlationId", id, "salaryId", id)
	}
	return err
}

// GetSalary devolve um salário, ativo ou encerrado.
func (s *Service) GetSalary(ctx context.Context, id uuid.UUID) (Salary, error) {
	return s.getSalary(ctx, s.pool, id)
}

func (s *Service) getSalary(ctx context.Context, q querier, id uuid.UUID) (Salary, error) {
	rows, err := q.Query(ctx, selectSalary+` WHERE id = $1`, id)
	if err != nil {
		return Salary{}, err
	}
	salary, err := pgx.CollectExactlyOneRow(rows, scanSalary)
	if errors.Is(err, pgx.ErrNoRows) {
		return Salary{}, fmt.Errorf("%w: salário %s", ErrNotFound, id)
	}
	return salary, err
}

// ListSalaries devolve os salários ativos do perfil e as somas do mês.
func (s *Service) ListSalaries(ctx context.Context, profileID uuid.UUID) (SalaryList, error) {
	rows, err := s.pool.Query(ctx, selectSalary+`
		 WHERE ended_at IS NULL AND profile_id = $1
		 ORDER BY created_at, id`, profileID)
	if err != nil {
		return SalaryList{}, err
	}
	salaries, err := pgx.CollectRows(rows, scanSalary)
	if err != nil {
		return SalaryList{}, err
	}
	list := SalaryList{Salaries: salaries}
	err = s.pool.QueryRow(ctx, `
		SELECT coalesce(sum(gross), 0)::numeric(20, 2)::text,
		       coalesce(sum(net), 0)::numeric(20, 2)::text,
		       coalesce(sum(round(gross * $1::numeric, 2)) FILTER (WHERE fgts), 0)::numeric(20, 2)::text
		  FROM salary WHERE ended_at IS NULL AND profile_id = $2`, fgtsRate, profileID).Scan(&list.MonthlyGross, &list.MonthlyNet, &list.MonthlyFGTS)
	return list, err
}

// publishSalary grava o salary.updated com o estado do salário, na transação tx.
func (s *Service) publishSalary(ctx context.Context, tx pgx.Tx, salary Salary) error {
	payload := messages.SalaryUpdatedV1{
		SalaryID:      salary.ID.String(),
		Version:       int(salary.Version),
		Name:          salary.Name,
		Gross:         salary.Gross,
		Net:           salary.Net,
		PayDay:        salary.PayDay,
		Fgts:          salary.FGTS,
		VacationMonth: salary.VacationMonth,
		Active:        salary.Active,
		UpdatedAt:     salary.UpdatedAt.UTC().Truncate(time.Millisecond),
	}
	profileID := salary.ProfileID.String()
	payload.ProfileID = &profileID
	if salary.AccountID != nil {
		accountID := salary.AccountID.String()
		payload.AccountID = &accountID
	}
	env, err := s.reg.New("salary.updated", 1, salary.ID.String(), payload)
	if err != nil {
		return err
	}
	return outbox.Write(ctx, tx, env)
}
