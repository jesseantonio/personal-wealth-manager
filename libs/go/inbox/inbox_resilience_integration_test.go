//go:build integration

package inbox_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/inbox"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/natsx"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/testenv"
)

func effectHandler(ctx context.Context, tx pgx.Tx, env inbox.Message) error {
	return applyEffect(env.MessageID)(ctx, tx)
}

func newMessage(t *testing.T, reg *envelope.Registry, msgType string) []byte {
	t.Helper()
	env, err := reg.New(msgType, 1, "corr-1", testenv.Payload{N: 1})
	require.NoError(t, err)
	raw, err := json.Marshal(env)
	require.NoError(t, err)
	return raw
}

func dlqCount(t *testing.T, js jetstream.JetStream, subject string) uint64 {
	t.Helper()
	stream, err := js.Stream(t.Context(), "DLQ")
	require.NoError(t, err)
	info, err := stream.Info(t.Context(), jetstream.WithSubjectFilter(natsx.DLQSubject(subject)))
	require.NoError(t, err)
	return info.State.Subjects[natsx.DLQSubject(subject)]
}

// F2, no pior momento: o serviço morre depois do commit e antes do Ack. A
// mensagem volta para outra réplica, e a inbox impede o segundo efeito.
func TestCrashBetweenCommitAndAckAppliesOnce(t *testing.T) {
	pool := setup(t)
	_, js := testenv.NATS(t)
	reg, msgType, subject := testenv.MessageType(t, js, envelope.KindCommand)
	cfg := testenv.Consumer(t, js, "CMD", subject)
	cfg.AckWait = time.Second

	handle := inbox.Handle(pool, reg, testenv.Logger(t), effectHandler)

	// Réplica 1: aplica o efeito, faz o commit e "morre" antes de confirmar.
	dyingConn, dyingJS := testenv.NATS(t)
	committed := make(chan struct{})
	testenv.Run(t, func(ctx context.Context) {
		_ = natsx.Consume(ctx, dyingJS, cfg, func(ctx context.Context, d natsx.Delivery) error {
			err := handle(ctx, d)
			dyingConn.Close() // o Ack não sai
			close(committed)
			return err
		})
	})

	_, err := js.Publish(t.Context(), subject, newMessage(t, reg, msgType))
	require.NoError(t, err)
	select {
	case <-committed:
	case <-time.After(10 * time.Second):
		t.Fatal("a réplica 1 não processou a mensagem")
	}
	require.Equal(t, 1, count(t, pool, "effect"))

	// Réplica 2: recebe a mesma mensagem de novo.
	redelivered := make(chan int, 1)
	testenv.Run(t, func(ctx context.Context) {
		_ = natsx.Consume(ctx, js, cfg, func(ctx context.Context, d natsx.Delivery) error {
			err := handle(ctx, d)
			redelivered <- d.Attempt
			return err
		})
	})

	select {
	case attempt := <-redelivered:
		assert.Equal(t, 2, attempt)
	case <-time.After(10 * time.Second):
		t.Fatal("a mensagem não foi reentregue")
	}
	assert.Equal(t, 1, count(t, pool, "effect"), "um efeito só, apesar das duas entregas")
	assert.Zero(t, dlqCount(t, js, subject))
}

// Com o banco fora do ar, a mensagem fica retida e é processada quando ele
// volta. Ela não gasta tentativas e não vai para a DLQ, mesmo que a queda
// dure mais que todas as esperas somadas.
func TestDatabaseOutageHoldsMessagesInsteadOfDeadLettering(t *testing.T) {
	container := testenv.PostgresContainer(t)
	pool := setup(t)
	_, js := testenv.NATS(t)
	reg, msgType, subject := testenv.MessageType(t, js, envelope.KindEvent)
	cfg := testenv.Consumer(t, js, "EVT", subject) // esperas de 20 ms: 5 tentativas levam 0,1 s

	var mu sync.Mutex
	var attempts []int
	handle := inbox.Handle(pool, reg, testenv.Logger(t), effectHandler)
	testenv.Run(t, func(ctx context.Context) {
		_ = natsx.Consume(ctx, js, cfg, func(ctx context.Context, d natsx.Delivery) error {
			mu.Lock()
			attempts = append(attempts, d.Attempt)
			mu.Unlock()
			return handle(ctx, d)
		})
	})

	testenv.Docker(t, "stop", container)
	t.Cleanup(func() { testenv.Docker(t, "start", container) })

	_, err := js.Publish(t.Context(), subject, newMessage(t, reg, msgType))
	require.NoError(t, err)
	time.Sleep(3 * time.Second) // muito mais que as 5 tentativas levariam

	testenv.Docker(t, "start", container)

	require.Eventually(t, func() bool {
		var n int
		err := pool.QueryRow(context.Background(), `SELECT count(*) FROM effect`).Scan(&n)
		return err == nil && n == 1
	}, 60*time.Second, 200*time.Millisecond, "a mensagem deveria ser processada quando o banco voltasse")

	assert.Zero(t, dlqCount(t, js, subject), "uma queda do banco não pode mandar mensagem boa para a DLQ")
	mu.Lock()
	defer mu.Unlock()
	assert.Greater(t, len(attempts), 1, "o handler foi chamado de novo enquanto o banco estava fora")
	for _, attempt := range attempts {
		assert.Equal(t, 1, attempt, "a mensagem não deveria ter voltado ao servidor")
	}
}
