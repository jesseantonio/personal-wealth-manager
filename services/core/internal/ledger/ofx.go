package ledger

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"regexp"
	"strings"

	"github.com/shopspring/decimal"
)

// ofxEntry é uma transação lida de um extrato OFX.
type ofxEntry struct {
	// ID é o FITID: o id que o banco deu à transação. Sem ele, um id calculado
	// da data, do valor e da descrição.
	ID          string
	Date        string // AAAA-MM-DD
	Amount      decimal.Decimal
	Description string
}

// ofxStatement é o que interessa de um extrato OFX.
type ofxStatement struct {
	Entries []ofxEntry
	// Balance é o saldo final que o banco informa (LEDGERBAL), se houver.
	Balance *decimal.Decimal
}

// maxOFXEntries limita quantas transações um arquivo pode ter.
const maxOFXEntries = 5000

var (
	ofxTransactionRe = regexp.MustCompile(`(?is)<STMTTRN>(.*?)</STMTTRN>`)
	ofxLedgerRe      = regexp.MustCompile(`(?is)<LEDGERBAL>(.*?)</LEDGERBAL>`)
	ofxDateRe        = regexp.MustCompile(`^([0-9]{4})([0-9]{2})([0-9]{2})`)
	// ofxFieldRe tem uma expressão para cada elemento folha lido.
	ofxFieldRe = func() map[string]*regexp.Regexp {
		res := map[string]*regexp.Regexp{}
		for _, name := range []string{"DTPOSTED", "TRNAMT", "NAME", "MEMO", "FITID", "BALAMT"} {
			res[name] = regexp.MustCompile(`(?i)<` + name + `>([^<\r\n]*)`)
		}
		return res
	}()
)

// ofxField devolve o valor de um elemento folha (<TRNAMT>-50.00). Serve para
// as duas versões do OFX: a 1.x (SGML, sem a marca de fechamento) e a 2.x (XML).
func ofxField(block, name string) string {
	if m := ofxFieldRe[name].FindStringSubmatch(block); m != nil {
		return strings.TrimSpace(m[1])
	}
	return ""
}

// ofxAmount lê um valor do OFX: com ponto ("-50.00") ou, em alguns bancos
// brasileiros, com vírgula ("-50,00").
func ofxAmount(raw string) (decimal.Decimal, error) {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, ",") && !strings.Contains(raw, ".") {
		raw = strings.ReplaceAll(raw, ",", ".")
	}
	return decimal.NewFromString(strings.TrimPrefix(raw, "+"))
}

// parseOFX lê as transações e o saldo final de um extrato OFX (conta
// corrente ou cartão de crédito). Um arquivo sem nenhuma transação é um erro:
// provavelmente não é um OFX.
func parseOFX(content string) (ofxStatement, error) {
	var st ofxStatement
	if !strings.Contains(strings.ToUpper(content), "<OFX>") {
		return st, fmt.Errorf("%w: o arquivo não é um extrato OFX (falta a marca <OFX>)", ErrInvalid)
	}
	blocks := ofxTransactionRe.FindAllStringSubmatch(content, -1)
	if len(blocks) > maxOFXEntries {
		return st, fmt.Errorf("%w: o extrato tem %d transações; o máximo é %d", ErrInvalid, len(blocks), maxOFXEntries)
	}
	// Quantas vezes já apareceu a mesma transação sem FITID: duas compras
	// iguais no mesmo dia são duas transações, e não uma repetida.
	seen := map[string]int{}
	for i, block := range blocks {
		body := block[1]
		date := ofxDateRe.FindStringSubmatch(ofxField(body, "DTPOSTED"))
		if date == nil {
			return st, fmt.Errorf("%w: a transação %d do extrato não tem uma data válida (DTPOSTED)", ErrInvalid, i+1)
		}
		amount, err := ofxAmount(ofxField(body, "TRNAMT"))
		if err != nil {
			return st, fmt.Errorf("%w: a transação %d do extrato não tem um valor válido (TRNAMT)", ErrInvalid, i+1)
		}
		// O OFX 2.x é XML: "&amp;" numa descrição é "&".
		name, memo := html.UnescapeString(ofxField(body, "NAME")), html.UnescapeString(ofxField(body, "MEMO"))
		e := ofxEntry{
			Date:        date[1] + "-" + date[2] + "-" + date[3],
			Amount:      amount.Round(2),
			Description: describeOFX(name, memo),
			ID:          ofxField(body, "FITID"),
		}
		if e.ID == "" || len(e.ID) > 255 {
			e.ID = "sem-fitid:" + derivedID(seen, "", e)
		}
		st.Entries = append(st.Entries, e)
	}
	if len(st.Entries) == 0 {
		return st, fmt.Errorf("%w: o extrato não tem nenhuma transação", ErrInvalid)
	}
	// Alguns bancos repetem o FITID (um número fixo, ou o mesmo documento em
	// lançamentos do mesmo dia). Um FITID repetido no arquivo não identifica a
	// transação: ela ganha um id calculado a partir dele, da data, do valor e
	// da descrição. Senão a segunda seria descartada como já importada.
	fitids := map[string]int{}
	for _, e := range st.Entries {
		fitids[e.ID]++
	}
	for i, e := range st.Entries {
		if fitids[e.ID] > 1 {
			st.Entries[i].ID = "fitid-repetido:" + derivedID(seen, e.ID, e)
		}
	}
	if m := ofxLedgerRe.FindStringSubmatch(content); m != nil {
		if balance, err := ofxAmount(ofxField(m[1], "BALAMT")); err == nil {
			balance = balance.Round(2)
			st.Balance = &balance
		}
	}
	return st, nil
}

