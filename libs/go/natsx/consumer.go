package natsx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/tracing"
)

// Delivery é uma entrega de mensagem a um consumidor.
type Delivery struct {
	Subject  string
	Data     []byte
	Headers  map[string]string
	Stream   string
	Consumer string
	// Sequence é a posição da mensagem no stream.
	Sequence uint64
	// Attempt é o número desta entrega, começando em 1.
	Attempt int
	// LastAttempt diz que esta é a última tentativa: se o handler devolver
	// erro agora, a mensagem vai para a DLQ.
	LastAttempt bool
}

// Handler processa uma entrega. Devolver nil confirma a mensagem (Ack).
//
// Um erro comum é tratado como culpa da mensagem: ela volta depois de uma
// espera e, na última tentativa, vai para a DLQ. Um erro marcado com
// Transient é tratado como infraestrutura fora do ar: o consumidor segura a
// mensagem e chama o handler de novo, sem gastar tentativas.
type Handler func(ctx context.Context, d Delivery) error

// ErrTransient marca uma falha que não é culpa da mensagem: o banco ou outra
// dependência do próprio serviço está fora do ar.
var ErrTransient = errors.New("dependência indisponível")

// Transient marca err como falha de infraestrutura. Veja Handler.
func Transient(err error) error {
	return fmt.Errorf("%w: %w", ErrTransient, err)
}

// Cabeçalhos gravados na cópia que vai para a DLQ.
const (
	HeaderDLQReason   = "Pwm-Dlq-Reason"
	HeaderDLQStream   = "Pwm-Dlq-Stream"
	HeaderDLQConsumer = "Pwm-Dlq-Consumer"
	HeaderDLQSubject  = "Pwm-Dlq-Subject"
	HeaderDLQSequence = "Pwm-Dlq-Sequence"
	HeaderDLQAttempts = "Pwm-Dlq-Attempts"
)

// Padrões de todo consumidor do projeto.
const (
	DefaultAckWait        = 30 * time.Second
	DefaultProcessTimeout = 60 * time.Second
	DefaultMaxAttempts    = 5

	// redeliveryMargin são as entregas além de MaxAttempts que ainda são
	// processadas. Uma entrega pode se perder sem o handler ter falhado: o
	// serviço foi desligado, o Ack não chegou ou o processo morreu. Só depois
	// dessa margem a mensagem vai para a DLQ sem ser processada.
	redeliveryMargin = 3

	// holdLogEvery é de quantas em quantas tentativas uma mensagem retida por
	// falha de infraestrutura volta ao log (uns cinco minutos, com a espera
	// padrão de 30 s).
	holdLogEvery = 10
)

// DefaultBackoff é a espera antes de cada nova tentativa: 1 s depois da
// primeira falha, 5 s depois da segunda, e assim por diante.
var DefaultBackoff = []time.Duration{time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second}

// ConsumerConfig descreve um consumidor durável.
type ConsumerConfig struct {
	// Stream é "CMD" (comandos) ou "EVT" (eventos).
	Stream string
	// Name é o nome durável, no formato <serviço>-<tipo-da-mensagem>. Réplicas
	// com o mesmo nome dividem as mensagens entre si.
	Name string
	// Subject é o assunto consumido, por exemplo "evt.order.executed".
	Subject string

	// AckWait é quanto o servidor espera a confirmação antes de entregar de
	// novo (a outra réplica, se houver). Enquanto o handler roda, o prazo é
	// renovado; ele vence se o processo morrer ou se o handler passar de
	// ProcessTimeout.
	AckWait time.Duration
	// ProcessTimeout é o tempo máximo de uma chamada do handler. O contexto
	// do handler é cancelado nesse prazo, e o consumidor para de renovar o
	// AckWait, para a mensagem não ficar presa a um handler travado.
	ProcessTimeout time.Duration
	// MaxAttempts é o total de tentativas antes da DLQ.
	MaxAttempts int
	// Backoff é a espera antes de cada nova tentativa.
	Backoff []time.Duration

	Log *slog.Logger
}

