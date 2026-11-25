//go:build integration

package outbox_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/inbox"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/natsx"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/outbox"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/testenv"
)

// write grava n mensagens na outbox, numa transação só, e devolve os ids.
func write(t *testing.T, pool *pgxpool.Pool, reg *envelope.Registry, msgType string, n int) []uuid.UUID {
	t.Helper()
	ids := make([]uuid.UUID, 0, n)
	err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		for i := range n {
			env, err := reg.New(msgType, 1, "corr-1", testenv.Payload{N: i})
			if err != nil {
				return err
			}
			ids = append(ids, env.MessageID)
			if err := outbox.Write(t.Context(), tx, env); err != nil {
				return err
			}
		}
		return nil
	})
	require.NoError(t, err)
	return ids
}

func pendingCount(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(t.Context(),
		`SELECT count(*) FROM outbox WHERE published_at IS NULL`).Scan(&n))
	return n
}

func startRelay(t *testing.T, relay *outbox.Relay) {
	t.Helper()
	relay.Log = testenv.Logger(t)
	testenv.Run(t, func(ctx context.Context) { _ = relay.Run(ctx) })
}

// receive lê uma mensagem da assinatura e devolve o messageId dela.
func receive(t *testing.T, sub *nats.Subscription, timeout time.Duration) uuid.UUID {
	t.Helper()
	msg, err := sub.NextMsg(timeout)
	require.NoError(t, err, "a mensagem não chegou em %s", timeout)
	id, err := uuid.Parse(msg.Header.Get(jetstream.MsgIDHeader))
	require.NoError(t, err, "toda publicação leva Nats-Msg-Id = messageId")
	return id
}

// ADR-018: com o NOTIFY, a mensagem sai em menos de 100 ms, e sai uma vez só.
func TestRelayPublishesOnceWithinMillisecondsOfCommit(t *testing.T) {
	pool := testenv.Postgres(t)
	nc, js := testenv.NATS(t)
	reg, msgType, subject := testenv.MessageType(t, js, envelope.KindEvent)

	sub, err := nc.SubscribeSync(subject)
	require.NoError(t, err)

	// A leitura periódica fica longe de propósito: quem publica aqui é o NOTIFY.
	startRelay(t, &outbox.Relay{Pool: pool, JS: js, PollInterval: time.Minute})

	// Aquecimento: garante que o LISTEN já está de pé.
	warmup := write(t, pool, reg, msgType, 1)
	require.Equal(t, warmup[0], receive(t, sub, 10*time.Second))

	// A mediana, e não cada medida: uma pausa isolada da máquina não derruba
	// o teste. A leitura periódica está a um minuto, então qualquer chegada
	// em segundos já prova que foi o NOTIFY.
	var times []time.Duration
	for range 7 {
		start := time.Now()
		ids := write(t, pool, reg, msgType, 1)
		got := receive(t, sub, 5*time.Second)
		times = append(times, time.Since(start))
		assert.Equal(t, ids[0], got)
	}
	slices.Sort(times)
	median := times[len(times)/2]
	t.Logf("do commit à publicação: mediana %s, máximo %s", median, times[len(times)-1])
	assert.Less(t, median, 100*time.Millisecond, "do commit à publicação (mediana)")

	_, err = sub.NextMsg(300 * time.Millisecond)
	assert.ErrorIs(t, err, nats.ErrTimeout, "nenhuma mensagem deve sair duas vezes")
	assert.Zero(t, pendingCount(t, pool))
}

// Sem o LISTEN (ou se uma notificação se perder), a leitura periódica publica.
func TestRelayPollingPublishesWithoutNotify(t *testing.T) {
	pool := testenv.Postgres(t)
	nc, js := testenv.NATS(t)
	reg, msgType, subject := testenv.MessageType(t, js, envelope.KindEvent)

	sub, err := nc.SubscribeSync(subject)
	require.NoError(t, err)
	startRelay(t, &outbox.Relay{Pool: pool, JS: js, DisableListen: true, PollInterval: 200 * time.Millisecond})

	ids := write(t, pool, reg, msgType, 1)
	assert.Equal(t, ids[0], receive(t, sub, 5*time.Second))
}

