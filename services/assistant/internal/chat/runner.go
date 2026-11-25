package chat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/jesseantonio/personal-wealth-manager/services/assistant/internal/tools"
)

// Os modelos que a tela oferece, pelos apelidos do Claude Code: cada um é a
// versão mais nova daquela família. Opus é o padrão.
var Models = []Option{
	{ID: "opus", Label: "Claude Opus"},
	{ID: "sonnet", Label: "Claude Sonnet"},
	{ID: "haiku", Label: "Claude Haiku"},
}

// Efforts são os níveis de esforço (--effort) que a tela oferece.
var Efforts = []Option{
	{ID: "low", Label: "Baixo"},
	{ID: "medium", Label: "Médio"},
	{ID: "high", Label: "Alto"},
}

// Option é uma escolha da tela.
type Option struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func valid(options []Option, id string) bool {
	for _, o := range options {
		if o.ID == id {
			return true
		}
	}
	return false
}

// mcpPrefix é como o Claude Code nomeia as ferramentas do servidor "carteira".
const mcpPrefix = "mcp__carteira__"

// maxOutputLine limita uma linha do stream-json (uma mensagem com um anexo
// lido pode ser grande).
const maxOutputLine = 32 << 20

// Runner roda o Claude Code, uma vez por mensagem (claude -p), e lê a
// resposta. O processo termina ao fim da mensagem e devolve a memória.
type Runner struct {
	// Bin é o executável do Claude Code; Args vem antes dos argumentos (os
	// testes trocam o Claude Code por um falso).
	Bin  string
	Args []string
	// Home é a pasta do Claude Code (as sessões, para retomar a conversa).
	Home string
	// MCPBin é o servidor MCP da carteira; CoreURL e ProposalsURL vão para ele.
	MCPBin       string
	CoreURL      string
	ProposalsURL string
	Timeout      time.Duration
}

// Turn é o que uma mensagem precisa.
type Turn struct {
	ConversationID string
	ProfileID      string // o perfil da conversa; vazio é o Principal
	SessionID      string
	Dir            string // a pasta dos anexos: a pasta de trabalho do Claude Code
	Prompt         string
	Model          string
	Effort         string
	Token          string
}

// Reply é a resposta de uma mensagem.
type Reply struct {
	Text      string
	Tools     []ToolUse
	SessionID string
}

// ErrAuth é o Claude Code recusando o token (vencido ou revogado).
var ErrAuth = errors.New("o Claude Code não aceitou o token da assinatura")

// systemPrompt vai depois do prompt do Claude Code: o papel dele aqui.
func systemPrompt(today string) string {
	return `Você é o assistente da carteira pessoal desta pessoa (personal-wealth-manager), que roda só neste computador.
Hoje é ` + today + `. Responda em português do Brasil, curto e direto.

Use as ferramentas mcp__carteira__ para ler e lançar dados. Antes de lançar, consulte o que já existe
(list_accounts, list_salaries, list_loans) para usar os ids certos e não cadastrar em dobro.

Quando a pessoa mandar um documento (holerite, extrato do FGTS, demonstrativo do financiamento, extrato
bancário em PDF ou OFX), leia o arquivo com a ferramenta Read, tire os números e proponha os lançamentos:
- holerite: save_salary com bruto, líquido e dia do pagamento (carteira assinada: fgts verdadeiro);
- extrato do FGTS: record_balance na conta do tipo fgts (se não houver, diga que ela crie uma na tela Carteira);
- demonstrativo de financiamento: create_loan (ou record_loan_statement, se ele já existe) com sistema,
  taxa efetiva ao ano, saldo devedor, parcelas que faltam e próximo vencimento;
- extrato OFX: import_ofx com o texto do arquivo.

A pessoa não tem formulários no painel: tudo o que ela quiser cadastrar ou mudar passa por você. Contas novas
(create_account), transferências (transfer), assinaturas (create_subscription, cancel_subscription), ordens de
compra e venda de cripto na corretora simulada (place_order), lançamentos (record_transaction) e saldos
informados (record_balance) também são propostas. Um perfil novo, para as finanças de outra pessoa
(create_profile), também; você trabalha sempre no perfil desta conversa.

Para testar a estratégia DCA (comprar o mesmo valor em datas fixas), use backtest_dca: mostre o investido,
o valor final, a taxa ao ano e a rentabilidade de cada ano, e diga que é um teste com o passado, não uma
promessa. Planos DCA (create_dca_plan, cancel_dca_plan, run_dca_plan) também são propostas. No modo order,
cada data só propõe a compra: ela sai na corretora simulada quando a pessoa aprova na tela Estratégia.

As ferramentas que gravam só registram uma PROPOSTA: nada é gravado até a pessoa confirmar no painel.
Depois de propor, diga em poucas linhas o que propôs, com os valores, e peça que ela confira e confirme.
Nunca diga que algo foi gravado antes disso. Se um número do documento estiver ilegível ou ambíguo, pergunte.

Valores em reais vão como texto com ponto decimal ("1234.56"); datas como AAAA-MM-DD.
Projeções e simulações são estimativas, com as hipóteses que vêm na resposta; não dê recomendação de investimento.`
}

