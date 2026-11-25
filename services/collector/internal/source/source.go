// Package source é o cliente HTTP das fontes de fora do Collector (a
// corretora simulada, o Banco Central): um GET que devolve JSON.
package source

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/tracing"
)

// maxResponse limita o que é lido de uma resposta.
const maxResponse = 1 << 20

// Timeout é o prazo de uma consulta a uma fonte de fora. Sem prazo, uma
// fonte travada prenderia a coleta para sempre.
const Timeout = 5 * time.Second

// NewClient devolve o cliente HTTP das fontes, com o prazo padrão.
func NewClient() *http.Client {
	return &http.Client{Timeout: Timeout}
}

// GetJSON faz GET em url e lê a resposta, que precisa ser 200 com JSON, em out.
func GetJSON(ctx context.Context, client *http.Client, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	// O trace da coleta continua do outro lado, se a fonte participar dele.
	tracing.InjectHTTP(ctx, req.Header)

	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponse))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("a fonte respondeu %d", res.StatusCode)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("resposta ilegível da fonte: %w", err)
	}
	return nil
}
