//go:build integration

package natsx_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/natsx"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/testenv"
)

func publish(t *testing.T, js jetstream.JetStream, subject string, data []byte) {
	t.Helper()
	_, err := js.Publish(t.Context(), subject, data)
	require.NoError(t, err)
}

// dlqMessages lê o que há na DLQ para o assunto.
func dlqMessages(t *testing.T, js jetstream.JetStream, subject string) []jetstream.Msg {
	t.Helper()
	cons, err := js.OrderedConsumer(t.Context(), "DLQ", jetstream.OrderedConsumerConfig{
		FilterSubjects: []string{natsx.DLQSubject(subject)},
	})
	require.NoError(t, err)
	batch, err := cons.FetchNoWait(100)
	require.NoError(t, err)
	var out []jetstream.Msg
	for msg := range batch.Messages() {
		out = append(out, msg)
	}
	return out
}

// F4: a mensagem que sempre falha é tentada MaxAttempts vezes, vai para a
// DLQ, e as outras mensagens seguem normalmente.
func TestFailingMessageGoesToDLQAfterMaxAttempts(t *testing.T) {
	_, js := testenv.NATS(t)
	_, _, subject := testenv.MessageType(t, js, envelope.KindEvent)
	cfg := testenv.Consumer(t, js, "EVT", subject)

	var poisonAttempts, goodHandled atomic.Int32
	testenv.Run(t, func(ctx context.Context) {
		_ = natsx.Consume(ctx, js, cfg, func(_ context.Context, d natsx.Delivery) error {
			if string(d.Data) == "poison" {
				poisonAttempts.Add(1)
				return errors.New("não consigo processar")
			}
			goodHandled.Add(1)
			return nil
		})
	})

	publish(t, js, subject, []byte("poison"))
	publish(t, js, subject, []byte("good"))

	require.Eventually(t, func() bool { return len(dlqMessages(t, js, subject)) == 1 },
		10*time.Second, 50*time.Millisecond, "a mensagem venenosa deveria chegar à DLQ")

	assert.EqualValues(t, natsx.DefaultMaxAttempts, poisonAttempts.Load(), "tentativas antes da DLQ")
	assert.EqualValues(t, 1, goodHandled.Load(), "a mensagem boa segue normalmente")

	dead := dlqMessages(t, js, subject)[0]
	assert.Equal(t, "poison", string(dead.Data()))
	assert.Equal(t, "não consigo processar", dead.Headers().Get(natsx.HeaderDLQReason))
	assert.Equal(t, cfg.Name, dead.Headers().Get(natsx.HeaderDLQConsumer))
	assert.Equal(t, "EVT", dead.Headers().Get(natsx.HeaderDLQStream))
	assert.Equal(t, subject, dead.Headers().Get(natsx.HeaderDLQSubject))
	assert.Equal(t, "5", dead.Headers().Get(natsx.HeaderDLQAttempts))

	// Depois da DLQ a mensagem não é mais entregue.
	time.Sleep(300 * time.Millisecond)
	assert.EqualValues(t, natsx.DefaultMaxAttempts, poisonAttempts.Load())
}

// Num stream de fila de trabalho (CMD), a mensagem morta também sai da fila.
func TestDeadLetterRemovesMessageFromWorkQueue(t *testing.T) {
	_, js := testenv.NATS(t)
	_, _, subject := testenv.MessageType(t, js, envelope.KindCommand)
	cfg := testenv.Consumer(t, js, "CMD", subject)
	cfg.MaxAttempts = 2

	testenv.Run(t, func(ctx context.Context) {
		_ = natsx.Consume(ctx, js, cfg, func(context.Context, natsx.Delivery) error {
			return errors.New("falha")
		})
	})
	publish(t, js, subject, []byte("x"))

	require.Eventually(t, func() bool { return len(dlqMessages(t, js, subject)) == 1 },
		10*time.Second, 50*time.Millisecond)

	stream, err := js.Stream(t.Context(), "CMD")
	require.NoError(t, err)
	info, err := stream.Info(t.Context(), jetstream.WithSubjectFilter(subject))
	require.NoError(t, err)
	assert.Zero(t, info.State.Subjects[subject], "a mensagem não deve ficar presa na fila")
}

