// Package outbox implementa o padrão outbox: a mensagem é gravada na tabela
// outbox na mesma transação do efeito, e um publicador em segundo plano a
// envia ao NATS depois. Se o serviço ou o broker cair entre uma coisa e
// outra, a mensagem continua na tabela e sai quando tudo voltar.
package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/tracing"
)

// Write grava a mensagem na outbox dentro da transação tx. Chame na mesma
// transação que aplica o efeito: ou os dois acontecem, ou nenhum.
//
// O contexto de trace de ctx vai junto, nos cabeçalhos.
func Write(ctx context.Context, tx pgx.Tx, env envelope.Envelope) error {
	if env.Subject == "" {
		return errors.New("outbox: envelope sem subject; crie-o com envelope.Registry")
	}
	body, err := json.Marshal(env)
	if err != nil {
		return err
	}
	headers := map[string]string{}
	tracing.Inject(ctx, headers)
	headersJSON, err := json.Marshal(headers)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO outbox (id, subject, envelope, headers) VALUES ($1, $2, $3, $4)`,
		env.MessageID, env.Subject, body, headersJSON)
	return err
}

// errBrokerDown indica que nem vale tentar publicar: não há conexão com o NATS.
var errBrokerDown = errors.New("sem conexão com o NATS")

// maxRowBackoff é o teto da espera de uma linha que o broker recusa.
const maxRowBackoff = time.Minute

// Relay publica no NATS o que está pendente na outbox.
//
// Ele é acordado na hora pelo NOTIFY do Postgres (gatilho na tabela outbox) e
// também lê a tabela a cada PollInterval, como reserva. A garantia de entrega
// é a tabela: perder uma notificação só atrasa a publicação.
//
// Várias réplicas podem rodar ao mesmo tempo: FOR UPDATE SKIP LOCKED faz cada
// uma pegar linhas diferentes. A entrega é "pelo menos uma vez": o cabeçalho
// Nats-Msg-Id (o messageId) e a inbox de quem consome descartam repetições.
//
// Há dois tipos de falha ao publicar:
//   - o broker está fora do ar: nada é alterado, e tudo sai quando ele voltar;
//   - o broker recusa uma mensagem específica (grande demais, por exemplo): só
//     aquela linha espera, com intervalo crescente e o motivo em last_error.
//     As outras seguem normalmente.
type Relay struct {
	Pool *pgxpool.Pool
	JS   jetstream.JetStream
	Log  *slog.Logger

	// PollInterval é a leitura de reserva. Padrão: 1 segundo.
	PollInterval time.Duration
	// BatchSize é o máximo de mensagens por transação. Padrão: 100.
	BatchSize int
	// PublishTimeout é o prazo de cada publicação. Padrão: 5 segundos.
	PublishTimeout time.Duration
	// Retention é por quanto tempo as linhas já publicadas ficam na tabela.
	// Padrão: 7 dias.
	Retention time.Duration
	// DisableListen desliga o LISTEN/NOTIFY e deixa só a leitura periódica.
	DisableListen bool

	brokerDown bool
}

func (r *Relay) defaults() {
	if r.PollInterval <= 0 {
		r.PollInterval = time.Second
	}
	if r.BatchSize <= 0 {
		r.BatchSize = 100
	}
	if r.PublishTimeout <= 0 {
		r.PublishTimeout = 5 * time.Second
	}
	if r.Retention <= 0 {
		r.Retention = 7 * 24 * time.Hour
	}
	if r.Log == nil {
		r.Log = slog.Default()
	}
}

// Run publica até ctx ser cancelado.
func (r *Relay) Run(ctx context.Context) error {
	r.defaults()

	wake := make(chan struct{}, 1)
	var wg sync.WaitGroup
	if !r.DisableListen {
		wg.Go(func() { r.listen(ctx, wake) })
	}
	defer wg.Wait()

	poll := time.NewTicker(r.PollInterval)
	defer poll.Stop()
	purge := time.NewTicker(time.Hour)
	defer purge.Stop()

	r.purge(ctx)
	for {
		r.drain(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-wake:
		case <-poll.C:
		case <-purge.C:
			r.purge(ctx)
		}
	}
}

// drain publica lotes até não haver mais o que publicar agora.
func (r *Relay) drain(ctx context.Context) {
	for ctx.Err() == nil {
		n, err := r.publishBatch(ctx)
		if err != nil {
			if ctx.Err() == nil && !r.brokerDown {
				r.brokerDown = true
				r.Log.Warn("outbox: publicação parada; as mensagens ficam na tabela e saem depois", "error", err)
			}
			return
		}
		if r.brokerDown {
			r.brokerDown = false
			r.Log.Info("outbox: publicação voltou ao normal")
		}
		if n < r.BatchSize {
			return
		}
	}
}

type pending struct {
	id       uuid.UUID
	subject  string
	envelope []byte
	headers  map[string]string
	attempts int
}

// publishBatch publica um lote e devolve quantas linhas tratou. Devolve erro
// se o broker ou o banco estiver fora do ar.
func (r *Relay) publishBatch(ctx context.Context) (int, error) {
	if !r.JS.Conn().IsConnected() {
		return 0, errBrokerDown
	}

	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	// As gravações finais usam um contexto que não é cancelado: se o serviço
	// estiver parando, o que já foi publicado ainda é marcado.
	final := context.WithoutCancel(ctx)
	defer func() { _ = tx.Rollback(final) }()

	rows, err := tx.Query(ctx, `
		SELECT id, subject, envelope, headers, attempts
		  FROM outbox
		 WHERE published_at IS NULL
		   AND next_attempt_at <= now()
		 ORDER BY created_at, id
		 LIMIT $1
		   FOR UPDATE SKIP LOCKED`, r.BatchSize)
	if err != nil {
		return 0, err
	}
	batch, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (pending, error) {
		var p pending
		err := row.Scan(&p.id, &p.subject, &p.envelope, &p.headers, &p.attempts)
		return p, err
	})
	if err != nil {
		return 0, err
	}
	if len(batch) == 0 {
		return 0, nil
	}

	published := make([]uuid.UUID, 0, len(batch))
	handled := 0
	var brokerErr error
	for _, p := range batch {
		err := r.publish(ctx, p)
		if err == nil {
			published = append(published, p.id)
			handled++
			continue
		}
		if ctx.Err() != nil || !r.JS.Conn().IsConnected() {
			// O broker caiu no meio do lote: para aqui, sem culpar a linha.
			brokerErr = err
			break
		}

		// Conectado, mas esta mensagem não foi aceita: só ela espera.
		wait := min(time.Second<<min(p.attempts, 6), maxRowBackoff)
		if _, err := tx.Exec(final, `
			UPDATE outbox
			   SET attempts = attempts + 1, next_attempt_at = now() + $2::interval, last_error = $3
			 WHERE id = $1`, p.id, wait, err.Error()); err != nil {
			return 0, err
		}
		r.Log.Warn("outbox: o broker não aceitou a mensagem; nova tentativa agendada",
			"messageId", p.id, "subject", p.subject, "attempts", p.attempts+1,
			"retryIn", wait.String(), "error", err)
		handled++
	}

	if len(published) > 0 {
		if _, err := tx.Exec(final,
			`UPDATE outbox SET published_at = now(), last_error = NULL WHERE id = ANY($1)`, published); err != nil {
			return 0, err
		}
	}
	// Se o commit falhar, o que saiu é publicado de novo, e a deduplicação
	// cuida da repetição.
	if err := tx.Commit(final); err != nil {
		return 0, err
	}
	return handled, brokerErr
}

func (r *Relay) publish(ctx context.Context, p pending) error {
	msg := nats.NewMsg(p.subject)
	msg.Data = p.envelope
	for key, value := range p.headers {
		msg.Header.Set(key, value)
	}
	msg.Header.Set(jetstream.MsgIDHeader, p.id.String())

	ctx, cancel := context.WithTimeout(ctx, r.PublishTimeout)
	defer cancel()
	_, err := r.JS.PublishMsg(ctx, msg)
	return err
}

// listen mantém uma conexão própria em LISTEN e acorda o publicador a cada
// NOTIFY. Se a conexão cair, reconecta.
func (r *Relay) listen(ctx context.Context, wake chan<- struct{}) {
	failing := false
	for ctx.Err() == nil {
		err := r.listenOnce(ctx, wake, func() {
			if failing {
				failing = false
				r.Log.Info("outbox: LISTEN de volta")
			}
		})
		if ctx.Err() != nil {
			return
		}
		if !failing {
			failing = true
			r.Log.Warn("outbox: LISTEN caiu; a leitura periódica continua valendo", "error", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

func (r *Relay) listenOnce(ctx context.Context, wake chan<- struct{}, listening func()) error {
	// Conexão fora do pool, com a mesma configuração (inclusive o
	// search_path): ela fica presa no LISTEN e não disputa com as consultas.
	conn, err := pgx.ConnectConfig(ctx, r.Pool.Config().ConnConfig.Copy())
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	var schema string
	if err := conn.QueryRow(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		return err
	}
	channel := pgx.Identifier{"outbox_" + schema}.Sanitize()
	if _, err := conn.Exec(ctx, "LISTEN "+channel); err != nil {
		return err
	}
	listening()
	signal(wake) // o que entrou antes do LISTEN

	for {
		if _, err := conn.WaitForNotification(ctx); err != nil {
			return err
		}
		signal(wake)
	}
}

func signal(wake chan<- struct{}) {
	select {
	case wake <- struct{}{}:
	default:
	}
}

func (r *Relay) purge(ctx context.Context) {
	n, err := Purge(ctx, r.Pool, r.Retention)
	if err != nil {
		if ctx.Err() == nil {
			r.Log.Warn("outbox: limpeza falhou", "error", err)
		}
		return
	}
	if n > 0 {
		r.Log.Info("outbox: linhas publicadas antigas removidas", "rows", n)
	}
}

// Purge apaga as linhas publicadas há mais tempo que retention e devolve
// quantas eram. O que ainda não foi publicado nunca é apagado.
func Purge(ctx context.Context, pool *pgxpool.Pool, retention time.Duration) (int64, error) {
	tag, err := pool.Exec(ctx,
		`DELETE FROM outbox WHERE published_at < now() - $1::interval`, retention)
	return tag.RowsAffected(), err
}
