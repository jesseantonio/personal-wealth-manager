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

// Um handler mais lento que o AckWait não é entregue de novo: o prazo é
// renovado enquanto ele roda.
func TestSlowHandlerIsNotRedelivered(t *testing.T) {
	_, js := testenv.NATS(t)
	_, _, subject := testenv.MessageType(t, js, envelope.KindCommand)
	cfg := testenv.Consumer(t, js, "CMD", subject)
	cfg.AckWait = 600 * time.Millisecond

	var calls atomic.Int32
	finished := make(chan struct{})
	handler := func(context.Context, natsx.Delivery) error {
		if calls.Add(1) == 1 {
			time.Sleep(2 * time.Second) // mais de três vezes o AckWait
			close(finished)
		}
		return nil
	}
	// Duas réplicas: se o prazo vencesse, a outra receberia a mensagem.
	for range 2 {
		_, replicaJS := testenv.NATS(t)
		testenv.Run(t, func(ctx context.Context) { _ = natsx.Consume(ctx, replicaJS, cfg, handler) })
	}

	publish(t, js, subject, []byte("lenta"))
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("o handler não terminou")
	}
	time.Sleep(time.Second)
	assert.EqualValues(t, 1, calls.Load(), "a mensagem foi entregue de novo enquanto ainda era processada")
}

// Um handler travado, que ignora o contexto, não prende a mensagem: depois de
// ProcessTimeout o prazo deixa de ser renovado e outra réplica a recebe.
func TestHungHandlerReleasesTheMessage(t *testing.T) {
	_, js := testenv.NATS(t)
	_, _, subject := testenv.MessageType(t, js, envelope.KindCommand)
	cfg := testenv.Consumer(t, js, "CMD", subject)
	cfg.AckWait = 600 * time.Millisecond
	cfg.ProcessTimeout = 600 * time.Millisecond

	var calls atomic.Int32
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	redelivered := make(chan natsx.Delivery, 1)
	handler := func(_ context.Context, d natsx.Delivery) error {
		if calls.Add(1) == 1 {
			<-release // travado, sem olhar o contexto
			return nil
		}
		redelivered <- d
		return nil
	}
	for range 2 {
		_, replicaJS := testenv.NATS(t)
		testenv.Run(t, func(ctx context.Context) { _ = natsx.Consume(ctx, replicaJS, cfg, handler) })
	}

	publish(t, js, subject, []byte("ordem"))
	select {
	case d := <-redelivered:
		assert.Equal(t, 2, d.Attempt)
	case <-time.After(10 * time.Second):
		t.Fatal("a mensagem ficou presa ao handler travado")
	}
}

// Dependência fora do ar (erro Transient): o consumidor segura a mensagem e
// chama o handler de novo, sem gastar tentativas e sem DLQ.
func TestTransientFailureHoldsTheMessageWithoutSpendingAttempts(t *testing.T) {
	_, js := testenv.NATS(t)
	_, _, subject := testenv.MessageType(t, js, envelope.KindEvent)
	cfg := testenv.Consumer(t, js, "EVT", subject)

	const outages = 8 // mais que MaxAttempts: se gastasse tentativas, iria para a DLQ
	var mu sync.Mutex
	var attempts []int
	done := make(chan struct{})
	testenv.Run(t, func(ctx context.Context) {
		_ = natsx.Consume(ctx, js, cfg, func(_ context.Context, d natsx.Delivery) error {
			mu.Lock()
			defer mu.Unlock()
			attempts = append(attempts, d.Attempt)
			if len(attempts) <= outages {
				return natsx.Transient(errors.New("banco fora do ar"))
			}
			close(done)
			return nil
		})
	})

	publish(t, js, subject, []byte("x"))
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a mensagem não foi processada depois que a dependência voltou")
	}

	mu.Lock()
	defer mu.Unlock()
	assert.Len(t, attempts, outages+1)
	for _, attempt := range attempts {
		assert.Equal(t, 1, attempt, "a mensagem não deveria ter voltado ao servidor")
	}
	assert.Empty(t, dlqMessages(t, js, subject))
}

// Muitas entregas sem nenhuma chegar ao fim (o processo morre toda vez): a
// mensagem vai para a DLQ sem ser processada de novo.
func TestMessageThatNeverCompletesGoesToDLQUnprocessed(t *testing.T) {
	_, js := testenv.NATS(t)
	_, _, subject := testenv.MessageType(t, js, envelope.KindCommand)
	cfg := testenv.Consumer(t, js, "CMD", subject)
	cfg.MaxAttempts = 1
	cfg.AckWait = 300 * time.Millisecond

	// Um consumidor "cru", com o mesmo nome, recebe a mensagem e some sem
	// confirmar: é o que acontece quando o processo morre.
	raw, err := js.CreateOrUpdateConsumer(t.Context(), "CMD", jetstream.ConsumerConfig{
		Durable:       cfg.Name,
		FilterSubject: subject,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       cfg.AckWait,
		MaxDeliver:    -1,
	})
	require.NoError(t, err)
	publish(t, js, subject, []byte("fatal"))

	const lost = 4 // MaxAttempts (1) + margem (3)
	for i := range lost {
		msg, err := raw.Next(jetstream.FetchMaxWait(5 * time.Second))
		require.NoError(t, err, "entrega %d", i+1)
		meta, err := msg.Metadata()
		require.NoError(t, err)
		require.EqualValues(t, i+1, meta.NumDelivered)
	}

	var calls atomic.Int32
	testenv.Run(t, func(ctx context.Context) {
		_ = natsx.Consume(ctx, js, cfg, func(context.Context, natsx.Delivery) error {
			calls.Add(1)
			return nil
		})
	})

	require.Eventually(t, func() bool { return len(dlqMessages(t, js, subject)) == 1 },
		10*time.Second, 50*time.Millisecond)
	dead := dlqMessages(t, js, subject)[0]
	assert.Equal(t, "5", dead.Headers().Get(natsx.HeaderDLQAttempts))
	assert.Contains(t, dead.Headers().Get(natsx.HeaderDLQReason), "entregas esgotadas")
	assert.Zero(t, calls.Load(), "a mensagem não deveria ser processada de novo")
}

// Se o consumidor for apagado no servidor, Consume o recria sozinho.
func TestConsumerIsRecreatedAfterBeingDeleted(t *testing.T) {
	_, js := testenv.NATS(t)
	_, _, subject := testenv.MessageType(t, js, envelope.KindEvent)
	cfg := testenv.Consumer(t, js, "EVT", subject)

	received := make(chan string, 10)
	testenv.Run(t, func(ctx context.Context) {
		_ = natsx.Consume(ctx, js, cfg, func(_ context.Context, d natsx.Delivery) error {
			received <- string(d.Data)
			return nil
		})
	})

	waitFor := func(want string) {
		t.Helper()
		deadline := time.After(45 * time.Second)
		for {
			select {
			case got := <-received:
				if got == want {
					return
				}
			case <-deadline:
				t.Fatalf("a mensagem %q não foi entregue", want)
			}
		}
	}

	publish(t, js, subject, []byte("antes"))
	waitFor("antes")

	require.NoError(t, js.DeleteConsumer(t.Context(), "EVT", cfg.Name))

	publish(t, js, subject, []byte("depois"))
	waitFor("depois")
}
