//go:build integration

package strategy

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/db"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/testenv"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/ledger"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/orders"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/profile"
	"github.com/jesseantonio/personal-wealth-manager/services/core/migrations"
)

type fixture struct {
	t     *testing.T
	s     *Service
	clock time.Time
	// brokerage é uma conta de corretora com R$ 1.000.
	brokerage string
}

func newFixture(t *testing.T, now string) *fixture {
	t.Helper()
	ctx := context.Background()
	pool := testenv.Postgres(t)
	require.NoError(t, db.Migrate(ctx, pool, migrations.FS))
	log := testenv.Logger(t)
	loc, err := time.LoadLocation("America/Sao_Paulo")
	require.NoError(t, err)

	f := &fixture{t: t}
	f.set(now)
	f.s = New(pool, envelope.Default, log, orders.New(pool, envelope.Default, log, time.Minute), loc)
	f.s.now = func() time.Time { return f.clock }

	book := ledger.New(pool, envelope.Default, log)
	account, _, err := book.CreateAccount(ctx, profile.Default, ledger.CreateAccountRequest{
		Name: "Corretora", Type: "brokerage", OpeningBalance: "1000.00",
	})
	require.NoError(t, err)
	f.brokerage = account.ID.String()
	return f
}

// set põe o relógio às 10h (de Brasília) do dia dado.
func (f *fixture) set(day string) {
	t, err := time.Parse(time.DateOnly, day)
	require.NoError(f.t, err)
	f.clock = t.Add(13 * time.Hour)
}

func (f *fixture) plan(mode, amount string) uuid.UUID {
	f.t.Helper()
	p, created, err := f.s.Create(context.Background(), profile.Default, PlanRequest{
		AccountID: f.brokerage, Symbol: "BTC", Amount: amount, Frequency: Monthly, Day: 5, Mode: mode,
	})
	require.NoError(f.t, err)
	require.True(f.t, created)
	return p.ID
}

func (f *fixture) signals(plan uuid.UUID) []string {
	f.t.Helper()
	rows, err := f.s.pool.Query(context.Background(),
		`SELECT due_on::text || ' ' || status FROM dca_signal WHERE plan_id = $1 ORDER BY due_on`, plan)
	require.NoError(f.t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		require.NoError(f.t, rows.Scan(&s))
		out = append(out, s)
	}
	return out
}

