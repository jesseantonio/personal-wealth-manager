//go:build integration

package inbox_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/inbox"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/natsx"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/testenv"
)

func setup(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testenv.Postgres(t)
	_, err := pool.Exec(t.Context(), `CREATE TABLE effect (id bigserial PRIMARY KEY, message_id uuid NOT NULL)`)
	require.NoError(t, err)
	return pool
}

func count(t *testing.T, pool *pgxpool.Pool, table string) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT count(*) FROM `+pgx.Identifier{table}.Sanitize()).Scan(&n))
	return n
}

func applyEffect(id uuid.UUID) func(context.Context, pgx.Tx) error {
	return func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO effect (message_id) VALUES ($1)`, id)
		return err
	}
}

func TestProcessAppliesTheEffectOnce(t *testing.T) {
	pool := setup(t)
	id := uuid.Must(uuid.NewV7())

	processed, err := inbox.Process(t.Context(), pool, "consumer-a", id, applyEffect(id))
	require.NoError(t, err)
	assert.True(t, processed)

	for range 4 {
		processed, err = inbox.Process(t.Context(), pool, "consumer-a", id, applyEffect(id))
		require.NoError(t, err)
		assert.False(t, processed, "a repetição não processa de novo")
	}
	assert.Equal(t, 1, count(t, pool, "effect"))
}

// Cada consumidor tem a própria marcação: o mesmo evento vale para vários.
func TestProcessIsPerConsumer(t *testing.T) {
	pool := setup(t)
	id := uuid.Must(uuid.NewV7())

	for _, consumer := range []string{"core", "analytics", "notification"} {
		processed, err := inbox.Process(t.Context(), pool, consumer, id, applyEffect(id))
		require.NoError(t, err)
		assert.True(t, processed, consumer)
	}
	assert.Equal(t, 3, count(t, pool, "effect"))
}

// R1: o registro na inbox e o efeito estão na mesma transação.
func TestProcessRollsBackEffectAndInboxOnError(t *testing.T) {
	pool := setup(t)
	id := uuid.Must(uuid.NewV7())
	boom := errors.New("falha depois de gravar")

	processed, err := inbox.Process(t.Context(), pool, "consumer-a", id,
		func(ctx context.Context, tx pgx.Tx) error {
			if err := applyEffect(id)(ctx, tx); err != nil {
				return err
			}
			return boom
		})
	require.ErrorIs(t, err, boom)
	assert.False(t, processed)
	assert.Zero(t, count(t, pool, "effect"), "o efeito foi desfeito")
	assert.Zero(t, count(t, pool, "inbox"), "o registro na inbox também")

	// A nova entrega processa normalmente.
	processed, err = inbox.Process(t.Context(), pool, "consumer-a", id, applyEffect(id))
	require.NoError(t, err)
	assert.True(t, processed)
	assert.Equal(t, 1, count(t, pool, "effect"))
}

// Entregas simultâneas da mesma mensagem (duas réplicas) têm um efeito só.
func TestProcessConcurrentDeliveriesApplyOnce(t *testing.T) {
	pool := setup(t)
	id := uuid.Must(uuid.NewV7())

	var wg sync.WaitGroup
	var processedCount atomic.Int32
	for range 4 {
		wg.Go(func() {
			processed, err := inbox.Process(context.Background(), pool, "consumer-a", id,
				func(ctx context.Context, tx pgx.Tx) error {
					time.Sleep(50 * time.Millisecond) // as outras entregas chegam enquanto esta roda
					return applyEffect(id)(ctx, tx)
				})
			assert.NoError(t, err)
			if processed {
				processedCount.Add(1)
			}
		})
	}
	wg.Wait()

	assert.EqualValues(t, 1, processedCount.Load())
	assert.Equal(t, 1, count(t, pool, "effect"))
}

func TestPurgeRemovesOnlyOldRecords(t *testing.T) {
	pool := setup(t)
	oldID, newID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	_, err := pool.Exec(t.Context(), `
		INSERT INTO inbox (message_id, consumer, processed_at)
		VALUES ($1, 'c', now() - interval '8 days'), ($2, 'c', now())`, oldID, newID)
	require.NoError(t, err)

	removed, err := inbox.Purge(t.Context(), pool, inbox.DefaultRetention)
	require.NoError(t, err)
	assert.EqualValues(t, 1, removed)
	assert.Equal(t, 1, count(t, pool, "inbox"))
}