// args monta a linha de comando do Claude Code.
func (r *Runner) args(t Turn) ([]string, error) {
	mcpConfig, err := json.Marshal(map[string]any{"mcpServers": map[string]any{
		"carteira": map[string]any{
			"command": r.MCPBin,
			"args":    []string{},
			"env": map[string]string{
				"CORE_URL":        r.CoreURL,
				"PROPOSALS_URL":   r.ProposalsURL,
				"CONVERSATION_ID": t.ConversationID,
				"PROFILE_ID":      t.ProfileID,
			},
		},
	}})
	if err != nil {
		return nil, err
	}
	args := append([]string{}, r.Args...)
	args = append(args,
		"-p", t.Prompt,
		"--output-format", "stream-json", "--verbose",
		"--model", t.Model,
		"--effort", t.Effort,
		// Das ferramentas do próprio Claude Code, só a leitura de arquivos
		// (os anexos, na pasta da conversa). Nada de terminal nem de escrita.
		"--tools", "Read",
		// As da carteira rodam sem pedir: as que gravam só propõem.
		"--allowedTools", mcpPrefix+"*",
		// Só o servidor da carteira: nenhum outro MCP configurado na máquina.
		"--strict-mcp-config", "--mcp-config", string(mcpConfig),
		"--append-system-prompt", systemPrompt(time.Now().Format("2006-01-02")),
		"--max-turns", "30",
	)
	if t.SessionID != "" {
		args = append(args, "--resume", t.SessionID)
	}
	return args, nil
}

// env é o ambiente do Claude Code: só o necessário. O token da assinatura vai
// aqui, e nenhuma ANTHROPIC_API_KEY, que passaria na frente dele.
func (r *Runner) env(token string) []string {
	return []string{
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=" + r.Home,
		"CLAUDE_CODE_OAUTH_TOKEN=" + token,
		"DISABLE_AUTOUPDATER=1",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
	}
}

// Run roda uma mensagem e devolve a resposta.
func (r *Runner) Run(ctx context.Context, t Turn) (Reply, error) {
	args, err := r.args(t)
	if err != nil {
		return Reply{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.Bin, args...)
	cmd.Dir = t.Dir
	cmd.Env = r.env(t.Token)
	var stderr bytes.Buffer
	cmd.Stderr = &limited{buf: &stderr, max: 4 << 10}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Reply{}, err
	}
	if err := cmd.Start(); err != nil {
		return Reply{}, fmt.Errorf("o Claude Code não abriu: %w", err)
	}
	reply, parsed := parse(stdout)
	waitErr := cmd.Wait()

	switch {
	case ctx.Err() != nil:
		return Reply{}, fmt.Errorf("o Claude passou de %s nesta mensagem; tente uma pergunta menor", r.Timeout)
	case parsed.isError && looksLikeAuth(reply.Text+stderr.String()):
		return Reply{}, ErrAuth
	case parsed.isError:
		return Reply{}, fmt.Errorf("o Claude não conseguiu responder: %s", firstLine(reply.Text, stderr.String()))
	case waitErr != nil && reply.Text == "":
		if looksLikeAuth(stderr.String()) {
			return Reply{}, ErrAuth
		}
		return Reply{}, fmt.Errorf("o Claude Code parou: %s", firstLine(stderr.String(), waitErr.Error()))
	}
	return reply, nil
}

