// Package strategy são os planos DCA do Core (ADR-037): comprar o mesmo valor
// de um ativo em datas fixas, sem olhar o preço.
//
// Um verificador periódico confere, em cada plano ativo, se a data mais
// recente do calendário já gerou sinal. Se não gerou, grava o sinal, numa
// transação só com tudo o que ele causa:
//   - no modo alert, só o aviso;
//   - no modo order, a proposta de compra, que espera a aprovação da pessoa:
//     nada é comprado sem ela (decision.go);
//   - o strategy.signal.raised na outbox, para os avisos e para o Analytics.
//
// Um sinal por plano e por data (UNIQUE no banco): o verificador pode rodar
// duas vezes, ou o Core reiniciar no meio, e o dia nunca gera dois alertas nem
// duas ordens. Se o Core ficou fora em várias datas, só a mais recente gera
// sinal: um plano não compra de uma vez o que deixou de comprar.
package strategy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/money"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/outbox"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/orders"
)

// Frequências e modos de um plano.
const (
	Monthly = "monthly"
	Weekly  = "weekly"

	ModeAlert = "alert"
	ModeOrder = "order"

	statusAlerted   = "alerted"
	statusPending   = "pending"
	statusOrdered   = "ordered"
	statusRefused   = "rejected"
	statusDismissed = "dismissed"
)

// Service implementa os planos.
type Service struct {
	pool   *pgxpool.Pool
	reg    *envelope.Registry
	log    *slog.Logger
	orders *orders.Service
	// loc é o fuso do calendário dos planos (REPORT_TIMEZONE): o dia 5 é o
	// dia 5 no Brasil, e não em UTC.
	loc *time.Location
	now func() time.Time
}

// New cria o serviço.
func New(pool *pgxpool.Pool, reg *envelope.Registry, log *slog.Logger, saga *orders.Service, loc *time.Location) *Service {
	return &Service{pool: pool, reg: reg, log: log, orders: saga, loc: loc, now: time.Now}
}