// Um panic no handler segue o mesmo caminho de um erro.
func TestPanicInHandlerIsRetried(t *testing.T) {
	_, js := testenv.NATS(t)
	_, _, subject := testenv.MessageType(t, js, envelope.KindEvent)
	cfg := testenv.Consumer(t, js, "EVT", subject)

	var attempts atomic.Int32
	done := make(chan struct{})
	testenv.Run(t, func(ctx context.Context) {
		_ = natsx.Consume(ctx, js, cfg, func(context.Context, natsx.Delivery) error {
			if attempts.Add(1) == 1 {
				panic("quebrou")
			}
			close(done)
			return nil
		})
	})
	publish(t, js, subject, []byte("x"))

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a mensagem não foi reentregue depois do panic")
	}
	assert.EqualValues(t, 2, attempts.Load())
}

// F2: o consumidor morre no meio do processamento, sem confirmar nem
// devolver a mensagem. Depois do AckWait, outra réplica a recebe.
func TestMessageIsRedeliveredWhenConsumerDies(t *testing.T) {
	_, js := testenv.NATS(t)
	_, _, subject := testenv.MessageType(t, js, envelope.KindCommand)
	cfg := testenv.Consumer(t, js, "CMD", subject)
	cfg.AckWait = time.Second

	// Réplica 1, numa conexão própria, que será cortada no meio do trabalho.
	dyingConn, dyingJS := testenv.NATS(t)
	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	testenv.Run(t, func(ctx context.Context) {
		_ = natsx.Consume(ctx, dyingJS, cfg, func(context.Context, natsx.Delivery) error {
			close(started)
			<-release // nunca termina a tempo
			return nil
		})
	})

	publish(t, js, subject, []byte("ordem"))
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("a réplica 1 não recebeu a mensagem")
	}
	dyingConn.Close() // "docker kill": sem Ack, sem Nak, sem renovar o prazo

	// Réplica 2, com o mesmo nome de consumidor.
	redelivered := make(chan natsx.Delivery, 1)
	testenv.Run(t, func(ctx context.Context) {
		_ = natsx.Consume(ctx, js, cfg, func(_ context.Context, d natsx.Delivery) error {
			redelivered <- d
			return nil
		})
	})

	select {
	case d := <-redelivered:
		assert.Equal(t, "ordem", string(d.Data))
		assert.Equal(t, 2, d.Attempt, "é a segunda entrega da mesma mensagem")
	case <-time.After(10 * time.Second):
		t.Fatal("a mensagem não foi reentregue à outra réplica")
	}
}

// F8: réplicas com o mesmo nome dividem as mensagens, e cada mensagem é
// processada uma vez só.
func TestReplicasShareTheWorkQueue(t *testing.T) {
	_, js := testenv.NATS(t)
	_, _, subject := testenv.MessageType(t, js, envelope.KindCommand)
	cfg := testenv.Consumer(t, js, "CMD", subject)

	const total, replicas = 30, 3
	var mu sync.Mutex
	seen := map[string]int{}
	perReplica := make([]int, replicas)

	for i := range replicas {
		_, replicaJS := testenv.NATS(t)
		testenv.Run(t, func(ctx context.Context) {
			_ = natsx.Consume(ctx, replicaJS, cfg, func(_ context.Context, d natsx.Delivery) error {
				time.Sleep(20 * time.Millisecond) // trabalho
				mu.Lock()
				defer mu.Unlock()
				seen[string(d.Data)]++
				perReplica[i]++
				return nil
			})
		})
	}

	for i := range total {
		publish(t, js, subject, []byte{byte('A' + i)})
	}

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(seen) == total
	}, 15*time.Second, 50*time.Millisecond)

	time.Sleep(200 * time.Millisecond) // daria tempo de uma duplicata aparecer
	mu.Lock()
	defer mu.Unlock()
	for id, count := range seen {
		assert.Equal(t, 1, count, "mensagem %q processada mais de uma vez", id)
	}
	for i, count := range perReplica {
		assert.Positive(t, count, "a réplica %d não recebeu nenhuma mensagem", i)
	}
	t.Logf("mensagens por réplica: %v", perReplica)
}
