//go:build integration

// Package testenv prepara os testes de integração, que rodam contra o
// Postgres e o NATS de verdade do compose (scripts/test-integration.sh).
//
// Cada teste ganha um schema próprio no banco e tipos de mensagem com
// assuntos próprios, então os testes não interferem entre si nem com os
// serviços em execução.
package testenv

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/contracts"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/db"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/natsx"
)

const hint = " (rode os testes com scripts/test-integration.sh)"

func env(t *testing.T, key string) string {
	t.Helper()
	value := os.Getenv(key)
	if value == "" {
		t.Fatalf("defina %s%s", key, hint)
	}
	return value
}

// Logger devolve um logger que escreve no log do teste.
func Logger(t *testing.T) *slog.Logger {
	return slog.New(slog.NewTextHandler(testWriter{t}, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Log(string(p[:max(len(p)-1, 0)]))
	return len(p), nil
}

// Postgres devolve um pool num schema novo, já com outbox e inbox. O schema é
// apagado no fim do teste.
func Postgres(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := env(t, "PWM_TEST_PG_DSN")
	ctx := context.Background()
	schema := "t_" + Letters(12)

	admin, err := pgx.Connect(ctx, dsn)
	require.NoError(t, err, "sem conexão com o Postgres de teste"+hint)
	_, err = admin.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize())
	require.NoError(t, err)
	require.NoError(t, admin.Close(ctx))

	pool, err := db.OpenDSN(ctx, dsn, schema)
	require.NoError(t, err)
	require.NoError(t, db.MigrateBase(ctx, pool))

	t.Cleanup(func() {
		pool.Close()
		// Conexão nova: o teste pode ter reiniciado o banco.
		admin, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Logf("não foi possível apagar o schema %s: %v", schema, err)
			return
		}
		_, _ = admin.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE")
		_ = admin.Close(ctx)
	})
	return pool
}

// NATS devolve uma conexão própria do teste, com as mesmas opções dos serviços.
func NATS(t *testing.T) (*nats.Conn, jetstream.JetStream) {
	t.Helper()
	nc, js, err := natsx.Connect(env(t, "PWM_TEST_NATS_URL"), t.Name(), Logger(t))
	require.NoError(t, err)
	require.Eventually(t, nc.IsConnected, 10*time.Second, 50*time.Millisecond,
		"sem conexão com o NATS de teste"+hint)
	t.Cleanup(nc.Close)
	return nc, js
}

// MessageType registra um tipo de mensagem só deste teste, cujo payload é
// {"n": <inteiro>}. Devolve o registro, o tipo e o assunto ("cmd.test.<x>" ou
// "evt.test.<x>"). As mensagens do assunto são apagadas no fim do teste.
func MessageType(t *testing.T, js jetstream.JetStream, kind envelope.Kind) (*envelope.Registry, string, string) {
	t.Helper()
	msgType := "test." + Letters(12)
	envelopeSchema, err := contracts.Schemas.ReadFile("envelope.schema.json")
	require.NoError(t, err)

	schema := fmt.Sprintf(`{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"title": "TestMessage",
		"x-kind": %q,
		"type": "object",
		"additionalProperties": false,
		"required": ["n"],
		"properties": {"n": {"type": "integer"}}
	}`, kind)

	reg, err := envelope.LoadRegistry(fstest.MapFS{
		"envelope.schema.json":                    {Data: envelopeSchema},
		"messages/" + msgType + ".v1.schema.json": {Data: []byte(schema)},
	})
	require.NoError(t, err)
	subject, err := reg.Subject(msgType)
	require.NoError(t, err)

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for stream, subj := range map[string]string{
			StreamFor(kind): subject,
			"DLQ":           natsx.DLQSubject(subject),
		} {
			if s, err := js.Stream(ctx, stream); err == nil {
				_ = s.Purge(ctx, jetstream.WithPurgeSubject(subj))
			}
		}
	})
	return reg, msgType, subject
}

// StreamFor devolve o stream de um tipo: CMD para comandos, EVT para eventos.
func StreamFor(kind envelope.Kind) string {
	if kind == envelope.KindCommand {
		return "CMD"
	}
	return "EVT"
}

// Payload é o payload dos tipos criados por MessageType.
type Payload struct {
	N int `json:"n"`
}

// Consumer devolve a configuração de um consumidor só deste teste, com
// esperas curtas. O consumidor é apagado no fim do teste.
func Consumer(t *testing.T, js jetstream.JetStream, stream, subject string) natsx.ConsumerConfig {
	t.Helper()
	name := "test-" + Letters(12)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = js.DeleteConsumer(ctx, stream, name)
	})
	return natsx.ConsumerConfig{
		Stream:  stream,
		Name:    name,
		Subject: subject,
		AckWait: 2 * time.Second,
		Backoff: []time.Duration{20 * time.Millisecond},
		Log:     Logger(t),
	}
}

// Run roda fn em segundo plano até o fim do teste e espera ela terminar.
func Run(t *testing.T, fn func(ctx context.Context)) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Error("a rotina em segundo plano não terminou")
		}
	})
}

// BrokerContainer devolve o nome do contêiner do NATS, para os testes que
// derrubam o broker. O teste é pulado se a variável não estiver definida.
func BrokerContainer(t *testing.T) string {
	t.Helper()
	name := os.Getenv("PWM_TEST_NATS_CONTAINER")
	if name == "" {
		t.Skip("defina PWM_TEST_NATS_CONTAINER para rodar o teste de queda do broker" + hint)
	}
	return name
}

// PostgresContainer devolve o nome do contêiner do Postgres, para os testes
// que derrubam o banco. O teste é pulado se a variável não estiver definida.
func PostgresContainer(t *testing.T) string {
	t.Helper()
	name := os.Getenv("PWM_TEST_PG_CONTAINER")
	if name == "" {
		t.Skip("defina PWM_TEST_PG_CONTAINER para rodar o teste de queda do banco" + hint)
	}
	return name
}

// Docker roda "docker <args>" e falha o teste se o comando falhar.
func Docker(t *testing.T, args ...string) {
	t.Helper()
	// context.Background: a função também roda em t.Cleanup, depois de o
	// contexto do teste já ter sido cancelado.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	require.NoError(t, err, "docker %v: %s", args, out)
}

// Letters devolve n letras minúsculas aleatórias.
func Letters(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	for i, b := range buf {
		buf[i] = 'a' + b%26
	}
	return string(buf)
}