type parseState struct {
	isError bool
}

// parse lê o stream-json do Claude Code: uma mensagem JSON por linha. Fica com
// as ferramentas usadas, a sessão e o texto final.
func parse(out interface{ Read([]byte) (int, error) }) (Reply, parseState) {
	var (
		reply  Reply
		state  parseState
		texts  []string
		result *string
	)
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 64<<10), maxOutputLine)
	for scanner.Scan() {
		var event struct {
			Type      string  `json:"type"`
			SessionID string  `json:"session_id"`
			IsError   bool    `json:"is_error"`
			Subtype   string  `json:"subtype"`
			Result    *string `json:"result"`
			Message   struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
					Name string `json:"name"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(scanner.Bytes(), &event) != nil {
			continue
		}
		if event.SessionID != "" {
			reply.SessionID = event.SessionID
		}
		switch event.Type {
		case "assistant":
			for _, block := range event.Message.Content {
				switch block.Type {
				case "text":
					if strings.TrimSpace(block.Text) != "" {
						texts = append(texts, block.Text)
					}
				case "tool_use":
					reply.Tools = append(reply.Tools, describeTool(block.Name))
				}
			}
		case "result":
			result = event.Result
			state.isError = event.IsError || strings.HasPrefix(event.Subtype, "error")
		}
	}
	switch {
	case result != nil && strings.TrimSpace(*result) != "":
		reply.Text = *result
	case len(texts) > 0:
		reply.Text = texts[len(texts)-1]
	}
	return reply, state
}

// describeTool é o nome que a tela mostra de uma ferramenta usada.
func describeTool(name string) ToolUse {
	short := strings.TrimPrefix(name, mcpPrefix)
	titles := map[string]string{
		"Read": "leu um anexo", "list_accounts": "consultou as contas", "get_net_worth": "consultou o patrimônio",
		"get_holdings": "consultou a carteira", "get_prices": "consultou as cotações",
		"get_spending": "consultou os gastos", "list_transactions": "consultou o extrato",
		"list_salaries": "consultou os salários", "list_loans": "consultou os financiamentos",
		"get_loan_schedule": "consultou a tabela", "simulate_prepayment": "simulou uma amortização",
		"get_projection": "consultou a projeção", "list_subscriptions": "consultou as assinaturas",
		"list_orders": "consultou as ordens", "backtest_dca": "fez o backtest do DCA",
		"list_dca_plans": "consultou os planos DCA", "list_dca_signals": "consultou os alertas do DCA",
	}
	if title, ok := titles[short]; ok {
		return ToolUse{Name: short, Title: title}
	}
	return ToolUse{Name: short, Title: "propôs: " + strings.ToLower(tools.Title(short))}
}

func looksLikeAuth(text string) bool {
	text = strings.ToLower(text)
	for _, hint := range []string{"oauth", "authentication", "unauthorized", "invalid api key", "/login", "401"} {
		if strings.Contains(text, hint) {
			return true
		}
	}
	return false
}

// firstLine é a primeira linha não vazia dos textos, curta.
func firstLine(texts ...string) string {
	for _, text := range texts {
		for _, line := range strings.Split(text, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				if len(line) > 300 {
					line = line[:300] + "…"
				}
				return line
			}
		}
	}
	return "sem detalhes"
}

// limited guarda só os primeiros max bytes do que o processo escreve.
type limited struct {
	buf *bytes.Buffer
	max int
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.max - l.buf.Len(); room > 0 {
		if len(p) > room {
			l.buf.Write(p[:room])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}
