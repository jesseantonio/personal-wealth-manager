// Command notification. Avisa o usuário do que acontece com as ordens: no
// Telegram ou, sem token, no log.
package main

import (
	"context"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
	"github.com/jesseantonio/personal-wealth-manager/services/notification/internal/notify"
	"github.com/jesseantonio/personal-wealth-manager/services/notification/migrations"
)

func main() {
	svc.Main(svc.Options{
		Service:    "notification",
		Database:   true,
		Migrations: migrations.FS,
		Messaging:  true,
		Setup:      setup,
	})
}

func setup(_ context.Context, app *svc.App) error {
	for sub, handler := range notify.New(app.Log).Handlers() {
		if err := app.ConsumeVersion(sub.Type, sub.Version, handler); err != nil {
			return err
		}
	}
	return nil
}
