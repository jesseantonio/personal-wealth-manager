// Package inbox garante que cada mensagem tem efeito uma única vez por
// consumidor, mesmo que o NATS a entregue várias vezes. O messageId é gravado
// na tabela inbox na mesma transação do efeito (requisito R1).
package inbox

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/natsx"
)

// Process roda fn numa transação, no máximo uma vez por (messageID, consumer).
//
// Se a mensagem já foi processada, fn não roda e processed volta false. Se fn
// devolve erro, a transação inteira é desfeita, inclusive o registro na
// inbox, e a mensagem pode ser processada numa nova entrega.
//
// Duas entregas simultâneas da mesma mensagem não rodam fn duas vezes: a
// segunda espera a primeira terminar, na chave primária da inbox.
//
// Uma falha do banco volta marcada com natsx.Transient: não é culpa da
// mensagem. Isso vale para os passos que são só do banco (abrir a transação,
// gravar na inbox, fazer o commit) e para um erro de fn em que a conexão desta
// transação caiu.
//
// Um erro de rede de fn com a conexão do banco inteira é de outra dependência:
// uma chamada HTTP que fn fez, por exemplo. Esse erro volta como veio, e quem
// decide se é passageiro é o próprio handler.
func Process(
	ctx context.Context,
	pool *pgxpool.Pool,
	consumer string,
	messageID uuid.UUID,
	fn func(ctx context.Context, tx pgx.Tx) error,
) (processed bool, err error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, natsx.Transient(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	tag, err := tx.Exec(ctx,
		`INSERT INTO inbox (message_id, consumer) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		messageID, consumer)
	if err != nil {
		return false, databaseError(err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}

	if err := fn(ctx, tx); err != nil {
		// Prazo esgotado ou cancelamento também fecham a conexão, mas aí foi
		// o handler que demorou: conta como tentativa da mensagem.
		if tx.Conn().IsClosed() && !isContextError(err) {
			return false, natsx.Transient(err)
		}
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, databaseError(err)
	}
	return true, nil
}

// databaseError marca como passageiro o erro de um passo que é só do banco,
// quando ele é de conexão.
func databaseError(err error) error {
	if isConnectionError(err) {
		return natsx.Transient(err)
	}
	return err
}

func isContextError(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

// Message é a mensagem entregue a um handler: o envelope já validado e os
// dados da entrega.
type Message struct {
	envelope.Envelope

	// Attempt é o número desta entrega: 1 na primeira.
	Attempt int
	// LastAttempt diz que esta é a última tentativa: se o handler devolver
	// erro, a mensagem vai para a DLQ. É a hora de registrar a desistência
	// (publicar order.failed, por exemplo) em vez de devolver erro.
	LastAttempt bool
}

// HandlerFunc aplica o efeito de uma mensagem dentro da transação tx. Para
// publicar outra mensagem, use outbox.Write com a mesma tx.
type HandlerFunc func(ctx context.Context, tx pgx.Tx, msg Message) error

// PrepareFunc faz, antes da transação, o trabalho lento de um handler: a
// chamada a outra dependência (a corretora, o S3). Devolve a função que
// aplica o resultado no banco.
//
// Assim nenhuma conexão do banco fica presa enquanto a dependência responde.
//
// O trabalho precisa ser seguro para repetir: se a tentativa falhar depois
// dele, a nova entrega o faz de novo. Ele só não roda de novo para a mensagem
// que já foi processada até o fim (veja HandlePrepared).
type PrepareFunc func(ctx context.Context, msg Message) (HandlerFunc, error)

// Handle adapta fn para natsx.Consume, no padrão de consumo do projeto:
//
//  1. valida o envelope e o payload contra os schemas;
//  2. grava o messageId na inbox e roda fn, tudo numa transação;
//  3. devolve nil só depois do commit, e é aí que o natsx confirma (Ack).
//
// Mensagem inválida ou erro em fn viram erro: o natsx tenta de novo e, na
// última tentativa, manda a mensagem para a DLQ.
//
// A exceção é o banco fora do ar. Nesse caso o erro volta marcado com
// natsx.Transient, e o natsx segura a mensagem até o banco voltar, sem gastar
// tentativas. Sem isso, uma queda do banco de um minuto mandaria mensagens
// boas para a DLQ.
func Handle(pool *pgxpool.Pool, reg *envelope.Registry, log *slog.Logger, fn HandlerFunc) natsx.Handler {
	return handle(pool, reg, log, func(ctx context.Context, consumer string, msg Message) (bool, error) {
		return Process(ctx, pool, consumer, msg.MessageID,
			func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, tx, msg) })
	})
}

// HandlePrepared é como Handle, para um handler em dois passos: prepare roda
// fora da transação, e a função que ele devolve roda dentro dela.
//
// Antes de prepare, a inbox é consultada: para uma mensagem já processada,
// prepare nem roda. Sem isso, a reentrega de um comando já encerrado (o Ack se
// perdeu depois do commit, por exemplo) chamaria a corretora de novo. Se o
// resultado da primeira vez foi "desisti", essa chamada executaria uma ordem
// que ninguém mais espera, e o resultado seria descartado como repetição.
//
// A consulta não substitui o registro na transação, que continua sendo a
// garantia: duas entregas simultâneas da mesma mensagem passam as duas por
// aqui, e só uma grava o efeito.
func HandlePrepared(pool *pgxpool.Pool, reg *envelope.Registry, log *slog.Logger, prepare PrepareFunc) natsx.Handler {
	return handle(pool, reg, log, func(ctx context.Context, consumer string, msg Message) (bool, error) {
		done, err := Processed(ctx, pool, consumer, msg.MessageID)
		if err != nil {
			return false, databaseError(err)
		}
		if done {
			return false, nil
		}
		fn, err := prepare(ctx, msg)
		if err != nil {
			return false, err
		}
		return Process(ctx, pool, consumer, msg.MessageID,
			func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, tx, msg) })
	})
}

// Processed diz se a mensagem já foi processada por este consumidor.
func Processed(ctx context.Context, pool *pgxpool.Pool, consumer string, messageID uuid.UUID) (bool, error) {
	var done bool
	err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM inbox WHERE message_id = $1 AND consumer = $2)`,
		messageID, consumer).Scan(&done)
	return done, err
}

// handle é o que Handle e HandlePrepared têm em comum: validar a mensagem,
// registrar o resultado no log e classificar o erro. run processa a mensagem
// e diz se ela foi processada agora (true) ou se era repetida (false).
func handle(
	pool *pgxpool.Pool, reg *envelope.Registry, log *slog.Logger,
	run func(ctx context.Context, consumer string, msg Message) (bool, error),
) natsx.Handler {
	return func(ctx context.Context, d natsx.Delivery) error {
		env, err := reg.Parse(d.Data)
		if err != nil {
			return err
		}
		msg := Message{Envelope: env, Attempt: d.Attempt, LastAttempt: d.LastAttempt}
		// Toda mensagem deixa uma linha com o correlationId, dê certo ou não: é
		// por ela que se segue uma ordem pelos logs de todos os serviços.
		log := log.With(env.LogAttrs()...).With("consumer", d.Consumer, "type", env.Type, "attempt", d.Attempt)

		processed, err := run(ctx, d.Consumer, msg)
		if err != nil {
			// O natsx decide o que vem depois (nova tentativa, espera ou DLQ)
			// e registra isso. Esta linha liga a falha à ordem.
			log.Warn("inbox: o processamento falhou", "error", err)
			// Já classificado, por Process ou pelo próprio handler.
			if errors.Is(err, natsx.ErrTransient) {
				return err
			}
			if isPostgresConnectionError(err) || databaseDown(ctx, pool) {
				return natsx.Transient(err)
			}
			return err
		}
		outcome := "mensagem processada"
		if !processed {
			outcome = "mensagem repetida ignorada"
		}
		log.Info("inbox: " + outcome)
		return nil
	}
}

// isConnectionError diz se o erro de uma operação do banco é de conexão, e
// não da consulta ou dos dados: a conexão caiu, ou o banco está subindo ou
// sendo desligado.
//
// Só vale para erros que vieram do banco. Um erro de rede qualquer também
// passa aqui, e pode ser de outra dependência: para o erro de um handler, use
// isPostgresConnectionError.
func isConnectionError(err error) bool {
	// Prazo esgotado ou cancelamento não é queda do banco: é o handler que
	// demorou, e isso conta como tentativa da mensagem.
	if isContextError(err) {
		return false
	}
	if isPostgresConnectionError(err) {
		return true
	}
	var opErr *net.OpError
	return errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) || errors.As(err, &opErr)
}

