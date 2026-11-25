// Command trading. Trading Engine: executa as ordens na corretora e guarda as
// notas de corretagem no S3. Roda com 2 ou mais réplicas no mesmo consumidor
// (requisito R4).
package main

import (
	"context"
	"time"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/config"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
	"github.com/jesseantonio/personal-wealth-manager/services/trading/internal/exchange"
	"github.com/jesseantonio/personal-wealth-manager/services/trading/internal/execution"
	"github.com/jesseantonio/personal-wealth-manager/services/trading/internal/notes"
	"github.com/jesseantonio/personal-wealth-manager/services/trading/internal/reversal"
	"github.com/jesseantonio/personal-wealth-manager/services/trading/migrations"
)

func main() {
	svc.Main(svc.Options{
		Service:    "trading",
		Database:   true,
		Migrations: migrations.FS,
		Messaging:  true,
		Setup:      setup,
	})
}

func setup(ctx context.Context, app *svc.App) error {
	exchangeURL, err := config.Required("EXCHANGE_URL")
	if err != nil {
		return err
	}
	// Zero seria "sem prazo": uma corretora travada prenderia o handler até o
	// prazo do consumidor, acima do prazo de reentrega e do prazo da ordem.
	exchangeTimeout, err := config.PositiveMillis("EXCHANGE_HTTP_TIMEOUT_MS", 5*time.Second)
	if err != nil {
		return err
	}
	bucket, err := config.Required("NOTES_BUCKET")
	if err != nil {
		return err
	}

	uploader, err := notes.NewUploader(ctx, bucket, app.Log)
	if err != nil {
		return err
	}
	client := exchange.New(exchangeURL, exchangeTimeout)
	executor := execution.New(client, app.Registry, app.Log)
	reverser := reversal.New(client, app.Registry, app.Log)

	// Os três chamam uma dependência externa (corretora ou S3): a chamada é
	// feita fora da transação do banco.
	if err := app.ConsumePrepared("order.execution.requested", executor.Prepare); err != nil {
		return err
	}
	if err := app.ConsumePrepared("order.reversal.requested", reverser.Prepare); err != nil {
		return err
	}
	// O próprio order.executed dispara o envio da nota para o S3.
	return app.ConsumePrepared("order.executed", uploader.Prepare)
}
