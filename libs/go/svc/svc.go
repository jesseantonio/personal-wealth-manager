// Package svc é o ponto de partida comum dos serviços Go. Ele cuida do que
// todo serviço precisa: logger, tracing, servidor HTTP com /health e /ready,
// banco com migrações, conexão com o NATS, publicador da outbox, limpeza da
// inbox e desligamento gracioso.
package svc

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/config"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/db"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/health"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/inbox"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/logging"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/natsx"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/outbox"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/tracing"
)

// Options configura um serviço.
type Options struct {
	// Service é o nome que aparece nos logs ("core", "trading"...).
	Service string

	// Database abre o pool do banco (credenciais em DB_SECRET_ID) e aplica as
	// migrações: as tabelas comuns e depois as de Migrations.
	Database bool
	// Migrations são os arquivos goose do serviço. Pode ser nil.
	Migrations fs.FS

	// Messaging conecta ao NATS (NATS_URL). Junto com Database, também roda o
	// publicador da outbox e a limpeza da inbox.
	Messaging bool

	// Setup registra as rotas, os consumidores e as tarefas do serviço. Roda
	// depois que o banco e o NATS estão prontos.
	Setup func(ctx context.Context, app *App) error
}

// App é o que o serviço recebe em Setup.
type App struct {
	Service  string
	Log      *slog.Logger
	Mux      *http.ServeMux
	Pool     *pgxpool.Pool
	NATS     *nats.Conn
	JS       jetstream.JetStream
	Registry *envelope.Registry

	ctx   context.Context
	tasks sync.WaitGroup
}

// Go roda task em segundo plano até o serviço parar.
func (a *App) Go(name string, task func(ctx context.Context)) {
	a.tasks.Go(func() {
		defer func() {
			if r := recover(); r != nil {
				a.Log.Error("tarefa em segundo plano quebrou", "task", name, "panic", fmt.Sprint(r))
			}
		}()
		task(a.ctx)
	})
}

// Consume consome o tipo de mensagem msgType no padrão do projeto: consumidor
// "<serviço>-<tipo>", validação pelo schema, efeito único pela inbox, novas
// tentativas e DLQ. fn recebe a transação em que deve aplicar o efeito.
func (a *App) Consume(msgType string, fn inbox.HandlerFunc) error {
	return a.consume(msgType, 1, inbox.Handle(a.Pool, a.Registry, a.Log, fn))
}

// ConsumeVersion é como Consume, numa versão escolhida do tipo (ADR-038). A
// versão 1 é a de Consume; as outras têm assunto próprio
// ("evt.<tipo>.v<versão>") e consumidor próprio ("<serviço>-<tipo>-v<versão>"):
// quem lê a v2 não lê a v1.
func (a *App) ConsumeVersion(msgType string, version int, fn inbox.HandlerFunc) error {
	return a.consume(msgType, version, inbox.Handle(a.Pool, a.Registry, a.Log, fn))
}

// ConsumePrepared é como Consume, para um handler que chama outra dependência
// (a corretora, o S3). prepare faz a chamada fora da transação e devolve a
// função que aplica o resultado no banco: nenhuma conexão fica presa enquanto
// a dependência responde.
func (a *App) ConsumePrepared(msgType string, prepare inbox.PrepareFunc) error {
	return a.consume(msgType, 1, inbox.HandlePrepared(a.Pool, a.Registry, a.Log, prepare))
}