// isPostgresConnectionError reconhece só os erros que são do Postgres sem
// dúvida: a conexão não abriu, ou o servidor avisou que está saindo ou subindo.
func isPostgresConnectionError(err error) bool {
	if isContextError(err) {
		return false
	}
	var connectErr *pgconn.ConnectError
	if errors.As(err, &connectErr) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		// Classe 08: exceção de conexão. 57P01 a 57P03: o servidor está sendo
		// desligado ou ainda não aceita conexões.
		return strings.HasPrefix(pgErr.Code, "08") || strings.HasPrefix(pgErr.Code, "57P0")
	}
	return false
}

// databaseDown é a reserva: o erro não parece de conexão, mas o banco não
// responde. O contexto é novo de propósito: se a falha foi o prazo do
// handler, o banco pode estar bem, e aí a culpa é da mensagem.
func databaseDown(ctx context.Context, pool *pgxpool.Pool) bool {
	pingCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	return pool.Ping(pingCtx) != nil
}

// DefaultRetention é por quanto tempo a inbox lembra de uma mensagem. É o
// mesmo tempo que os streams guardam as mensagens: enquanto uma mensagem
// puder ser reentregue, a inbox ainda sabe que ela já foi processada.
const DefaultRetention = 7 * 24 * time.Hour

// RunJanitor apaga os registros mais antigos que retention, ao iniciar e
// depois de hora em hora, para a tabela não crescer para sempre. Roda até ctx
// ser cancelado.
func RunJanitor(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger, retention time.Duration) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if n, err := Purge(ctx, pool, retention); err != nil {
			if ctx.Err() == nil {
				log.Warn("inbox: limpeza falhou", "error", err)
			}
		} else if n > 0 {
			log.Info("inbox: registros antigos removidos", "rows", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Purge apaga os registros mais antigos que retention e devolve quantos eram.
func Purge(ctx context.Context, pool *pgxpool.Pool, retention time.Duration) (int64, error) {
	tag, err := pool.Exec(ctx,
		`DELETE FROM inbox WHERE processed_at < now() - $1::interval`, retention)
	return tag.RowsAffected(), err
}