// derivedID calcula um id estável para uma transação que o banco não
// identifica sozinha: o mesmo arquivo dá sempre os mesmos ids. seen conta as
// transações iguais, para que duas compras iguais no mesmo dia sejam duas.
func derivedID(seen map[string]int, fitid string, e ofxEntry) string {
	key := fitid + "|" + e.Date + "|" + e.Amount.String() + "|" + e.Description
	seen[key]++
	sum := sha256.Sum256(fmt.Appendf(nil, "%s|%d", key, seen[key]))
	return hex.EncodeToString(sum[:12])
}

// describeOFX junta o nome e o memorando da transação, sem repetir, no
// tamanho máximo de uma descrição.
func describeOFX(name, memo string) string {
	text := strings.TrimSpace(name)
	if memo != "" && !strings.EqualFold(memo, name) {
		text = strings.TrimSpace(text + " " + memo)
	}
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > maxDescription {
		text = string(runes[:maxDescription])
	}
	return text
}

// categoryRule põe numa categoria as transações cuja descrição tem uma das
// palavras.
type categoryRule struct {
	category string
	words    []string
}

// As regras de categoria dos lançamentos importados, na ordem em que são
// conferidas. A categoria pode ser trocada depois; o que não casa com nenhuma
// fica em "outros" (gasto) ou "outras receitas" (receita).
var (
	expenseRules = []categoryRule{
		{"financiamento", []string{"HABITACIONAL", "FINANCIAMENTO", "PRESTACAO"}},
		{"assinaturas", []string{"NETFLIX", "SPOTIFY", "PRIME VIDEO", "DISNEY", "YOUTUBE", "ICLOUD", "GOOGLE ONE", "HBO", "GLOBOPLAY"}},
		{"mercado", []string{"SUPERMERC", "MERCADO", "ATACAD", "ASSAI", "CARREFOUR", "ANGELONI", "GIASSI", "FORT ATACADISTA"}},
		{"alimentação", []string{"IFOOD", "RESTAUR", "LANCHONETE", "PADARIA", "PIZZA", "BURGER", "MCDONALDS", "CAFE"}},
		{"transporte", []string{"UBER", "99APP", "99 TAXI", "POSTO", "COMBUSTIV", "SHELL", "IPIRANGA", "ESTAPAR", "PEDAGIO", "SEM PARAR"}},
		{"saúde", []string{"FARMACIA", "DROGARIA", "DROGASIL", "RAIA", "PANVEL", "HOSPITAL", "CLINICA", "UNIMED", "LABORATORIO"}},
		{"moradia", []string{"ALUGUEL", "CONDOMINIO", "ENERGIA", "CELESC", "COPEL", "CEMIG", "ENEL", "SANEAMENTO", "CASAN", "SABESP", "SAMAE", "INTERNET", "VIVO", "CLARO", "TIM "}},
		{"impostos", []string{"IOF", "IPTU", "IPVA", "DARF", "TARIFA"}},
	}
	incomeRules = []categoryRule{
		{"salário", []string{"SALARIO", "FOLHA", "PROVENTO", "PAGTO SAL", "PAG SALARIO"}},
		{"rendimentos", []string{"RENDIMENTO", "JUROS", "DIVIDENDO", "REMUNERACAO"}},
	}
	withoutAccents = strings.NewReplacer(
		"Á", "A", "À", "A", "Ã", "A", "Â", "A", "É", "E", "Ê", "E", "Í", "I",
		"Ó", "O", "Ô", "O", "Õ", "O", "Ú", "U", "Ç", "C")
)

// categorize escolhe a categoria de um lançamento importado pela descrição.
func categorize(kind, description string) string {
	text := withoutAccents.Replace(strings.ToUpper(description))
	rules, fallback := expenseRules, "outros"
	if kind == kindIncome {
		rules, fallback = incomeRules, "outras receitas"
	}
	for _, rule := range rules {
		for _, word := range rule.words {
			if strings.Contains(text, word) {
				return rule.category
			}
		}
	}
	return fallback
}
