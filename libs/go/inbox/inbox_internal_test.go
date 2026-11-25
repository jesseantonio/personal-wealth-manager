package inbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
)

// Só falha de conexão com o banco segura a mensagem sem gastar tentativa.
// Todo o resto é tratado como culpa da mensagem.
func TestIsConnectionError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"não conseguiu conectar", &pgconn.ConnectError{}, true},
		{"servidor sendo desligado", &pgconn.PgError{Code: "57P01"}, true},
		{"servidor ainda subindo", &pgconn.PgError{Code: "57P03"}, true},
		{"falha de conexão", &pgconn.PgError{Code: "08006"}, true},
		{"conexão cortada no meio", fmt.Errorf("lendo resposta: %w", io.ErrUnexpectedEOF), true},
		{"conexão fechada", net.ErrClosed, true},
		{"erro de rede", &net.OpError{Op: "read", Err: errors.New("connection reset by peer")}, true},

		{"chave duplicada", &pgconn.PgError{Code: "23505"}, false},
		{"violação de CHECK", &pgconn.PgError{Code: "23514"}, false},
		{"erro de sintaxe", &pgconn.PgError{Code: "42601"}, false},
		{"erro do próprio handler", errors.New("saldo insuficiente"), false},
		{"prazo do handler esgotado", fmt.Errorf("consultando: %w", context.DeadlineExceeded), false},
		{"serviço parando", context.Canceled, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, isConnectionError(c.err))
		})
	}
}

// No erro de um handler, só o que é do Postgres sem dúvida conta como queda do
// banco. Um erro de rede qualquer pode ser de outra dependência (a corretora
// recusando a conexão, por exemplo), e aí é uma tentativa que falhou.
func TestIsPostgresConnectionError(t *testing.T) {
	assert.True(t, isPostgresConnectionError(&pgconn.ConnectError{}))
	assert.True(t, isPostgresConnectionError(fmt.Errorf("gravando: %w", &pgconn.PgError{Code: "57P01"})))

	assert.False(t, isPostgresConnectionError(&net.OpError{Op: "dial", Err: errors.New("connection refused")}))
	assert.False(t, isPostgresConnectionError(io.ErrUnexpectedEOF))
	assert.False(t, isPostgresConnectionError(&pgconn.PgError{Code: "23514"}))
	assert.False(t, isPostgresConnectionError(context.DeadlineExceeded))
}
