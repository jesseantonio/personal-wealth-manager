// Comando mcp: o servidor MCP da carteira, falando com o Claude pela entrada e
// pela saída padrão (stdio). O Claude Desktop e o Claude Code o iniciam quando
// precisam, e ele termina junto com a conversa (ADR-031).
//
// A saída padrão é do protocolo: o log vai para a saída de erro.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/config"
	"github.com/jesseantonio/personal-wealth-manager/services/assistant/internal/tools"
)

const version = "0.1.0"

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "mcp")
	coreURL, err := config.Required("CORE_URL")
	if err != nil {
		log.Error("configuração inválida", "error", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Info("servidor MCP no ar", "core", coreURL)
	var proposals *tools.Proposals
	if url := config.String("PROPOSALS_URL", ""); url != "" {
		// Dentro do chat do painel: gravar vira proposta, que a pessoa confirma.
		proposals = tools.NewProposals(url, config.String("CONVERSATION_ID", ""))
	}
	// O perfil (a pessoa) das listas e dos cadastros; sem ele, o Principal.
	core := tools.NewCore(coreURL).WithProfile(config.String("PROFILE_ID", ""))
	server := tools.NewServer(core, version, proposals)
	if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
		log.Error("servidor MCP parou", "error", err)
		os.Exit(1)
	}
}