func (a *App) consume(msgType string, version int, handler natsx.Handler) error {
	subject, err := a.Registry.SubjectFor(msgType, version)
	if err != nil {
		return err
	}
	name := a.Service + "-" + strings.ReplaceAll(msgType, ".", "-")
	if version > 1 {
		name += "-v" + strconv.Itoa(version)
	}
	stream, err := a.Registry.Stream(msgType)
	if err != nil {
		return err
	}
	// RETRY_BACKOFF_MS troca a espera entre as tentativas (o padrão é 1 s,
	// 5 s, 15 s e 30 s). Serve para um cenário de falha caber no tempo de uma
	// demonstração; o número de tentativas não muda.
	backoff, err := config.MillisList("RETRY_BACKOFF_MS")
	if err != nil {
		return err
	}
	cfg := natsx.ConsumerConfig{
		Stream:  stream,
		Name:    name,
		Subject: subject,
		Backoff: backoff,
		Log:     a.Log,
	}
	a.Go("consumer "+cfg.Name, func(ctx context.Context) {
		_ = natsx.Consume(ctx, a.JS, cfg, handler)
	})
	return nil
}

const (
	defaultPort     = "8080"
	shutdownTimeout = 10 * time.Second
)

// Main roda o serviço até receber SIGINT ou SIGTERM.
//
// Com o argumento "healthcheck", só consulta o próprio /health e sai com
// código 0 (vivo) ou 1. É o healthcheck do Docker. Com "healthcheck ready",
// consulta o /ready (banco e NATS conferidos): é como os scripts sabem que o
// serviço está pronto, sem publicar nenhuma porta.
func Main(opts Options) {
	port := config.String("PORT", defaultPort)

	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		path := "/health"
		if len(os.Args) > 2 && os.Args[2] == "ready" {
			path = "/ready"
		}
		if err := health.Probe(context.Background(), "http://127.0.0.1:"+port+path, 3*time.Second); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}

	log := logging.New(opts.Service)
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, opts, port, log); err != nil {
		log.Error("o serviço parou com erro", "error", err)
		os.Exit(1)
	}
	log.Info("service stopped")
}