// today é a data de hoje no fuso dos planos, à meia-noite em UTC (só a data importa).
func (s *Service) today() time.Time {
	y, m, d := s.now().In(s.loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// isoWeekday é o dia da semana de 1 (segunda) a 7 (domingo).
func isoWeekday(day time.Time) int {
	return (int(day.Weekday())+6)%7 + 1
}

// LatestDue é a data mais recente do calendário do plano até today, inclusive.
func LatestDue(frequency string, day int, today time.Time) time.Time {
	if frequency == Weekly {
		return today.AddDate(0, 0, -((isoWeekday(today) - day + 7) % 7))
	}
	due := time.Date(today.Year(), today.Month(), day, 0, 0, 0, 0, time.UTC)
	if due.After(today) {
		due = due.AddDate(0, -1, 0) // day vai até 28: o mês anterior sempre tem esse dia
	}
	return due
}

// NextDue é a primeira data do calendário do plano depois de after.
func NextDue(frequency string, day int, after time.Time) time.Time {
	if frequency == Weekly {
		ahead := (day - isoWeekday(after) + 7) % 7
		if ahead == 0 {
			ahead = 7
		}
		return after.AddDate(0, 0, ahead)
	}
	due := time.Date(after.Year(), after.Month(), day, 0, 0, 0, 0, time.UTC)
	if !due.After(after) {
		due = due.AddDate(0, 1, 0)
	}
	return due
}

// PlanRequest é o corpo de POST /api/dca-plans.
type PlanRequest struct {
	// ID é opcional: repetir o pedido com o mesmo id não cria outro plano.
	ID        string `json:"planId,omitempty"`
	AccountID string `json:"accountId"`
	Symbol    string `json:"symbol"`
	Amount    string `json:"amount"`
	Frequency string `json:"frequency"`
	Day       int    `json:"day"`
	Mode      string `json:"mode"`
}

// Plan é um plano, como a API o devolve.
type Plan struct {
	ID        uuid.UUID `json:"planId"`
	AccountID uuid.UUID `json:"accountId"`
	Symbol    string    `json:"symbol"`
	Amount    string    `json:"amount"`
	Frequency string    `json:"frequency"`
	Day       int       `json:"day"`
	Mode      string    `json:"mode"`
	Active    bool      `json:"active"`
	StartsOn  string    `json:"startsOn"`
	LastDueOn *string   `json:"lastDueOn,omitempty"`
	// NextDueOn é a próxima data do calendário; vazio num plano encerrado.
	NextDueOn *string   `json:"nextDueOn,omitempty"`
	Signals   int       `json:"signals"`
	CreatedAt time.Time `json:"createdAt"`
}

// Signal é um sinal de um plano.
type Signal struct {
	ID      uuid.UUID  `json:"signalId"`
	PlanID  uuid.UUID  `json:"planId"`
	DueOn   string     `json:"dueOn"`
	Status  string     `json:"status"`
	OrderID *uuid.UUID `json:"orderId,omitempty"`
	// O que o sinal propõe, para a tela de aprovação.
	AccountID uuid.UUID `json:"accountId"`
	Symbol    string    `json:"symbol"`
	Amount    string    `json:"amount"`
	CreatedAt time.Time `json:"createdAt"`
}

const selectPlan = `
	SELECT p.id, p.account_id, a.symbol, p.amount::text, p.frequency, p.day, p.mode, p.active,
	       p.starts_on, p.last_due_on, p.created_at,
	       (SELECT count(*) FROM dca_signal s WHERE s.plan_id = p.id)
	  FROM dca_plan p
	  JOIN asset a ON a.id = p.asset_id`

func scanPlan(row pgx.CollectableRow) (Plan, error) {
	var (
		p          Plan
		starts     time.Time
		last       *time.Time
		signals    int64
		dayOfCycle int16
	)
	err := row.Scan(&p.ID, &p.AccountID, &p.Symbol, &p.Amount, &p.Frequency, &dayOfCycle, &p.Mode, &p.Active,
		&starts, &last, &p.CreatedAt, &signals)
	if err != nil {
		return p, err
	}
	p.Day, p.Signals, p.StartsOn = int(dayOfCycle), int(signals), starts.Format(time.DateOnly)
	after := starts.AddDate(0, 0, -1)
	if last != nil {
		label := last.Format(time.DateOnly)
		p.LastDueOn, after = &label, *last
	}
	if p.Active {
		next := NextDue(p.Frequency, p.Day, after).Format(time.DateOnly)
		p.NextDueOn = &next
	}
	return p, nil
}

// Create cria o plano. A conta tem de ser de corretora e do perfil dado.
// Devolve created = false, com o plano que já existia, se o id já estava em uso.
func (s *Service) Create(ctx context.Context, profileID uuid.UUID, req PlanRequest) (Plan, bool, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return Plan{}, false, err
	}
	if req.ID != "" {
		if id, err = uuid.Parse(req.ID); err != nil {
			return Plan{}, false, fmt.Errorf("%w: planId deve ser um UUID", svc.ErrInvalid)
		}
	}
	accountID, err := uuid.Parse(req.AccountID)
	if err != nil {
		return Plan{}, false, fmt.Errorf("%w: accountId deve ser um UUID", svc.ErrInvalid)
	}
	if _, err := money.Amount(req.Amount); err != nil {
		return Plan{}, false, fmt.Errorf("%w: amount: %w", svc.ErrInvalid, err)
	}
	switch {
	case req.Frequency == Monthly && (req.Day < 1 || req.Day > 28):
		return Plan{}, false, fmt.Errorf("%w: no plano mensal, day vai de 1 a 28", svc.ErrInvalid)
	case req.Frequency == Weekly && (req.Day < 1 || req.Day > 7):
		return Plan{}, false, fmt.Errorf("%w: no plano semanal, day vai de 1 (segunda) a 7 (domingo)", svc.ErrInvalid)
	case req.Frequency != Monthly && req.Frequency != Weekly:
		return Plan{}, false, fmt.Errorf(`%w: frequency deve ser "monthly" ou "weekly"`, svc.ErrInvalid)
	case req.Mode != ModeAlert && req.Mode != ModeOrder:
		return Plan{}, false, fmt.Errorf(`%w: mode deve ser "alert" (só avisa) ou "order" (compra)`, svc.ErrInvalid)
	}

	created := false
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			accountType *string
			owner       *uuid.UUID
			assetID     *uuid.UUID
		)
		if err := tx.QueryRow(ctx, `
			SELECT (SELECT type FROM account WHERE id = $1), (SELECT profile_id FROM account WHERE id = $1),
			       (SELECT id FROM asset WHERE symbol = $2)`, accountID, req.Symbol).
			Scan(&accountType, &owner, &assetID); err != nil {
			return err
		}
		switch {
		case accountType == nil:
			return fmt.Errorf("%w: a conta %s não existe", svc.ErrInvalid, accountID)
		case *accountType != "brokerage":
			return fmt.Errorf("%w: o plano compra numa conta de corretora", svc.ErrInvalid)
		case *owner != profileID:
			return fmt.Errorf("%w: a conta %s é de outro perfil", svc.ErrInvalid, accountID)
		case assetID == nil:
			return fmt.Errorf("%w: ativo %s não cadastrado", svc.ErrInvalid, req.Symbol)
		}
		tag, err := tx.Exec(ctx, `
			INSERT INTO dca_plan (id, account_id, asset_id, amount, frequency, day, mode, starts_on)
			VALUES ($1, $2, $3, $4::numeric, $5, $6, $7, $8)
			ON CONFLICT (id) DO NOTHING`,
			id, accountID, *assetID, req.Amount, req.Frequency, req.Day, req.Mode, s.today())
		created = err == nil && tag.RowsAffected() > 0
		return err
	})
	if err != nil {
		return Plan{}, false, err
	}
	if created {
		s.log.Info("plano DCA criado", "correlationId", id, "planId", id, "accountId", accountID,
			"symbol", req.Symbol, "amount", req.Amount, "frequency", req.Frequency, "day", req.Day, "mode", req.Mode)
	}
	plan, err := s.Get(ctx, id)
	return plan, created, err
}

