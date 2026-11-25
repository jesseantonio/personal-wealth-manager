// Package tools é o servidor MCP da carteira (ADR-031): as ferramentas que o
// Claude usa para ler e lançar dados, cada uma chamando a API do Core.
//
// O servidor é só mais um cliente da API, como o navegador: não lê banco,
// não publica mensagem e não tem regra de negócio. Toda validação, todo
// UPDATE condicional e todo evento continuam no Core. Por isso uma gravação
// feita pelo Claude é igual a uma feita pelo painel.
//
// As ferramentas de leitura são marcadas como somente leitura; as que gravam
// não, e o cliente (Claude Desktop, Claude Code) pede a confirmação da pessoa
// antes de cada uma.
package tools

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

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Instructions vão para o Claude ao conectar: como usar as ferramentas.
const Instructions = `Ferramentas da carteira pessoal (personal-wealth-manager), que roda só neste computador.

- Valores em reais vão como texto com ponto decimal: "1234.56". Datas: "AAAA-MM-DD". Mês: "AAAA-MM".
- Para lançar algo lido de um documento (holerite, extrato do FGTS, demonstrativo do financiamento),
  mostre à pessoa os números que vai gravar e espere a confirmação antes de chamar a ferramenta.
- Projeções e simulações são estimativas com as hipóteses que vêm na resposta; não são recomendação
  de investimento.
- Os resumos (/analytics) chegam por eventos e podem levar um instante para refletir uma gravação.`

// maxResponse limita o que é lido de uma resposta do Core.
const maxResponse = 2 << 20

// Core é o cliente da API do Core.
type Core struct {
	baseURL string
	http    *http.Client
	// profile vai no cabeçalho X-Profile-Id: as listas e os cadastros são
	// desse perfil (ADR-036). Vazio é o perfil Principal.
	profile string
}

// WithProfile devolve o mesmo cliente, no perfil dado.
func (c *Core) WithProfile(profileID string) *Core {
	other := *c
	other.profile = profileID
	return &other
}

// NewCore cria o cliente da API em baseURL (CORE_URL).
func NewCore(baseURL string) *Core {
	return &Core{baseURL: strings.TrimRight(baseURL, "/"), http: &http.Client{Timeout: 30 * time.Second}}
}

