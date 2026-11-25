// Comando assistant: o chat do painel com o Claude (ADR-032).
//
// Cada mensagem roda o Claude Code neste contêiner, com a assinatura da
// pessoa (o token do claude setup-token, guardado no Secrets Manager) e o
// servidor MCP da carteira. O painel chega aqui pelo Core
// (/api/assistant/*); a porta não é publicada.
package main

import (
	"context"
	"path/filepath"
	"time"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/config"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
	"github.com/jesseantonio/personal-wealth-manager/services/assistant/internal/chat"
	"github.com/jesseantonio/personal-wealth-manager/services/assistant/internal/tools"
)

func main() {
	svc.Main(svc.Options{Service: "assistant", Setup: setup})
}

func setup(ctx context.Context, app *svc.App) error {
	coreURL, err := config.Required("CORE_URL")
	if err != nil {
		return err
	}
	secretID, err := config.Required("CLAUDE_SECRET_ID")
	if err != nil {
		return err
	}
	dataDir, err := config.Required("DATA_DIR")
	if err != nil {
		return err
	}
	// Uma mensagem pode levar minutos: o Claude lê documentos e consulta a
	// carteira. O proxy do Core espera um pouco mais que isso.
	timeout, err := config.PositiveSeconds("CLAUDE_TIMEOUT_SECONDS", 4*time.Minute)
	if err != nil {
		return err
	}
	tokens, err := chat.NewSecretTokens(ctx, secretID)
	if err != nil {
		return err
	}
	store, err := chat.NewStore(filepath.Join(dataDir, "conversations"))
	if err != nil {
		return err
	}
	service := &chat.Service{
		Store: store,
		Runner: &chat.Runner{
			Bin:          config.String("CLAUDE_BIN", "claude"),
			Home:         filepath.Join(dataDir, "home"),
			MCPBin:       config.String("MCP_BIN", "/app/mcp"),
			CoreURL:      coreURL,
			ProposalsURL: "http://127.0.0.1:" + config.String("PORT", "8080") + "/internal/proposals",
			Timeout:      timeout,
		},
		Tokens: tokens,
		Core:   tools.NewCore(coreURL),
		Log:    app.Log,
	}
	service.Routes(app.Mux)
	return nil
}