func (c *ConsumerConfig) defaults() error {
	if c.Stream == "" || c.Name == "" || c.Subject == "" {
		return errors.New("natsx: Stream, Name e Subject são obrigatórios")
	}
	if c.AckWait <= 0 {
		c.AckWait = DefaultAckWait
	}
	if c.ProcessTimeout <= 0 {
		c.ProcessTimeout = DefaultProcessTimeout
	}
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = DefaultMaxAttempts
	}
	if len(c.Backoff) == 0 {
		c.Backoff = DefaultBackoff
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	c.Log = c.Log.With("consumer", c.Name)
	return nil
}

// Consume cria (ou atualiza) o consumidor e entrega as mensagens a handler,
// uma por vez, até ctx ser cancelado.
//
// Regras, iguais para todo consumidor:
//   - a confirmação (Ack) só acontece depois que handler devolve nil;
//   - se handler devolve erro, a mensagem volta depois da espera de Backoff;
//   - na tentativa MaxAttempts, a mensagem é copiada para "dlq.<tipo>" e
//     confirmada, e as demais seguem normalmente;
//   - se handler devolve um erro Transient, a mensagem fica com este
//     consumidor, que chama handler de novo até a dependência voltar;
//   - se o processo morre no meio, a mensagem volta depois de AckWait.
//
// Consume sobrevive à queda do broker e à perda do consumidor: ele recria o
// consumidor e volta a consumir sozinho.
func Consume(ctx context.Context, js jetstream.JetStream, cfg ConsumerConfig, handler Handler) error {
	if err := cfg.defaults(); err != nil {
		return err
	}
	c := &consumer{cfg: cfg, js: js, handler: handler}

	waiting := false
	for ctx.Err() == nil {
		err := c.run(ctx)
		if ctx.Err() != nil {
			break
		}
		if !waiting {
			waiting = true
			cfg.Log.Warn("nats: consumidor parado; tentando de novo a cada segundo", "error", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
	return nil
}

type consumer struct {
	cfg     ConsumerConfig
	js      jetstream.JetStream
	handler Handler
}

// run consome até ctx ser cancelado (devolve nil) ou até o consumidor deixar
// de responder no servidor (devolve o erro, e Consume o recria).
func (c *consumer) run(ctx context.Context) error {
	setupCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	cons, err := c.js.CreateOrUpdateConsumer(setupCtx, c.cfg.Stream, jetstream.ConsumerConfig{
		Durable:       c.cfg.Name,
		FilterSubject: c.cfg.Subject,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       c.cfg.AckWait,
		// O limite de tentativas é aplicado aqui, no cliente, que manda a
		// mensagem para a DLQ. No servidor não há limite, para a mensagem
		// nunca ficar parada sem destino.
		MaxDeliver: -1,
	})
	if err != nil {
		return fmt.Errorf("criando o consumidor: %w", err)
	}

	fatal := make(chan error, 1)
	consuming, err := cons.Consume(
		func(msg jetstream.Msg) { c.handle(ctx, msg) },
		// Uma mensagem por vez: com várias réplicas, a carga se divide em
		// vez de a primeira réplica pegar um lote inteiro.
		jetstream.PullMaxMessages(1),
		jetstream.ConsumeErrHandler(func(_ jetstream.ConsumeContext, err error) {
			if consumerGone(err) {
				select {
				case fatal <- err:
				default:
				}
				return
			}
			// Os demais erros (sem heartbeat, por exemplo) são do broker fora
			// do ar: a própria biblioteca volta a consumir.
			c.cfg.Log.Debug("nats: erro passageiro no consumo", "error", err)
		}),
	)
	if err != nil {
		return fmt.Errorf("iniciando o consumo: %w", err)
	}
	c.cfg.Log.Info("nats: consumindo", "stream", c.cfg.Stream, "subject", c.cfg.Subject)

	select {
	case <-ctx.Done():
		consuming.Drain()
		select {
		case <-consuming.Closed():
		case <-time.After(c.cfg.AckWait):
		}
		return nil
	case err := <-fatal:
		consuming.Stop()
		return err
	}
}

// consumerGone diz se o erro significa que o consumidor não existe mais no
// servidor e precisa ser recriado.
//
// Pedir mensagens a um consumidor apagado não devolve "consumidor não
// encontrado": o pedido fica sem resposta (ErrNoResponders). Recriar o
// consumidor à toa não faz mal, porque a criação é idempotente.
func consumerGone(err error) bool {
	return errors.Is(err, jetstream.ErrConsumerDeleted) ||
		errors.Is(err, jetstream.ErrConsumerNotFound) ||
		errors.Is(err, jetstream.ErrStreamNotFound) ||
		errors.Is(err, nats.ErrNoResponders)
}

func (c *consumer) handle(ctx context.Context, msg jetstream.Msg) {
	meta, err := msg.Metadata()
	if err != nil {
		c.cfg.Log.Error("nats: entrega sem metadados", "error", err)
		_ = msg.Nak()
		return
	}

	d := Delivery{
		Subject:  msg.Subject(),
		Data:     msg.Data(),
		Headers:  flatten(msg.Headers()),
		Stream:   meta.Stream,
		Consumer: c.cfg.Name,
		Sequence: meta.Sequence.Stream,
		Attempt:  int(meta.NumDelivered),
	}
	d.LastAttempt = d.Attempt >= c.cfg.MaxAttempts
	log := c.cfg.Log.With("subject", d.Subject, "sequence", d.Sequence, "attempt", d.Attempt)

	ctx, span := tracing.Tracer().Start(tracing.Extract(ctx, d.Headers), "consume "+d.Subject,
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			attribute.String("messaging.system", "nats"),
			attribute.String("messaging.destination.name", d.Subject),
			attribute.String("messaging.consumer.group.name", d.Consumer),
			attribute.Int("pwm.attempt", d.Attempt),
		))
	defer span.End()

	// Muitas entregas sem nenhuma chegar ao fim: algo mata o processo toda
	// vez que esta mensagem é processada. Processar de novo seria um ciclo
	// sem fim.
	if d.Attempt > c.cfg.MaxAttempts+redeliveryMargin {
		c.deadLetter(ctx, msg, d, log, "entregas esgotadas sem que o processamento chegasse ao fim")
		return
	}

	err = c.process(ctx, msg, d, log)

	switch {
	case err == nil:
		if err := msg.Ack(); err != nil {
			log.Warn("nats: Ack falhou; a mensagem volta e a inbox descarta a repetição", "error", err)
		}
	case ctx.Err() != nil:
		// O serviço está parando: devolve a mensagem para ser entregue de novo logo.
		_ = msg.Nak()
	case d.Attempt >= c.cfg.MaxAttempts:
		span.SetStatus(codes.Error, err.Error())
		c.deadLetter(ctx, msg, d, log, err.Error())
	default:
		span.SetStatus(codes.Error, err.Error())
		delay := c.backoff(d.Attempt)
		log.Warn("nats: o processamento falhou; nova tentativa agendada",
			"error", err, "retryIn", delay.String(), "maxAttempts", c.cfg.MaxAttempts)
		if err := msg.NakWithDelay(delay); err != nil {
			log.Warn("nats: Nak falhou; a mensagem volta depois do AckWait", "error", err)
		}
	}
}

// process chama o handler. Enquanto ele devolver um erro Transient, a
// mensagem fica com este consumidor: process espera e chama de novo, sem
// devolver a mensagem ao servidor e, portanto, sem gastar tentativas.
func (c *consumer) process(ctx context.Context, msg jetstream.Msg, d Delivery, log *slog.Logger) error {
	for try := 1; ; try++ {
		err := c.call(ctx, msg, d)
		if err == nil || !errors.Is(err, ErrTransient) || ctx.Err() != nil {
			if try > 1 && err == nil {
				log.Info("nats: dependência de volta; mensagem processada", "tries", try)
			}
			return err
		}

		delay := c.backoff(try)
		// Na primeira vez e depois de tempos em tempos: uma falha que não
		// passa sozinha (um nome de bucket errado, por exemplo) precisa
		// continuar visível enquanto a mensagem está retida.
		if try%holdLogEvery == 1 {
			log.Warn("nats: dependência fora do ar; a mensagem fica retida até ela voltar",
				"error", err, "tries", try, "retryIn", delay.String())
		}
		if !hold(ctx, msg, delay, c.cfg.AckWait/3) {
			return err
		}
	}
}

// call roda o handler uma vez, com prazo de ProcessTimeout, renovando o
// AckWait enquanto ele roda. Um panic vira erro, para uma mensagem que quebra
// o código seguir o mesmo caminho das outras falhas.
func (c *consumer) call(ctx context.Context, msg jetstream.Msg, d Delivery) (err error) {
	ctx, cancel := context.WithTimeout(ctx, c.cfg.ProcessTimeout)
	defer cancel()

	// A renovação para junto com o prazo: se o handler travar e ignorar o
	// contexto, o AckWait vence e a mensagem vai para outra réplica.
	stop := keepAlive(ctx, msg, c.cfg.AckWait/3)
	defer stop()

	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic no handler: %v", r)
		}
	}()
	return c.handler(ctx, d)
}