// Get devolve um plano.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Plan, error) {
	rows, err := s.pool.Query(ctx, selectPlan+` WHERE p.id = $1`, id)
	if err != nil {
		return Plan{}, err
	}
	plan, err := pgx.CollectExactlyOneRow(rows, scanPlan)
	if errors.Is(err, pgx.ErrNoRows) {
		return Plan{}, fmt.Errorf("%w: plano %s", svc.ErrNotFound, id)
	}
	return plan, err
}

// List devolve os planos do perfil, os ativos primeiro.
func (s *Service) List(ctx context.Context, profileID uuid.UUID) ([]Plan, error) {
	rows, err := s.pool.Query(ctx, selectPlan+`
		 WHERE p.account_id IN (SELECT id FROM account WHERE profile_id = $1)
		 ORDER BY p.active DESC, p.created_at, p.id`, profileID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanPlan)
}

// Cancel encerra o plano: ele não gera mais sinais. Encerrar de novo não muda nada.
func (s *Service) Cancel(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `UPDATE dca_plan SET active = false, updated_at = now() WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: plano %s", svc.ErrNotFound, id)
	}
	s.log.Info("plano DCA encerrado", "correlationId", id, "planId", id)
	return nil
}

// RunNow gera o sinal de hoje, fora do calendário: é o teste do plano (e o
// da apresentação). Hoje já tem sinal: devolve o que existe, com created = false.
func (s *Service) RunNow(ctx context.Context, id uuid.UUID) (Signal, bool, error) {
	return s.raise(ctx, id, s.today(), true)
}

// Run confere os planos a cada every, até ctx terminar.
func (s *Service) Run(every time.Duration) func(context.Context) {
	return func(ctx context.Context) {
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			if err := s.Check(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("planos DCA: a verificação falhou; tenta de novo na próxima volta", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}
}

// Check gera o sinal de cada plano ativo cuja data mais recente ainda não
// gerou. Um plano que falha não impede os outros.
func (s *Service) Check(ctx context.Context) error {
	today := s.today()
	rows, err := s.pool.Query(ctx, `
		SELECT id, frequency, day, starts_on, last_due_on FROM dca_plan WHERE active`)
	if err != nil {
		return err
	}
	type due struct {
		id  uuid.UUID
		day time.Time
	}
	var pending []due
	for rows.Next() {
		var (
			id        uuid.UUID
			frequency string
			day       int16
			starts    time.Time
			last      *time.Time
		)
		if err := rows.Scan(&id, &frequency, &day, &starts, &last); err != nil {
			rows.Close()
			return err
		}
		latest := LatestDue(frequency, int(day), today)
		if !latest.Before(starts) && (last == nil || latest.After(*last)) {
			pending = append(pending, due{id, latest})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var failed error
	for _, d := range pending {
		if _, _, err := s.raise(ctx, d.id, d.day, false); err != nil {
			failed = errors.Join(failed, fmt.Errorf("plano %s: %w", d.id, err))
		}
	}
	return failed
}

// raise grava o sinal do plano na data due e o evento, numa transação só. No
// modo order, o sinal nasce pendente: a compra espera a aprovação (Decide).
func (s *Service) raise(ctx context.Context, planID uuid.UUID, due time.Time, manual bool) (Signal, bool, error) {
	signal := Signal{PlanID: planID, DueOn: due.Format(time.DateOnly)}
	var (
		created bool
		event   messages.StrategySignalRaisedV1
	)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			active  bool
			profile uuid.UUID
		)
		err := tx.QueryRow(ctx, `
			SELECT p.account_id::text, a.symbol, p.amount::text, p.mode, p.active, acc.profile_id
			  FROM dca_plan p
			  JOIN asset a ON a.id = p.asset_id
			  JOIN account acc ON acc.id = p.account_id
			 WHERE p.id = $1
			   FOR UPDATE OF p`, planID).
			Scan(&event.AccountID, &event.Symbol, &event.Amount, &event.Mode, &active, &profile)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("%w: plano %s", svc.ErrNotFound, planID)
		case err != nil:
			return err
		case !active:
			return fmt.Errorf("%w: o plano %s está encerrado", svc.ErrInvalid, planID)
		}

		signal.Status = statusAlerted
		if event.Mode == ModeOrder {
			signal.Status = statusPending
		}
		if signal.ID, err = uuid.NewV7(); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			INSERT INTO dca_signal (id, plan_id, due_on, status) VALUES ($1, $2, $3, $4)
			ON CONFLICT (plan_id, due_on) DO NOTHING`, signal.ID, planID, due, signal.Status)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			// A data já gerou sinal: devolve o que existe.
			return tx.QueryRow(ctx, `SELECT id, status, order_id FROM dca_signal WHERE plan_id = $1 AND due_on = $2`,
				planID, due).Scan(&signal.ID, &signal.Status, &signal.OrderID)
		}
		created = true
		if _, err := tx.Exec(ctx, `
			UPDATE dca_plan SET last_due_on = greatest(last_due_on, $2::date), updated_at = now() WHERE id = $1`,
			planID, due); err != nil {
			return err
		}

		event.SignalID, event.PlanID, event.ProfileID = signal.ID.String(), planID.String(), profile.String()
		event.DueOn, event.Status = signal.DueOn, messages.StrategySignalRaisedV1Status(signal.Status)
		event.RaisedAt = s.now().UTC().Truncate(time.Millisecond)
		env, err := s.reg.New("strategy.signal.raised", 1, signal.ID.String(), event)
		if err != nil {
			return err
		}
		return outbox.Write(ctx, tx, env)
	})
	if err != nil {
		return Signal{}, false, err
	}
	signal.AccountID, signal.Symbol, signal.Amount = uuid.MustParse(event.AccountID), event.Symbol, event.Amount
	if created {
		s.log.Info("plano DCA: sinal gerado", "correlationId", signal.ID, "planId", planID, "signalId", signal.ID,
			"dueOn", signal.DueOn, "status", signal.Status, "manual", manual)
	}
	return signal, created, nil
}