// call faz a requisição e devolve o corpo JSON da resposta. Um erro da API
// ({"error": "..."}) volta como erro, com a mensagem do Core: o Claude a
// mostra à pessoa como resultado da ferramenta.
func (c *Core) call(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.profile != "" {
		req.Header.Set("X-Profile-Id", c.profile)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("o Core não respondeu (o sistema está no ar?): %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponse))
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 400 {
		var apiErr struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &apiErr) == nil && apiErr.Error != "" {
			return nil, fmt.Errorf("o Core recusou (%d): %s", res.StatusCode, apiErr.Error)
		}
		return nil, fmt.Errorf("o Core respondeu %d", res.StatusCode)
	}
	if res.StatusCode == http.StatusNoContent {
		return json.RawMessage(`{"ok": true}`), nil
	}
	return raw, nil
}

// keepSalaryFields completa body com a conta, o FGTS e o mês das férias do
// salário atual, nos campos que o pedido não trouxe.
func (c *Core) keepSalaryFields(ctx context.Context, salaryID string, body map[string]any) error {
	raw, err := c.call(ctx, http.MethodGet, "/api/salaries", nil)
	if err != nil {
		return err
	}
	var list struct {
		Salaries []map[string]any `json:"salaries"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return errors.New("resposta do Core ilegível")
	}
	for _, current := range list.Salaries {
		if current["salaryId"] != strings.TrimSpace(salaryID) {
			continue
		}
		for _, field := range []string{"accountId", "fgts", "vacationMonth"} {
			if _, given := body[field]; !given && current[field] != nil {
				body[field] = current[field]
			}
		}
		return nil
	}
	return fmt.Errorf("não há salário ativo com o id %s (veja list_salaries)", salaryID)
}

// text é o resultado de uma ferramenta: o JSON da API, como texto.
func text(raw json.RawMessage) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}
}

// ---------- Entradas das ferramentas ----------

type noInput struct{}

type monthInput struct {
	Month string `json:"month" jsonschema:"o mês, como 2026-11"`
}

type transactionsInput struct {
	AccountID string `json:"accountId" jsonschema:"o id da conta (de list_accounts)"`
	Limit     int    `json:"limit,omitempty" jsonschema:"quantos lançamentos, de 1 a 50 (padrão 20)"`
}

type projectionInput struct {
	Years    int    `json:"years,omitempty" jsonschema:"horizonte em anos, de 1 a 30 (padrão 10)"`
	Expenses string `json:"expenses,omitempty" jsonschema:"gastos por mês em reais; vazio usa a média dos últimos meses"`
	CDIShare int    `json:"cdiShare,omitempty" jsonschema:"quanto do CDI o dinheiro em conta rende, em porcento (padrão 100)"`
}

type loanInput struct {
	LoanID string `json:"loanId" jsonschema:"o id do financiamento (de list_loans)"`
}

type simulationInput struct {
	LoanID string `json:"loanId" jsonschema:"o id do financiamento (de list_loans)"`
	Amount string `json:"amount" jsonschema:"valor da amortização extra, em reais"`
	Month  string `json:"month" jsonschema:"mês do pagamento, como 2027-06"`
	Mode   string `json:"mode,omitempty" jsonschema:"term (diminui o prazo, padrão) ou installment (diminui a parcela)"`
}

type transactionInput struct {
	AccountID   string `json:"accountId" jsonschema:"a conta (com extrato) do lançamento"`
	Kind        string `json:"kind" jsonschema:"income (receita) ou expense (gasto)"`
	Amount      string `json:"amount" jsonschema:"valor em reais, positivo"`
	Category    string `json:"category" jsonschema:"categoria em minúsculas, como mercado ou salário"`
	Description string `json:"description,omitempty"`
	OccurredOn  string `json:"occurredOn" jsonschema:"data do lançamento, AAAA-MM-DD"`
}

type salaryInput struct {
	SalaryID      string `json:"salaryId,omitempty" jsonschema:"para alterar um salário existente; vazio cadastra um novo"`
	Name          string `json:"name" jsonschema:"de onde vem, por exemplo o nome da empresa"`
	Gross         string `json:"gross" jsonschema:"bruto mensal em reais"`
	Net           string `json:"net" jsonschema:"líquido mensal em reais, o que cai na conta"`
	PayDay        int    `json:"payDay" jsonschema:"dia do pagamento, de 1 a 31"`
	AccountID     string `json:"accountId,omitempty" jsonschema:"conta em que cai; opcional"`
	FGTS          *bool  `json:"fgts,omitempty" jsonschema:"carteira assinada (FGTS e 13º); padrão sim"`
	VacationMonth *int   `json:"vacationMonth,omitempty" jsonschema:"mês das férias, de 1 a 12; opcional"`
}

type salaryIDInput struct {
	SalaryID string `json:"salaryId" jsonschema:"o id do salário (de list_salaries)"`
}

type createLoanInput struct {
	Name            string `json:"name" jsonschema:"nome, como Apartamento"`
	Lender          string `json:"lender,omitempty" jsonschema:"banco, como Caixa"`
	System          string `json:"system" jsonschema:"sac ou price"`
	AnnualRate      string `json:"annualRate" jsonschema:"taxa efetiva ao ano em porcento, como 8.47"`
	MonthlyFees     string `json:"monthlyFees,omitempty" jsonschema:"seguros e taxa de administração por mês, em reais"`
	OriginalAmount  string `json:"originalAmount,omitempty" jsonschema:"valor financiado no contrato; opcional"`
	Outstanding     string `json:"outstanding" jsonschema:"saldo devedor hoje, em reais"`
	RemainingMonths int    `json:"remainingMonths" jsonschema:"parcelas que faltam"`
	NextDueDate     string `json:"nextDueDate" jsonschema:"vencimento da próxima parcela, AAAA-MM-DD"`
	AsOf            string `json:"asOf" jsonschema:"data do saldo devedor, AAAA-MM-DD"`
}

type statementInput struct {
	LoanID          string `json:"loanId" jsonschema:"o id do financiamento (de list_loans)"`
	Outstanding     string `json:"outstanding" jsonschema:"saldo devedor em reais, como no demonstrativo"`
	RemainingMonths int    `json:"remainingMonths" jsonschema:"parcelas que faltam"`
	NextDueDate     string `json:"nextDueDate" jsonschema:"vencimento da próxima parcela, AAAA-MM-DD"`
	AsOf            string `json:"asOf" jsonschema:"data do saldo devedor, AAAA-MM-DD"`
}

type snapshotInput struct {
	AccountID string `json:"accountId" jsonschema:"a conta de saldo informado (FGTS ou previdência)"`
	Balance   string `json:"balance" jsonschema:"saldo em reais na data"`
	AsOf      string `json:"asOf" jsonschema:"data do saldo, AAAA-MM-DD"`
}

type profileInput struct {
	Name string `json:"name" jsonschema:"o nome da pessoa do perfil novo, como Ana"`
}

type backtestInput struct {
	Symbol    string `json:"symbol" jsonschema:"o ativo, BTC ou ETH"`
	Amount    string `json:"amount" jsonschema:"o valor de cada compra em reais, como 500.00"`
	Frequency string `json:"frequency,omitempty" jsonschema:"monthly (padrão) ou weekly"`
	Day       int    `json:"day,omitempty" jsonschema:"dia do mês (1 a 28) ou da semana (1, segunda, a 7); padrão 5"`
	Years     int    `json:"years,omitempty" jsonschema:"quantos anos para trás (1 a 10); sem ele, todo o histórico (desde out/2020)"`
}

type dcaPlanInput struct {
	AccountID string `json:"accountId" jsonschema:"a conta de corretora que compra (de list_accounts)"`
	Symbol    string `json:"symbol" jsonschema:"o ativo, BTC ou ETH"`
	Amount    string `json:"amount" jsonschema:"o valor de cada compra em reais"`
	Frequency string `json:"frequency" jsonschema:"monthly ou weekly"`
	Day       int    `json:"day" jsonschema:"dia do mês (1 a 28) ou da semana (1, segunda, a 7, domingo)"`
	Mode      string `json:"mode" jsonschema:"alert (só avisa na data) ou order (na data, propõe a compra, que a pessoa aprova no painel)"`
}

type dcaPlanIDInput struct {
	PlanID string `json:"planId" jsonschema:"o id do plano (de list_dca_plans)"`
}

type importInput struct {
	AccountID string `json:"accountId" jsonschema:"a conta (com extrato) em que o extrato entra"`
	Content   string `json:"content" jsonschema:"o texto inteiro do arquivo OFX"`
}

type accountInput struct {
	Name           string `json:"name" jsonschema:"nome da conta, como Nubank ou Conta da Caixa"`
	Institution    string `json:"institution,omitempty" jsonschema:"banco ou corretora"`
	Type           string `json:"type" jsonschema:"checking, savings, brokerage, credit_card, fgts ou pension"`
	OpeningBalance string `json:"openingBalance,omitempty" jsonschema:"saldo com que a conta começa, em reais (só contas com extrato)"`
	CreditLimit    string `json:"creditLimit,omitempty" jsonschema:"limite do cartão, em reais (só credit_card, obrigatório nele)"`
}

type transferInput struct {
	FromAccountID string `json:"fromAccountId" jsonschema:"conta de onde sai o dinheiro"`
	ToAccountID   string `json:"toAccountId" jsonschema:"conta para onde vai"`
	Amount        string `json:"amount" jsonschema:"valor em reais"`
	Description   string `json:"description,omitempty"`
	OccurredOn    string `json:"occurredOn" jsonschema:"data, AAAA-MM-DD"`
}

type subscriptionInput struct {
	AccountID  string `json:"accountId" jsonschema:"conta ou cartão em que é cobrada"`
	Name       string `json:"name" jsonschema:"nome, como Netflix"`
	Amount     string `json:"amount" jsonschema:"valor mensal em reais"`
	Category   string `json:"category" jsonschema:"categoria em minúsculas, como assinaturas"`
	BillingDay int    `json:"billingDay" jsonschema:"dia da cobrança, de 1 a 31"`
}

type subscriptionIDInput struct {
	SubscriptionID string `json:"subscriptionId" jsonschema:"o id da assinatura (de list_subscriptions)"`
}

type orderInput struct {
	AccountID string `json:"accountId" jsonschema:"a conta de corretora"`
	Symbol    string `json:"symbol" jsonschema:"BTC ou ETH"`
	Side      string `json:"side" jsonschema:"buy (compra) ou sell (venda)"`
	Amount    string `json:"amount,omitempty" jsonschema:"só na compra: valor em reais a gastar"`
	Quantity  string `json:"quantity,omitempty" jsonschema:"só na venda: quantidade do ativo"`
}

type limitInput struct {
	Limit int `json:"limit,omitempty" jsonschema:"quantos, de 1 a 50 (padrão 20)"`
}

// ---------- Registro ----------

// readOnly marca uma ferramenta que só lê, dentro deste computador.
func readOnly(title string) *mcp.ToolAnnotations {
	closed := false
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, OpenWorldHint: &closed}
}

// writes marca uma ferramenta que grava. destructive é verdadeiro quando ela
// muda ou encerra algo que já existia, em vez de só acrescentar.
func writes(title string, destructive, idempotent bool) *mcp.ToolAnnotations {
	closed := false
	return &mcp.ToolAnnotations{Title: title, DestructiveHint: &destructive, IdempotentHint: idempotent, OpenWorldHint: &closed}
}

func pathID(id string) string { return url.PathEscape(strings.TrimSpace(id)) }

// add registra uma ferramenta cujo resultado é o JSON da API.
func add[In any](s *mcp.Server, name, description string, annotations *mcp.ToolAnnotations,
	run func(ctx context.Context, in In) (json.RawMessage, error),
) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: description, Annotations: annotations},
		func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
			raw, err := run(ctx, in)
			if err != nil {
				return nil, nil, err
			}
			return text(raw), nil, nil
		})
}

// NewServer cria o servidor MCP com as ferramentas, sobre a API do Core. Com
// proposals, as ferramentas que gravam só registram propostas (chat do painel).
func NewServer(core *Core, version string, proposals *Proposals) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "carteira", Title: "Carteira pessoal", Version: version},
		&mcp.ServerOptions{Instructions: Instructions})

	get := func(path string) func(context.Context, noInput) (json.RawMessage, error) {
		return func(ctx context.Context, _ noInput) (json.RawMessage, error) {
			return core.call(ctx, http.MethodGet, path, nil)
		}
	}

	// Leitura.
	add(s, "list_accounts", "Lista as contas (corrente, corretora, cartão, FGTS, previdência, financiamento) com o saldo.",
		readOnly("Contas"), get("/api/accounts"))
	add(s, "get_net_worth", "Patrimônio agora: saldo das contas, carteira a valor de mercado e dívidas (sem o histórico diário).",
		readOnly("Patrimônio"), func(ctx context.Context, _ noInput) (json.RawMessage, error) {
			raw, err := core.call(ctx, http.MethodGet, "/api/analytics/net-worth", nil)
			if err != nil {
				return nil, err
			}
			return without(raw, "series")
		})
	add(s, "get_holdings", "Carteira de cripto: quantidade, custo, valor de mercado em reais e em dólar.",
		readOnly("Carteira"), get("/api/analytics/holdings"))
	add(s, "get_prices", "Últimas cotações (BTC, ETH e o dólar), com a fonte e a hora.",
		readOnly("Cotações"), get("/api/analytics/prices"))
	add(s, "get_spending", "Receitas e gastos de um mês, por categoria.",
		readOnly("Gastos do mês"), func(ctx context.Context, in monthInput) (json.RawMessage, error) {
			return core.call(ctx, http.MethodGet, "/api/analytics/spending?month="+url.QueryEscape(in.Month), nil)
		})
	add(s, "list_transactions", "Os lançamentos mais recentes de uma conta.",
		readOnly("Extrato"), func(ctx context.Context, in transactionsInput) (json.RawMessage, error) {
			limit := in.Limit
			if limit < 1 || limit > 50 {
				limit = 20
			}
			return core.call(ctx, http.MethodGet,
				fmt.Sprintf("/api/accounts/%s/transactions?limit=%d", pathID(in.AccountID), limit), nil)
		})
	add(s, "list_subscriptions", "As assinaturas ativas (cobranças mensais) e quanto somam por mês.",
		readOnly("Assinaturas"), get("/api/subscriptions"))
	add(s, "list_orders", "As ordens de compra e venda de cripto mais recentes, com o estado de cada uma.",
		readOnly("Ordens"), func(ctx context.Context, in limitInput) (json.RawMessage, error) {
			limit := in.Limit
			if limit < 1 || limit > 50 {
				limit = 20
			}
			return core.call(ctx, http.MethodGet, fmt.Sprintf("/api/orders?limit=%d", limit), nil)
		})
	add(s, "backtest_dca",
		"Backtest da estratégia DCA: comprar o mesmo valor de BTC ou ETH em datas fixas nos últimos anos, "+
			"pelos fechamentos diários reais. Devolve investido, valor final, rentabilidade, taxa ao ano, "+
			"comparação com investir tudo de uma vez e a rentabilidade de cada ano. É teste, não recomendação.",
		readOnly("Backtest DCA"), func(ctx context.Context, in backtestInput) (json.RawMessage, error) {
			q := url.Values{"symbol": {in.Symbol}, "amount": {in.Amount}}
			if in.Frequency != "" {
				q.Set("frequency", in.Frequency)
			}
			if in.Day > 0 {
				q.Set("day", fmt.Sprint(in.Day))
			}
			if in.Years > 0 {
				q.Set("years", fmt.Sprint(in.Years))
			}
			raw, err := core.call(ctx, http.MethodGet, "/api/analytics/strategy/backtest?"+q.Encode(), nil)
			if err != nil {
				return nil, err
			}
			// A curva inteira não ajuda o Claude: os anos e o resumo bastam.
			return firstItems(raw, "series", 0)
		})
	add(s, "list_dca_plans", "Os planos DCA (compras recorrentes de cripto), com a próxima data de cada um.",
		readOnly("Planos DCA"), func(ctx context.Context, _ struct{}) (json.RawMessage, error) {
			return core.call(ctx, http.MethodGet, "/api/dca-plans", nil)
		})
	add(s, "list_dca_signals",
		"Os alertas e as ordens que os planos DCA geraram, com o acerto de cada um: o preço do sinal contra o de agora.",
		readOnly("Alertas DCA"), func(ctx context.Context, in limitInput) (json.RawMessage, error) {
			limit := in.Limit
			if limit < 1 || limit > 50 {
				limit = 20
			}
			return core.call(ctx, http.MethodGet, fmt.Sprintf("/api/analytics/strategy/signals?limit=%d", limit), nil)
		})
	add(s, "list_salaries", "Os salários cadastrados, com o líquido, o bruto e o depósito mensal do FGTS.",
		readOnly("Salários"), get("/api/salaries"))
	add(s, "list_loans", "Os financiamentos, com o saldo devedor, a próxima parcela, a quitação e os juros que faltam.",
		readOnly("Financiamentos"), get("/api/analytics/loans"))
	add(s, "get_loan_schedule", "As próximas 24 parcelas de um financiamento (SAC ou Price) e o resumo da tabela inteira.",
		readOnly("Tabela do financiamento"), func(ctx context.Context, in loanInput) (json.RawMessage, error) {
			raw, err := core.call(ctx, http.MethodGet, "/api/analytics/loans/"+pathID(in.LoanID)+"/schedule", nil)
			if err != nil {
				return nil, err
			}
			return firstItems(raw, "installments", 24)
		})
	add(s, "simulate_prepayment",
		"Simula uma amortização extra (com dinheiro ou com o FGTS) num financiamento: juros economizados e parcelas a menos, ou a parcela nova.",
		readOnly("Simular amortização"), func(ctx context.Context, in simulationInput) (json.RawMessage, error) {
			mode := in.Mode
			if mode == "" {
				mode = "term"
			}
			q := url.Values{"amount": {in.Amount}, "month": {in.Month}, "mode": {mode}}
			return core.call(ctx, http.MethodGet,
				"/api/analytics/loans/"+pathID(in.LoanID)+"/simulation?"+q.Encode(), nil)
		})
	add(s, "get_projection",
		"Projeção do patrimônio, ano a ano, se tudo continuar como está: salários, gastos, parcelas, FGTS e CDI. As hipóteses vêm junto.",
		readOnly("Projeção"), func(ctx context.Context, in projectionInput) (json.RawMessage, error) {
			years := in.Years
			if years < 1 || years > 30 {
				years = 10
			}
			q := url.Values{"months": {fmt.Sprint(years * 12)}}
			if in.Expenses != "" {
				q.Set("expenses", in.Expenses)
			}
			if in.CDIShare > 0 {
				q.Set("cdiShare", fmt.Sprint(in.CDIShare))
			}
			raw, err := core.call(ctx, http.MethodGet, "/api/analytics/projection?"+q.Encode(), nil)
			if err != nil {
				return nil, err
			}
			return everyYear(raw)
		})

	// Gravação. Direto (Claude Desktop, Claude Code): o cliente pede a
	// confirmação da pessoa antes de cada uma. No chat do painel (proposals),
	// a ferramenta só registra uma proposta, e quem grava é o painel, quando a
	// pessoa confirma.
	for _, w := range writeTools {
		w.register(s, core, proposals)
	}
	return s
}

// ---------- Ferramentas que gravam ----------

// writeTool é uma ferramenta que grava: o registro no servidor MCP e a
// execução, que o assistente também chama quando a pessoa confirma.
type writeTool struct {
	name, title string
	register    func(s *mcp.Server, core *Core, proposals *Proposals)
	exec        func(ctx context.Context, core *Core, raw json.RawMessage) (json.RawMessage, error)
}

func defineWrite[In any](name, title, description string, destructive, idempotent bool,
	run func(ctx context.Context, core *Core, in In) (json.RawMessage, error),
) writeTool {
	return writeTool{
		name:  name,
		title: title,
		register: func(s *mcp.Server, core *Core, proposals *Proposals) {
			add(s, name, description, writes(title, destructive, idempotent),
				func(ctx context.Context, in In) (json.RawMessage, error) {
					if proposals != nil {
						return proposals.propose(ctx, name, title, in)
					}
					return run(ctx, core, in)
				})
		},
		exec: func(ctx context.Context, core *Core, raw json.RawMessage) (json.RawMessage, error) {
			var in In
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, fmt.Errorf("os dados da proposta não são os esperados: %w", err)
			}
			return run(ctx, core, in)
		},
	}
}

// Execute roda a ferramenta que grava name com a entrada raw (uma proposta
// confirmada no painel).
func Execute(ctx context.Context, core *Core, name string, raw json.RawMessage) (json.RawMessage, error) {
	for _, w := range writeTools {
		if w.name == name {
			return w.exec(ctx, core, raw)
		}
	}
	return nil, fmt.Errorf("ferramenta desconhecida: %s", name)
}

// Title devolve o nome que a tela mostra para uma ferramenta que grava.
func Title(name string) string {
	for _, w := range writeTools {
		if w.name == name {
			return w.title
		}
	}
	return name
}

var writeTools = []writeTool{
	defineWrite("record_transaction", "Lançar receita ou gasto", "Lança uma receita ou um gasto numa conta com extrato.",
		false, false,
		func(ctx context.Context, core *Core, in transactionInput) (json.RawMessage, error) {
			return core.call(ctx, http.MethodPost, "/api/accounts/"+pathID(in.AccountID)+"/transactions", map[string]any{
				"kind": in.Kind, "amount": in.Amount, "category": in.Category,
				"description": in.Description, "occurredOn": in.OccurredOn,
			})
		}),
	defineWrite("save_salary", "Salvar salário",
		"Cadastra um salário (sem salaryId) ou troca os dados de um existente (com salaryId).", true, true,
		func(ctx context.Context, core *Core, in salaryInput) (json.RawMessage, error) {
			body := map[string]any{"name": in.Name, "gross": in.Gross, "net": in.Net, "payDay": in.PayDay}
			if in.AccountID != "" {
				body["accountId"] = in.AccountID
			}
			if in.FGTS != nil {
				body["fgts"] = *in.FGTS
			}
			if in.VacationMonth != nil {
				body["vacationMonth"] = *in.VacationMonth
			}
			if in.SalaryID != "" {
				// A alteração troca o salário inteiro: o que não veio no
				// pedido continua como está, e não vira vazio.
				if err := core.keepSalaryFields(ctx, in.SalaryID, body); err != nil {
					return nil, err
				}
				return core.call(ctx, http.MethodPut, "/api/salaries/"+pathID(in.SalaryID), body)
			}
			return core.call(ctx, http.MethodPost, "/api/salaries", body)
		}),
	defineWrite("end_salary", "Encerrar salário",
		"Encerra um salário (saiu do emprego): ele deixa de entrar nas projeções.", true, true,
		func(ctx context.Context, core *Core, in salaryIDInput) (json.RawMessage, error) {
			return core.call(ctx, http.MethodDelete, "/api/salaries/"+pathID(in.SalaryID), nil)
		}),
	defineWrite("create_loan", "Cadastrar financiamento",
		"Cadastra um financiamento (por exemplo, o da Caixa) com o saldo devedor de hoje.", false, false,
		func(ctx context.Context, core *Core, in createLoanInput) (json.RawMessage, error) {
			body := map[string]any{
				"name": in.Name, "lender": in.Lender, "system": in.System, "annualRate": in.AnnualRate,
				"outstanding": in.Outstanding, "remainingMonths": in.RemainingMonths,
				"nextDueDate": in.NextDueDate, "asOf": in.AsOf,
			}
			if in.MonthlyFees != "" {
				body["monthlyFees"] = in.MonthlyFees
			}
			if in.OriginalAmount != "" {
				body["originalAmount"] = in.OriginalAmount
			}
			return core.call(ctx, http.MethodPost, "/api/loans", body)
		}),
	defineWrite("record_loan_statement", "Informar saldo devedor",
		"Informa o saldo devedor de um financiamento, como no demonstrativo do banco.", true, true,
		func(ctx context.Context, core *Core, in statementInput) (json.RawMessage, error) {
			return core.call(ctx, http.MethodPost, "/api/loans/"+pathID(in.LoanID)+"/statements", map[string]any{
				"outstanding": in.Outstanding, "remainingMonths": in.RemainingMonths,
				"nextDueDate": in.NextDueDate, "asOf": in.AsOf,
			})
		}),
	defineWrite("create_profile", "Criar perfil",
		"Cria um perfil: outra pessoa, com as contas, os salários e os resumos separados (ADR-036). "+
			"Depois de confirmado, a pessoa escolhe o perfil na barra lateral do painel.", false, false,
		func(ctx context.Context, core *Core, in profileInput) (json.RawMessage, error) {
			return core.call(ctx, http.MethodPost, "/api/profiles", map[string]any{"name": in.Name})
		}),
	defineWrite("record_balance", "Informar saldo",
		"Informa o saldo de uma conta sem extrato (FGTS ou previdência) numa data.", true, true,
		func(ctx context.Context, core *Core, in snapshotInput) (json.RawMessage, error) {
			return core.call(ctx, http.MethodPost, "/api/accounts/"+pathID(in.AccountID)+"/snapshots",
				map[string]any{"balance": in.Balance, "asOf": in.AsOf})
		}),
	defineWrite("import_ofx", "Importar extrato",
		"Importa um extrato OFX numa conta. O mesmo extrato importado de novo não duplica nada.", false, true,
		func(ctx context.Context, core *Core, in importInput) (json.RawMessage, error) {
			return core.call(ctx, http.MethodPost, "/api/accounts/"+pathID(in.AccountID)+"/imports",
				map[string]any{"content": in.Content, "fileName": "claude"})
		}),
	defineWrite("create_account", "Criar conta",
		"Cria uma conta: corrente, poupança, corretora, cartão de crédito, FGTS ou previdência.", false, false,
		func(ctx context.Context, core *Core, in accountInput) (json.RawMessage, error) {
			body := map[string]any{"name": in.Name, "institution": in.Institution, "type": in.Type}
			if in.OpeningBalance != "" {
				body["openingBalance"] = in.OpeningBalance
			}
			if in.CreditLimit != "" {
				body["creditLimit"] = in.CreditLimit
			}
			return core.call(ctx, http.MethodPost, "/api/accounts", body)
		}),
	defineWrite("transfer", "Transferir entre contas",
		"Move dinheiro entre duas contas com extrato (por exemplo, da corrente para a corretora).", false, false,
		func(ctx context.Context, core *Core, in transferInput) (json.RawMessage, error) {
			return core.call(ctx, http.MethodPost, "/api/transfers", map[string]any{
				"fromAccountId": in.FromAccountID, "toAccountId": in.ToAccountID, "amount": in.Amount,
				"description": in.Description, "occurredOn": in.OccurredOn,
			})
		}),
	defineWrite("create_subscription", "Cadastrar assinatura",
		"Cadastra uma assinatura (cobrança mensal). Não muda saldo: a cobrança de cada mês é um gasto.", false, false,
		func(ctx context.Context, core *Core, in subscriptionInput) (json.RawMessage, error) {
			return core.call(ctx, http.MethodPost, "/api/subscriptions", map[string]any{
				"accountId": in.AccountID, "name": in.Name, "amount": in.Amount,
				"category": in.Category, "billingDay": in.BillingDay,
			})
		}),
	defineWrite("cancel_subscription", "Cancelar assinatura", "Cancela uma assinatura.", true, true,
		func(ctx context.Context, core *Core, in subscriptionIDInput) (json.RawMessage, error) {
			return core.call(ctx, http.MethodDelete, "/api/subscriptions/"+pathID(in.SubscriptionID), nil)
		}),
	defineWrite("create_dca_plan", "Criar plano DCA",
		"Cria um plano DCA: comprar o mesmo valor de BTC ou ETH em datas fixas, numa conta de corretora. "+
			"No modo alert, só avisa na data; no modo order, propõe a compra na data, e ela só sai na corretora "+
			"simulada quando a pessoa aprova no painel (tela Estratégia).", false, false,
		func(ctx context.Context, core *Core, in dcaPlanInput) (json.RawMessage, error) {
			return core.call(ctx, http.MethodPost, "/api/dca-plans", map[string]any{
				"accountId": in.AccountID, "symbol": in.Symbol, "amount": in.Amount,
				"frequency": in.Frequency, "day": in.Day, "mode": in.Mode,
			})
		}),
	defineWrite("cancel_dca_plan", "Encerrar plano DCA", "Encerra um plano DCA: ele não gera mais alertas nem ordens.",
		true, true,
		func(ctx context.Context, core *Core, in dcaPlanIDInput) (json.RawMessage, error) {
			return core.call(ctx, http.MethodDelete, "/api/dca-plans/"+pathID(in.PlanID), nil)
		}),
	defineWrite("run_dca_plan", "Rodar plano DCA agora",
		"Testa um plano DCA: gera hoje o sinal, fora do calendário (no modo order, a compra fica esperando a aprovação no painel). Uma vez por dia.",
		false, true,
		func(ctx context.Context, core *Core, in dcaPlanIDInput) (json.RawMessage, error) {
			return core.call(ctx, http.MethodPost, "/api/dca-plans/"+pathID(in.PlanID)+"/run", nil)
		}),
	defineWrite("place_order", "Ordem de compra ou venda",
		"Cria uma ordem de compra (com amount em reais) ou de venda (com quantity) de cripto, na corretora simulada.",
		false, false,
		func(ctx context.Context, core *Core, in orderInput) (json.RawMessage, error) {
			body := map[string]any{"accountId": in.AccountID, "symbol": in.Symbol, "side": in.Side}
			if in.Side == "buy" {
				body["amount"] = in.Amount
			} else {
				body["quantity"] = in.Quantity
			}
			return core.call(ctx, http.MethodPost, "/api/orders", body)
		}),
}

// ---------- Propostas (chat do painel) ----------

// Proposals manda as gravações ao assistente como propostas, em vez de
// gravar: no chat do painel, a pessoa confirma cada uma com um clique.
type Proposals struct {
	url            string
	conversationID string
	http           *http.Client
}

// NewProposals cria o envio de propostas para o assistente em url
// (PROPOSALS_URL), na conversa conversationID.
func NewProposals(url, conversationID string) *Proposals {
	return &Proposals{url: url, conversationID: conversationID, http: &http.Client{Timeout: 10 * time.Second}}
}

func (p *Proposals) propose(ctx context.Context, tool, title string, input any) (json.RawMessage, error) {
	raw, err := json.Marshal(map[string]any{
		"conversationId": p.conversationID, "tool": tool, "title": title, "input": input,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := p.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("o painel não recebeu a proposta: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusCreated {
		return nil, fmt.Errorf("o painel recusou a proposta (%d)", res.StatusCode)
	}
	return json.Marshal(map[string]string{
		"status": "proposta registrada, ainda NÃO gravada",
		"next":   "a pessoa confirma ou recusa no painel; diga a ela o que propôs e peça a confirmação lá",
	})
}

// ---------- Respostas menores ----------

// Algumas respostas da API são grandes demais para uma conversa (o histórico
// diário, a tabela de 300 parcelas, 360 meses de projeção). O servidor manda
// só o que responde à pergunta, para gastar menos contexto do Claude.

func decode(raw json.RawMessage) (map[string]any, error) {
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, errors.New("resposta do Core ilegível")
	}
	return body, nil
}

// without tira um campo da resposta.
func without(raw json.RawMessage, field string) (json.RawMessage, error) {
	body, err := decode(raw)
	if err != nil {
		return nil, err
	}
	delete(body, field)
	return json.Marshal(body)
}

// firstItems deixa só os n primeiros itens de uma lista da resposta.
func firstItems(raw json.RawMessage, field string, n int) (json.RawMessage, error) {
	body, err := decode(raw)
	if err != nil {
		return nil, err
	}
	if items, ok := body[field].([]any); ok && len(items) > n {
		body[field] = items[:n]
	}
	return json.Marshal(body)
}

// everyYear deixa da projeção só o fim de cada ano (a cada 12 meses) e o último mês.
func everyYear(raw json.RawMessage) (json.RawMessage, error) {
	body, err := decode(raw)
	if err != nil {
		return nil, err
	}
	if months, ok := body["months"].([]any); ok {
		var yearly []any
		for i, month := range months {
			if (i+1)%12 == 0 || i == len(months)-1 {
				yearly = append(yearly, month)
			}
		}
		body["months"] = yearly
	}
	return json.Marshal(body)
}