func (c *consumer) backoff(attempt int) time.Duration {
	i := min(attempt-1, len(c.cfg.Backoff)-1)
	return c.cfg.Backoff[max(i, 0)]
}

// deadLetter copia a mensagem para "dlq.<tipo>" e só então confirma a
// original. Se a cópia falhar, a original volta mais tarde.
func (c *consumer) deadLetter(ctx context.Context, msg jetstream.Msg, d Delivery, log *slog.Logger, reason string) {
	out := nats.NewMsg(DLQSubject(d.Subject))
	out.Data = d.Data
	for key, value := range d.Headers {
		out.Header.Set(key, value)
	}
	// Mesmo id em toda repetição desta cópia: o stream DLQ descarta duplicatas.
	out.Header.Set(jetstream.MsgIDHeader, fmt.Sprintf("dlq.%s.%s.%d", d.Stream, d.Consumer, d.Sequence))
	out.Header.Set(HeaderDLQReason, headerValue(reason))
	out.Header.Set(HeaderDLQStream, d.Stream)
	out.Header.Set(HeaderDLQConsumer, d.Consumer)
	out.Header.Set(HeaderDLQSubject, d.Subject)
	out.Header.Set(HeaderDLQSequence, strconv.FormatUint(d.Sequence, 10))
	out.Header.Set(HeaderDLQAttempts, strconv.Itoa(d.Attempt))

	pubCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := c.js.PublishMsg(pubCtx, out); err != nil {
		delay := c.backoff(len(c.cfg.Backoff))
		log.Error("nats: não foi possível mandar para a DLQ; a mensagem volta depois",
			"error", err, "retryIn", delay.String())
		_ = msg.NakWithDelay(delay)
		return
	}

	if err := msg.Ack(); err != nil {
		log.Warn("nats: Ack depois da DLQ falhou; a cópia repetida será descartada", "error", err)
	}
	log.Error("nats: mensagem movida para a DLQ", "dlqSubject", out.Subject, "reason", reason)
}

