//go:build integration

package outbox_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/outbox"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/testenv"
)

// Uma mensagem que o broker recusa não trava as que vêm depois: só ela
// espera, com o motivo registrado.
func TestRejectedMessageDoesNotBlockTheOthers(t *testing.T) {
	pool := testenv.Postgres(t)
	nc, js := testenv.NATS(t)
	reg, msgType, subject := testenv.MessageType(t, js, envelope.KindEvent)

	sub, err := nc.SubscribeSync(subject)
	require.NoError(t, err)

	// Primeira da fila: um assunto que nenhum stream recebe. Com o broker no
	// ar, a publicação é recusada toda vez.
	rejected := uuid.Must(uuid.NewV7())
	_, err = pool.Exec(t.Context(), `
		INSERT INTO outbox (id, subject, envelope, created_at)
		VALUES ($1, $2, '{}', now() - interval '1 minute')`,
		rejected, "semstream."+testenv.Letters(8))
	require.NoError(t, err)

	startRelay(t, &outbox.Relay{Pool: pool, JS: js, PublishTimeout: time.Second})

	good := write(t, pool, reg, msgType, 3)
	for _, id := range good {
		assert.Equal(t, id, receive(t, sub, 10*time.Second))
	}

	// As mensagens boas chegam antes do commit do lote; a marcação da linha
	// recusada só aparece depois dele.
	var attempts int
	var lastError *string
	var published *time.Time
	require.Eventually(t, func() bool {
		err := pool.QueryRow(t.Context(),
			`SELECT attempts, last_error, published_at FROM outbox WHERE id = $1`, rejected).
			Scan(&attempts, &lastError, &published)
		return err == nil && attempts > 0
	}, 5*time.Second, 20*time.Millisecond, "a recusa deveria ficar registrada na linha")
	assert.NotNil(t, lastError, "o motivo da recusa fica registrado")
	assert.Nil(t, published)
	assert.Equal(t, 1, pendingCount(t, pool), "só a mensagem recusada continua pendente")
}

func TestPurgeRemovesOnlyOldPublishedRows(t *testing.T) {
	pool := testenv.Postgres(t)

	_, err := pool.Exec(t.Context(), `
		INSERT INTO outbox (id, subject, envelope, created_at, published_at) VALUES
		  ($1, 'evt.x', '{}', now() - interval '9 days', now() - interval '8 days'),  -- publicada, antiga
		  ($2, 'evt.x', '{}', now() - interval '1 day',  now() - interval '1 day'),   -- publicada, recente
		  ($3, 'evt.x', '{}', now() - interval '9 days', NULL)                        -- antiga, nunca publicada`,
		uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()))
	require.NoError(t, err)

	removed, err := outbox.Purge(t.Context(), pool, 7*24*time.Hour)
	require.NoError(t, err)
	assert.EqualValues(t, 1, removed)
	assert.Equal(t, 1, pendingCount(t, pool), "o que não foi publicado nunca é apagado")
}