// F3: a mesma mensagem publicada 5 vezes tem um único efeito.
func TestSameMessageDeliveredFiveTimesHasOneEffect(t *testing.T) {
	pool := setup(t)
	_, js := testenv.NATS(t)
	reg, msgType, subject := testenv.MessageType(t, js, envelope.KindEvent)

	var deliveries atomic.Int32
	cfg := testenv.Consumer(t, js, "EVT", subject)
	handle := inbox.Handle(pool, reg, testenv.Logger(t),
		func(ctx context.Context, tx pgx.Tx, env inbox.Message) error {
			return applyEffect(env.MessageID)(ctx, tx)
		})
	testenv.Run(t, func(ctx context.Context) {
		_ = natsx.Consume(ctx, js, cfg, func(ctx context.Context, d natsx.Delivery) error {
			defer deliveries.Add(1)
			return handle(ctx, d)
		})
	})

	env, err := reg.New(msgType, 1, "corr-1", testenv.Payload{N: 1})
	require.NoError(t, err)
	raw, err := json.Marshal(env)
	require.NoError(t, err)

	// Sem Nats-Msg-Id, para o JetStream guardar as 5 cópias: quem precisa
	// barrar a repetição aqui é a inbox.
	for range 5 {
		_, err := js.Publish(t.Context(), subject, raw)
		require.NoError(t, err)
	}

	require.Eventually(t, func() bool { return deliveries.Load() == 5 }, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, 1, count(t, pool, "effect"), "5 entregas, 1 efeito")
	assert.Equal(t, 1, count(t, pool, "inbox"))
}

// Se o handler falha depois de gravar, tudo é desfeito e a mensagem volta.
func TestFailedHandlerIsRolledBackAndRedelivered(t *testing.T) {
	pool := setup(t)
	_, js := testenv.NATS(t)
	reg, msgType, subject := testenv.MessageType(t, js, envelope.KindCommand)

	var attempts atomic.Int32
	cfg := testenv.Consumer(t, js, "CMD", subject)
	testenv.Run(t, func(ctx context.Context) {
		_ = natsx.Consume(ctx, js, cfg, inbox.Handle(pool, reg, testenv.Logger(t),
			func(ctx context.Context, tx pgx.Tx, env inbox.Message) error {
				if err := applyEffect(env.MessageID)(ctx, tx); err != nil {
					return err
				}
				if attempts.Add(1) == 1 {
					return errors.New("falha na primeira tentativa, depois de gravar")
				}
				return nil
			}))
	})

	env, err := reg.New(msgType, 1, "corr-1", testenv.Payload{N: 1})
	require.NoError(t, err)
	raw, err := json.Marshal(env)
	require.NoError(t, err)
	_, err = js.Publish(t.Context(), subject, raw)
	require.NoError(t, err)

	require.Eventually(t, func() bool { return count(t, pool, "inbox") == 1 }, 10*time.Second, 20*time.Millisecond)
	assert.EqualValues(t, 2, attempts.Load(), "uma falha e uma nova entrega")
	assert.Equal(t, 1, count(t, pool, "effect"), "o efeito da tentativa que falhou foi desfeito")
}

// Um handler que chama outra dependência (a corretora, por HTTP) pode falhar
// com erro de rede. Com o banco no ar, isso é uma tentativa que falhou, e não
// uma queda de infraestrutura: se fosse tratado como passageiro, a mensagem
// ficaria retida para sempre, sem gastar tentativas e sem chegar à DLQ.
func TestNetworkErrorFromHandlerCountsAsAnAttempt(t *testing.T) {
	pool := setup(t)
	_, js := testenv.NATS(t)
	reg, msgType, _ := testenv.MessageType(t, js, envelope.KindCommand)
	env, err := reg.New(msgType, 1, "corr-1", testenv.Payload{N: 1})
	require.NoError(t, err)
	raw, err := json.Marshal(env)
	require.NoError(t, err)

	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	handler := inbox.Handle(pool, reg, testenv.Logger(t),
		func(context.Context, pgx.Tx, inbox.Message) error {
			return fmt.Errorf("chamando a corretora: %w", refused)
		})

	err = handler(t.Context(), natsx.Delivery{Data: raw, Consumer: "test", Attempt: 1})
	require.ErrorIs(t, err, refused)
	assert.NotErrorIs(t, err, natsx.ErrTransient)
	assert.Equal(t, 0, count(t, pool, "inbox"), "a transação foi desfeita")
}

// O handler pode marcar como passageira a falha de uma dependência do próprio
// serviço (o S3 das notas). A marca chega ao consumidor como veio.
func TestTransientErrorFromHandlerIsKept(t *testing.T) {
	pool := setup(t)
	_, js := testenv.NATS(t)
	reg, msgType, _ := testenv.MessageType(t, js, envelope.KindCommand)
	env, err := reg.New(msgType, 1, "corr-1", testenv.Payload{N: 1})
	require.NoError(t, err)
	raw, err := json.Marshal(env)
	require.NoError(t, err)

	handler := inbox.Handle(pool, reg, testenv.Logger(t),
		func(context.Context, pgx.Tx, inbox.Message) error {
			return natsx.Transient(errors.New("S3 fora do ar"))
		})

	err = handler(t.Context(), natsx.Delivery{Data: raw, Consumer: "test", Attempt: 1})
	require.ErrorIs(t, err, natsx.ErrTransient)
	assert.Equal(t, 1, strings.Count(err.Error(), natsx.ErrTransient.Error()), "marcado uma vez só")
}