func (f *fixture) events() int {
	var n int
	require.NoError(f.t, f.s.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM outbox WHERE subject = 'evt.strategy.signal.raised'`).Scan(&n))
	return n
}

func TestCheckRaisesOneSignalPerDateAndOnlyTheLatestMissed(t *testing.T) {
	f := newFixture(t, "2026-11-05")
	ctx := context.Background()
	plan := f.plan(ModeAlert, "100.00")

	require.NoError(t, f.s.Check(ctx))
	require.NoError(t, f.s.Check(ctx))
	assert.Equal(t, []string{"2026-11-05 alerted"}, f.signals(plan), "criado no dia 5: o dia 5 já conta, uma vez")

	f.set("2026-12-04")
	require.NoError(t, f.s.Check(ctx))
	assert.Len(t, f.signals(plan), 1, "o dia 5 de dezembro ainda não chegou")

	// O Core ficou fora em janeiro, fevereiro e março: só o dia 5 de março gera sinal.
	f.set("2027-03-10")
	require.NoError(t, f.s.Check(ctx))
	assert.Equal(t, []string{"2026-11-05 alerted", "2027-03-05 alerted"}, f.signals(plan))
	assert.Equal(t, 2, f.events())

	p, err := f.s.Get(ctx, plan)
	require.NoError(t, err)
	assert.Equal(t, "2027-03-05", *p.LastDueOn)
	assert.Equal(t, "2027-04-05", *p.NextDueOn)

	require.NoError(t, f.s.Cancel(ctx, plan))
	f.set("2027-04-05")
	require.NoError(t, f.s.Check(ctx))
	assert.Len(t, f.signals(plan), 2, "um plano encerrado não gera sinal")
	_, _, err = f.s.RunNow(ctx, plan)
	assert.ErrorIs(t, err, svc.ErrInvalid)
}

func TestOrderModeWaitsForApprovalAndBuysThroughTheSaga(t *testing.T) {
	f := newFixture(t, "2026-11-17")
	ctx := context.Background()
	plan := f.plan(ModeOrder, "600.00")

	signal, created, err := f.s.RunNow(ctx, plan)
	require.NoError(t, err)
	require.True(t, created)
	assert.Equal(t, "pending", signal.Status, "a compra espera a aprovação")
	assert.Nil(t, signal.OrderID)
	var orders int
	require.NoError(t, f.s.pool.QueryRow(ctx, `SELECT count(*) FROM orders`).Scan(&orders))
	assert.Zero(t, orders, "nada é comprado sem a aprovação")
	pending, err := f.s.Signals(ctx, profile.Default, true, 10)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, "600.00", pending[0].Amount)

	approved, err := f.s.Decide(ctx, signal.ID, true)
	require.NoError(t, err)
	assert.Equal(t, "ordered", approved.Status)
	require.NotNil(t, approved.OrderID)
	var status, origin, available, reserved string
	require.NoError(t, f.s.pool.QueryRow(ctx, `SELECT status, origin FROM orders WHERE id = $1`, *approved.OrderID).
		Scan(&status, &origin))
	assert.Equal(t, []string{"reserved", "alert"}, []string{status, origin})
	require.NoError(t, f.s.pool.QueryRow(ctx,
		`SELECT available::text, reserved::text FROM cash_balance WHERE account_id = $1`, f.brokerage).
		Scan(&available, &reserved))
	assert.Equal(t, []string{"400.00", "600.00"}, []string{available, reserved}, "a reserva do saldo (R2)")

	_, err = f.s.Decide(ctx, signal.ID, true)
	assert.ErrorIs(t, err, ErrDecided, "aprovar de novo não compra de novo")
	_, err = f.s.Decide(ctx, signal.ID, false)
	assert.ErrorIs(t, err, ErrDecided)

	// Sem saldo para a próxima: aprovada, a ordem é recusada, e o sinal diz isso.
	f.set("2026-12-05")
	require.NoError(t, f.s.Check(ctx))
	pending, err = f.s.Signals(ctx, profile.Default, true, 10)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	refused, err := f.s.Decide(ctx, pending[0].ID, true)
	require.NoError(t, err)
	assert.Equal(t, "rejected", refused.Status)

	// A de janeiro é dispensada: nada é comprado.
	f.set("2027-01-05")
	require.NoError(t, f.s.Check(ctx))
	pending, err = f.s.Signals(ctx, profile.Default, true, 10)
	require.NoError(t, err)
	dismissed, err := f.s.Decide(ctx, pending[0].ID, false)
	require.NoError(t, err)
	assert.Equal(t, "dismissed", dismissed.Status)
	assert.Nil(t, dismissed.OrderID)

	assert.Equal(t, []string{"2026-11-17 ordered", "2026-12-05 rejected", "2027-01-05 dismissed"}, f.signals(plan))
	assert.Equal(t, 3, f.events(), "um strategy.signal.raised por data")
	var decided int
	require.NoError(t, f.s.pool.QueryRow(ctx,
		`SELECT count(*) FROM outbox WHERE subject = 'evt.strategy.signal.decided'`).Scan(&decided))
	assert.Equal(t, 3, decided, "e um strategy.signal.decided por decisão")
	_, err = f.s.Decide(ctx, uuid.Must(uuid.NewV7()), true)
	assert.ErrorIs(t, err, svc.ErrNotFound)
}

func TestCreateRefusesWhatCannotBuy(t *testing.T) {
	f := newFixture(t, "2026-11-17")
	ctx := context.Background()
	other := uuid.MustParse("0193a1c4-0000-7000-8000-0000000000a1")
	_, err := f.s.pool.Exec(ctx, `INSERT INTO profile (id, name) VALUES ($1, 'Ana')`, other)
	require.NoError(t, err)

	for name, c := range map[string]struct {
		profile uuid.UUID
		req     PlanRequest
	}{
		"dia 29":             {profile.Default, PlanRequest{AccountID: f.brokerage, Symbol: "BTC", Amount: "10", Frequency: Monthly, Day: 29, Mode: ModeAlert}},
		"semana dia 8":       {profile.Default, PlanRequest{AccountID: f.brokerage, Symbol: "BTC", Amount: "10", Frequency: Weekly, Day: 8, Mode: ModeAlert}},
		"modo desconhecido":  {profile.Default, PlanRequest{AccountID: f.brokerage, Symbol: "BTC", Amount: "10", Frequency: Monthly, Day: 5, Mode: "auto"}},
		"ativo desconhecido": {profile.Default, PlanRequest{AccountID: f.brokerage, Symbol: "DOGE", Amount: "10", Frequency: Monthly, Day: 5, Mode: ModeAlert}},
		"outro perfil":       {other, PlanRequest{AccountID: f.brokerage, Symbol: "BTC", Amount: "10", Frequency: Monthly, Day: 5, Mode: ModeAlert}},
		"valor zero":         {profile.Default, PlanRequest{AccountID: f.brokerage, Symbol: "BTC", Amount: "0", Frequency: Monthly, Day: 5, Mode: ModeAlert}},
	} {
		_, _, err := f.s.Create(ctx, c.profile, c.req)
		assert.ErrorIs(t, err, svc.ErrInvalid, name)
	}
}