// Uma transação desfeita não publica nada.
func TestRolledBackTransactionPublishesNothing(t *testing.T) {
	pool := testenv.Postgres(t)
	nc, js := testenv.NATS(t)
	reg, msgType, subject := testenv.MessageType(t, js, envelope.KindEvent)

	sub, err := nc.SubscribeSync(subject)
	require.NoError(t, err)
	startRelay(t, &outbox.Relay{Pool: pool, JS: js, PollInterval: 100 * time.Millisecond})

	tx, err := pool.Begin(t.Context())
	require.NoError(t, err)
	env, err := reg.New(msgType, 1, "corr-1", testenv.Payload{N: 1})
	require.NoError(t, err)
	require.NoError(t, outbox.Write(t.Context(), tx, env))
	require.NoError(t, tx.Rollback(t.Context()))

	_, err = sub.NextMsg(500 * time.Millisecond)
	assert.ErrorIs(t, err, nats.ErrTimeout)
}

// Várias réplicas do publicador não publicam a mesma mensagem duas vezes.
func TestConcurrentRelaysDoNotDuplicate(t *testing.T) {
	pool := testenv.Postgres(t)
	nc, js := testenv.NATS(t)
	reg, msgType, subject := testenv.MessageType(t, js, envelope.KindEvent)

	sub, err := nc.SubscribeSync(subject)
	require.NoError(t, err)

	const total = 300
	want := write(t, pool, reg, msgType, total)

	// Lotes pequenos, para as réplicas disputarem as linhas de verdade.
	for range 3 {
		startRelay(t, &outbox.Relay{Pool: pool, JS: js, BatchSize: 10, PollInterval: 50 * time.Millisecond})
	}

	seen := map[uuid.UUID]int{}
	for range total {
		seen[receive(t, sub, 10*time.Second)]++
	}
	_, err = sub.NextMsg(500 * time.Millisecond)
	assert.ErrorIs(t, err, nats.ErrTimeout, "publicações além das %d esperadas", total)

	assert.Len(t, seen, total)
	for _, id := range want {
		assert.Equal(t, 1, seen[id], "mensagem %s", id)
	}
	assert.Zero(t, pendingCount(t, pool))
}

// F6 e R6: com o broker fora do ar, as mensagens ficam na outbox. Quando ele
// volta, o publicador e o consumidor reconectam sozinhos e nada se perde.
func TestOutboxDrainsAfterBrokerOutage(t *testing.T) {
	container := testenv.BrokerContainer(t)
	pool := testenv.Postgres(t)
	nc, js := testenv.NATS(t)
	reg, msgType, subject := testenv.MessageType(t, js, envelope.KindEvent)

	_, err := pool.Exec(t.Context(), `CREATE TABLE effect (message_id uuid PRIMARY KEY)`)
	require.NoError(t, err)

	var mu sync.Mutex
	deliveries := 0
	cfg := testenv.Consumer(t, js, "EVT", subject)
	testenv.Run(t, func(ctx context.Context) {
		_ = natsx.Consume(ctx, js, cfg, inbox.Handle(pool, reg, testenv.Logger(t),
			func(ctx context.Context, tx pgx.Tx, env inbox.Message) error {
				mu.Lock()
				deliveries++
				mu.Unlock()
				_, err := tx.Exec(ctx, `INSERT INTO effect (message_id) VALUES ($1)`, env.MessageID)
				return err
			}))
	})
	startRelay(t, &outbox.Relay{Pool: pool, JS: js})

	effects := func() int {
		var n int
		require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM effect`).Scan(&n))
		return n
	}

	// Antes da queda: o caminho normal funciona.
	write(t, pool, reg, msgType, 1)
	require.Eventually(t, func() bool { return effects() == 1 }, 10*time.Second, 50*time.Millisecond)

	// Derruba o broker.
	testenv.Docker(t, "stop", container)
	t.Cleanup(func() { testenv.Docker(t, "start", container) })
	require.Eventually(t, func() bool { return !nc.IsConnected() }, 15*time.Second, 50*time.Millisecond)

	const during = 20
	write(t, pool, reg, msgType, during)
	time.Sleep(3 * time.Second) // várias tentativas do publicador, todas sem broker
	assert.Equal(t, during, pendingCount(t, pool), "com o broker fora, tudo fica guardado na outbox")
	assert.Equal(t, 1, effects())

	// O broker volta. Ninguém reinicia nada.
	testenv.Docker(t, "start", container)
	require.Eventually(t, func() bool { return pendingCount(t, pool) == 0 },
		30*time.Second, 100*time.Millisecond, "a outbox deveria drenar sozinha")
	require.Eventually(t, func() bool { return effects() == 1+during },
		30*time.Second, 100*time.Millisecond, "o consumidor deveria voltar a consumir sozinho")

	mu.Lock()
	t.Logf("entregas ao consumidor: %d para %d mensagens", deliveries, 1+during)
	mu.Unlock()
}