func run(ctx context.Context, opts Options, port string, log *slog.Logger) error {
	shutdownTracing, err := tracing.Init(ctx, opts.Service)
	if err != nil {
		return fmt.Errorf("tracing: %w", err)
	}
	defer func() { _ = shutdownTracing(context.WithoutCancel(ctx)) }()

	app := &App{
		Service:  opts.Service,
		Log:      log,
		Mux:      http.NewServeMux(),
		Registry: envelope.Default,
		ctx:      ctx,
	}

	// O /health responde desde o primeiro instante. O /ready só fica bom
	// depois que as dependências estão de pé.
	var ready atomic.Bool
	// Antes de ready, as dependências ainda nem existem: toda conferência
	// responde "iniciando" sem tocar nelas.
	gated := func(check health.Check) health.Check {
		return func(ctx context.Context) error {
			if !ready.Load() {
				return errors.New("iniciando")
			}
			return check(ctx)
		}
	}
	checks := map[string]health.Check{
		"startup": gated(func(context.Context) error { return nil }),
	}
	if opts.Database {
		checks["db"] = gated(func(ctx context.Context) error { return app.Pool.Ping(ctx) })
	}
	if opts.Messaging {
		checks["nats"] = gated(func(ctx context.Context) error { return natsx.Check(app.NATS)(ctx) })
	}
	health.Register(app.Mux, checks)

	server := &http.Server{
		Addr:              ":" + port,
		Handler:           traced(app.Mux, log),
		ReadHeaderTimeout: 5 * time.Second,
	}
	serverErr := make(chan error, 1)
	go func() {
		log.Info("service started", "port", port)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
		close(serverErr)
	}()

	startErr := start(ctx, opts, app)
	if startErr == nil {
		ready.Store(true)
		log.Info("service ready")
		select {
		case <-ctx.Done():
		case err := <-serverErr:
			startErr = err
		}
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	_ = server.Shutdown(shutdownCtx)

	// As tarefas param quando ctx é cancelado. Se o serviço está saindo por
	// erro, ctx ainda está ativo: nesse caso não há o que esperar.
	if ctx.Err() != nil {
		waitTasks(&app.tasks, shutdownTimeout, log)
	}
	if app.NATS != nil {
		app.NATS.Close()
	}
	if app.Pool != nil {
		app.Pool.Close()
	}
	if ctx.Err() != nil {
		return nil
	}
	return startErr
}

// start sobe as dependências, na ordem, e chama Setup. Banco e segredos fora
// do ar não derrubam o serviço: ele espera e tenta de novo.
func start(ctx context.Context, opts Options, app *App) error {
	if opts.Database {
		secretID, err := config.Required("DB_SECRET_ID")
		if err != nil {
			return err
		}
		var cfg db.Config
		if err := retry(ctx, app.Log, "lendo as credenciais do banco", func() error {
			return config.Secret(ctx, secretID, &cfg)
		}); err != nil {
			return err
		}
		if err := retry(ctx, app.Log, "conectando ao banco", func() (err error) {
			app.Pool, err = db.Open(ctx, cfg)
			return err
		}); err != nil {
			return err
		}
		if err := retry(ctx, app.Log, "aplicando as migrações", func() error {
			return db.Migrate(ctx, app.Pool, opts.Migrations)
		}); err != nil {
			return err
		}
	}

	if opts.Messaging {
		url, err := config.Required("NATS_URL")
		if err != nil {
			return err
		}
		if app.NATS, app.JS, err = natsx.Connect(url, opts.Service, app.Log); err != nil {
			return err
		}
	}

	if opts.Setup != nil {
		if err := opts.Setup(ctx, app); err != nil {
			return err
		}
	}

	if opts.Database && opts.Messaging {
		relay := &outbox.Relay{Pool: app.Pool, JS: app.JS, Log: app.Log}
		app.Go("outbox", func(ctx context.Context) { _ = relay.Run(ctx) })
		app.Go("inbox-janitor", func(ctx context.Context) {
			inbox.RunJanitor(ctx, app.Pool, app.Log, inbox.DefaultRetention)
		})
	}
	return nil
}

// retryLogEvery é de quantas em quantas tentativas a falha volta ao log
// (cerca de um minuto). Um erro que não passa sozinho, como uma migração com
// SQL errado, precisa continuar visível.
const retryLogEvery = 12

// retry chama fn até dar certo ou ctx terminar, com espera de 1 a 5 segundos.
func retry(ctx context.Context, log *slog.Logger, what string, fn func() error) error {
	delay := time.Second
	for attempt := 1; ; attempt++ {
		err := fn()
		if err == nil {
			if attempt > 1 {
				log.Info("startup: deu certo", "step", what, "attempts", attempt)
			}
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt == 1 || attempt%retryLogEvery == 0 {
			log.Warn("startup: falhou; tentando de novo até dar certo", "step", what, "attempt", attempt, "error", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(delay*2, 5*time.Second)
	}
}

func waitTasks(tasks *sync.WaitGroup, timeout time.Duration, log *slog.Logger) {
	done := make(chan struct{})
	go func() {
		tasks.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		log.Warn("algumas tarefas não terminaram a tempo")
	}
}

// traced abre um span por requisição, continuando o trace de quem chamou, e
// transforma um panic em resposta 500.
func traced(next http.Handler, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" || r.URL.Path == "/ready" {
			next.ServeHTTP(w, r)
			return
		}
		ctx, span := tracing.Tracer().Start(tracing.ExtractHTTP(r.Context(), r.Header), r.Method,
			trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(attribute.String("http.request.method", r.Method)))
		defer span.End()

		defer func() {
			if rec := recover(); rec != nil {
				log.Error("panic numa requisição", "path", r.URL.Path, "panic", fmt.Sprint(rec))
				WriteError(w, http.StatusInternalServerError, "erro interno")
			}
		}()
		r = r.WithContext(ctx)
		next.ServeHTTP(w, r)
		// O nome do span é a rota ("GET /api/orders/{id}"), e não o caminho
		// com o id: um nome por rota, e não um por ordem.
		if r.Pattern != "" {
			span.SetName(r.Pattern)
		}
	})
}
