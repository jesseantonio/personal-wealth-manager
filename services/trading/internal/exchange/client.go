// Package exchange é o cliente HTTP da corretora. É a única chamada síncrona
// do Trading Engine, e a dependência instável do sistema (requisito R5).
package exchange

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jesseantonio/personal-wealth-manager/contracts/exchangeapi"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/tracing"
)

var (
	// ErrRejected indica que a corretora recusou a ordem (pedido inválido ou
	// ativo desconhecido). Tentar de novo não muda o resultado.
	ErrRejected = errors.New("a corretora recusou a ordem")
	// ErrUnavailable indica falha temporária: erro de rede, tempo esgotado ou
	// resposta 5xx. Vale tentar de novo.
	ErrUnavailable = errors.New("a corretora não respondeu")
	// ErrNotFound indica que a corretora não conhece o pedido: ele nunca
	// chegou lá, ou falhou. Nada foi executado.
	ErrNotFound = errors.New("a corretora não conhece o pedido")
)

// maxResponse limita o que é lido de uma resposta da corretora.
const maxResponse = 64 << 10

// Os tipos da API são os mesmos que a corretora simulada usa como servidor.
type (
	// OrderRequest é o pedido de execução. ClientOrderID é o id da ordem: a
	// corretora devolve a mesma execução para o mesmo id, o que deixa a
	// chamada segura para repetir.
	OrderRequest = exchangeapi.OrderRequest
	// Execution é a ordem executada. Valores são decimais em texto.
	Execution = exchangeapi.Execution
)

// Client chama a corretora.
type Client struct {
	baseURL string
	http    *http.Client
}

// New cria o cliente. timeout é o prazo de cada chamada
// (EXCHANGE_HTTP_TIMEOUT_MS), e deve ser menor que o prazo da ordem.
func New(baseURL string, timeout time.Duration) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    &http.Client{Timeout: timeout},
	}
}

// Execute executa a ordem e devolve a execução e a resposta como chegou.
func (c *Client) Execute(ctx context.Context, order OrderRequest) (Execution, json.RawMessage, error) {
	body, err := json.Marshal(order)
	if err != nil {
		return Execution{}, nil, err
	}
	status, raw, err := c.do(ctx, http.MethodPost, "/orders", body)
	if err != nil {
		return Execution{}, nil, err
	}
	// Só os status que o contrato da corretora define como recusa. Qualquer
	// outro (um 404 de endereço errado, um 429 de um proxy) segue para decode
	// e é tratado como "não respondeu": vale tentar de novo.
	if exchangeapi.Rejected(status) {
		return Execution{}, nil, fmt.Errorf("%w: status %d: %s", ErrRejected, status, snippet(raw))
	}
	return decode(status, raw, order.ClientOrderID)
}

// Find pergunta o que aconteceu com um pedido, sem executar nada. Se o pedido
// ainda está em andamento na corretora, a resposta espera ele terminar.
//
// É usado quando o prazo da ordem já venceu: o Trading Engine não deve mais
// executar, mas precisa saber se uma tentativa anterior chegou a ser executada.
func (c *Client) Find(ctx context.Context, clientOrderID string) (Execution, json.RawMessage, error) {
	status, raw, err := c.do(ctx, http.MethodGet, "/orders/"+url.PathEscape(clientOrderID), nil)
	if err != nil {
		return Execution{}, nil, err
	}
	if status == http.StatusNotFound {
		return Execution{}, nil, ErrNotFound
	}
	return decode(status, raw, clientOrderID)
}

// do faz a chamada e devolve o status e o corpo. Erro de rede e tempo
// esgotado viram ErrUnavailable.
func (c *Client) do(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// O trace continua dentro da corretora.
	tracing.InjectHTTP(ctx, req.Header)

	res, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer func() { _ = res.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponse))
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return res.StatusCode, raw, nil
}

// decode lê a execução de uma resposta 200. Qualquer outra resposta, ou uma
// execução que não é do pedido, é tratada como falha temporária.
func decode(status int, raw []byte, clientOrderID string) (Execution, json.RawMessage, error) {
	if status != http.StatusOK {
		return Execution{}, nil, fmt.Errorf("%w: status %d: %s", ErrUnavailable, status, snippet(raw))
	}
	var execution Execution
	if err := json.Unmarshal(raw, &execution); err != nil {
		return Execution{}, nil, fmt.Errorf("%w: resposta ilegível: %w", ErrUnavailable, err)
	}
	if execution.ClientOrderID != clientOrderID || execution.ExchangeOrderID == "" {
		return Execution{}, nil, fmt.Errorf("%w: a resposta não é deste pedido", ErrUnavailable)
	}
	return execution, raw, nil
}

func snippet(raw []byte) string {
	// Em caracteres, e não em bytes: o corte nunca cai no meio de um acento.
	const limit = 200
	text := []rune(strings.TrimSpace(string(raw)))
	if len(text) > limit {
		text = text[:limit]
	}
	return string(text)
}
