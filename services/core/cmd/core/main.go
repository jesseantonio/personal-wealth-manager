// Command core. API HTTP, patrimônio, ordens e a saga. É o dono do saldo e
// das posições: só ele escreve no schema core.
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/config"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/inbox"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/ledger"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/orders"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/profile"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/strategy"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/upstream"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/webui"
	"github.com/jesseantonio/personal-wealth-manager/services/core/migrations"
)

func main() {
	svc.Main(svc.Options{
		Service:    "core",
		Database:   true,
		Migrations: migrations.FS,
		Messaging:  true,
		Setup:      setup,
	})
}

func setup(_ context.Context, app *svc.App) error {
	// O prazo da ordem é maior que o prazo de reentrega do NATS (30 s): se uma
	// réplica do Trading Engine morrer com a ordem na mão, a outra ainda a
	// executa dentro do prazo.
	timeout, err := config.PositiveSeconds("ORDER_TIMEOUT_SECONDS", 60*time.Second)
	if err != nil {
		return err
	}

	ledger.New(app.Pool, app.Registry, app.Log).Routes(app.Mux)
	profile.New(app.Pool, app.Log).Routes(app.Mux)

	// As telas de resumo leem do Analytics, pelo Core: o front tem uma origem só.
	analyticsURL, err := config.Required("ANALYTICS_URL")
	if err != nil {
		return err
	}
	summaries, err := upstream.New(upstream.Target{
		Name: "o Analytics", URL: analyticsURL, Env: "ANALYTICS_URL", Timeout: 10 * time.Second,
		Unavailable: "os resumos estão fora do ar; tente de novo em instantes",
	}, app.Log)
	if err != nil {
		return err
	}
	app.Mux.Handle("GET /api/analytics/", summaries)

	// O chat com o Claude, pelo mesmo endereço do painel. Uma mensagem pode
	// levar minutos (o assistente espera até CLAUDE_TIMEOUT_SECONDS).
	assistantURL, err := config.Required("ASSISTANT_URL")
	if err != nil {
		return err
	}
	assistant, err := upstream.New(upstream.Target{
		Name: "o assistente", URL: assistantURL, Env: "ASSISTANT_URL", Timeout: 5 * time.Minute,
		Unavailable: "o chat com o Claude está fora do ar; o resto do painel segue funcionando",
	}, app.Log)
	if err != nil {
		return err
	}
	// Um padrão por método: sem método, "/api/assistant/" e o "GET /" do
	// painel seriam ambíguos para o ServeMux.
	for _, method := range []string{"GET", "POST", "PUT", "DELETE"} {
		app.Mux.Handle(method+" /api/assistant/", assistant)
	}

	saga := orders.New(app.Pool, app.Registry, app.Log, timeout)
	saga.Routes(app.Mux)
	app.Go("order-timeouts", saga.RunTimeouts)

	// Os planos DCA (ADR-037): o calendário é no fuso do usuário.
	loc, err := time.LoadLocation(config.String("REPORT_TIMEZONE", "America/Sao_Paulo"))
	if err != nil {
		return fmt.Errorf("config: REPORT_TIMEZONE: %w", err)
	}
	every, err := config.PositiveSeconds("DCA_CHECK_SECONDS", time.Minute)
	if err != nil {
		return err
	}
	plans := strategy.New(app.Pool, app.Registry, app.Log, saga, loc)
	plans.Routes(app.Mux)
	app.Go("dca-plans", plans.Run(every))

	// Tudo o que não é /api é do painel, embutido no binário.
	app.Mux.Handle("GET /", webui.Handler())

	for msgType, handler := range map[string]inbox.HandlerFunc{
		"order.executed": saga.OnExecuted,
		"order.failed":   saga.OnFailed,
		"order.reversed": saga.OnReversed,
	} {
		if err := app.Consume(msgType, handler); err != nil {
			return err
		}
	}
	return nil
}