// Um handler em dois passos chama outra dependência antes da transação. Para
// uma mensagem já processada, essa chamada não pode acontecer de novo: se o
// resultado da primeira vez foi "desisti da ordem", repetir a chamada
// executaria na corretora uma ordem que ninguém mais espera.
func TestPreparedWorkDoesNotRunForAProcessedMessage(t *testing.T) {
	pool := setup(t)
	_, js := testenv.NATS(t)
	reg, msgType, _ := testenv.MessageType(t, js, envelope.KindCommand)
	env, err := reg.New(msgType, 1, "corr-1", testenv.Payload{N: 1})
	require.NoError(t, err)
	raw, err := json.Marshal(env)
	require.NoError(t, err)

	var calls atomic.Int32
	handler := inbox.HandlePrepared(pool, reg, testenv.Logger(t),
		func(context.Context, inbox.Message) (inbox.HandlerFunc, error) {
			calls.Add(1) // a chamada à dependência externa
			return func(ctx context.Context, tx pgx.Tx, msg inbox.Message) error {
				return applyEffect(msg.MessageID)(ctx, tx)
			}, nil
		})

	for attempt := 1; attempt <= 3; attempt++ {
		require.NoError(t, handler(t.Context(), natsx.Delivery{Data: raw, Consumer: "test", Attempt: attempt}))
	}
	assert.EqualValues(t, 1, calls.Load(), "a dependência foi chamada uma vez só")
	assert.Equal(t, 1, count(t, pool, "effect"))
}

// Se a tentativa falha depois da chamada externa, nada fica registrado, e a
// nova entrega faz a chamada de novo.
func TestPreparedWorkRunsAgainAfterAFailedAttempt(t *testing.T) {
	pool := setup(t)
	_, js := testenv.NATS(t)
	reg, msgType, _ := testenv.MessageType(t, js, envelope.KindCommand)
	env, err := reg.New(msgType, 1, "corr-1", testenv.Payload{N: 1})
	require.NoError(t, err)
	raw, err := json.Marshal(env)
	require.NoError(t, err)

	var calls atomic.Int32
	boom := errors.New("a corretora não respondeu")
	handler := inbox.HandlePrepared(pool, reg, testenv.Logger(t),
		func(context.Context, inbox.Message) (inbox.HandlerFunc, error) {
			if calls.Add(1) == 1 {
				return nil, boom
			}
			return func(ctx context.Context, tx pgx.Tx, msg inbox.Message) error {
				return applyEffect(msg.MessageID)(ctx, tx)
			}, nil
		})

	require.ErrorIs(t, handler(t.Context(), natsx.Delivery{Data: raw, Consumer: "test", Attempt: 1}), boom)
	assert.Zero(t, count(t, pool, "inbox"))
	require.NoError(t, handler(t.Context(), natsx.Delivery{Data: raw, Consumer: "test", Attempt: 2}))
	assert.EqualValues(t, 2, calls.Load())
	assert.Equal(t, 1, count(t, pool, "effect"))
}

// F4: um payload que não valida no schema é tentado e vai para a DLQ, sem
// tocar no banco.
func TestInvalidPayloadGoesToDLQ(t *testing.T) {
	pool := setup(t)
	_, js := testenv.NATS(t)
	reg, msgType, subject := testenv.MessageType(t, js, envelope.KindEvent)

	cfg := testenv.Consumer(t, js, "EVT", subject)
	testenv.Run(t, func(ctx context.Context) {
		_ = natsx.Consume(ctx, js, cfg, inbox.Handle(pool, reg, testenv.Logger(t),
			func(ctx context.Context, tx pgx.Tx, env inbox.Message) error {
				return applyEffect(env.MessageID)(ctx, tx)
			}))
	})

	good, err := reg.New(msgType, 1, "corr-1", testenv.Payload{N: 1})
	require.NoError(t, err)
	goodRaw, err := json.Marshal(good)
	require.NoError(t, err)

	// Mesmo envelope, com o payload fora do schema ("n" como texto).
	poison := []byte(`{"messageId":"0193a1c4-7e2b-7c41-9f0a-3b5d2e8c1f77","correlationId":"corr-1","type":"` +
		msgType + `","version":1,"occurredAt":"2026-11-13T12:00:00Z","payload":{"n":"um"}}`)

	_, err = js.Publish(t.Context(), subject, poison)
	require.NoError(t, err)
	_, err = js.Publish(t.Context(), subject, goodRaw)
	require.NoError(t, err)

	dlq, err := js.OrderedConsumer(t.Context(), "DLQ", jetstream.OrderedConsumerConfig{
		FilterSubjects: []string{natsx.DLQSubject(subject)},
	})
	require.NoError(t, err)
	dead, err := dlq.Next(jetstream.FetchMaxWait(10 * time.Second))
	require.NoError(t, err, "a mensagem inválida deveria chegar à DLQ")

	assert.JSONEq(t, string(poison), string(dead.Data()))
	assert.Equal(t, "5", dead.Headers().Get(natsx.HeaderDLQAttempts))
	assert.Contains(t, dead.Headers().Get(natsx.HeaderDLQReason), "invalid message")

	require.Eventually(t, func() bool { return count(t, pool, "effect") == 1 }, 10*time.Second, 20*time.Millisecond,
		"a mensagem válida segue normalmente")
	assert.Equal(t, 1, count(t, pool, "inbox"), "a inválida não deixa rastro no banco")
}