// DLQSubject devolve o assunto da DLQ de um assunto: "cmd.order.x" e
// "evt.order.x" viram "dlq.order.x".
func DLQSubject(subject string) string {
	if _, rest, ok := strings.Cut(subject, "."); ok {
		return "dlq." + rest
	}
	return "dlq." + subject
}

// keepAlive avisa o servidor, de tempos em tempos, que a mensagem ainda está
// sendo processada. Para quando stop é chamado ou quando ctx termina.
func keepAlive(ctx context.Context, msg jetstream.Msg, every time.Duration) (stop func()) {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = msg.InProgress()
			}
		}
	})
	return func() {
		close(done)
		wg.Wait()
	}
}

// hold espera delay sem deixar o AckWait vencer. Devolve false se ctx
// terminar antes.
func hold(ctx context.Context, msg jetstream.Msg, delay, every time.Duration) bool {
	stop := keepAlive(ctx, msg, every)
	defer stop()
	_ = msg.InProgress()

	select {
	case <-ctx.Done():
		return false
	case <-time.After(delay):
		return true
	}
}

func flatten(h nats.Header) map[string]string {
	out := make(map[string]string, len(h))
	for key, values := range h {
		if len(values) > 0 {
			out[key] = values[0]
		}
	}
	return out
}

// headerValue deixa o texto seguro para um cabeçalho: uma linha, tamanho limitado.
func headerValue(s string) string {
	runes := []rune(strings.Join(strings.Fields(s), " "))
	if len(runes) > 300 {
		runes = runes[:300]
	}
	return string(runes)
}
