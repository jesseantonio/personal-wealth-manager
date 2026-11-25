//go:build integration

package apitest

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sgmlStatement é um extrato OFX 1.x (SGML), como os bancos brasileiros
// exportam: os elementos folha não fecham.
const sgmlStatement = `OFXHEADER:100
DATA:OFXSGML
VERSION:102
CHARSET:1252

<OFX>
<BANKMSGSRSV1><STMTTRNRS><STMTRS>
<CURDEF>BRL
<BANKTRANLIST>
<DTSTART>20261101
<DTEND>20261115
<STMTTRN>
<TRNTYPE>DEBIT
<DTPOSTED>20261103120000[-3:BRT]
<TRNAMT>-89.90
<FITID>2026110300001
<MEMO>COMPRA SUPERMERCADO ANGELONI
</STMTTRN>
<STMTTRN>
<TRNTYPE>CREDIT
<DTPOSTED>20261105
<TRNAMT>6240.50
<FITID>2026110500002
<MEMO>CREDITO SALARIO EMPRESA X
</STMTTRN>
<STMTTRN>
<TRNTYPE>DEBIT
<DTPOSTED>20261110
<TRNAMT>-2150,37
<FITID>2026111000003
<NAME>CAIXA
<MEMO>PRESTACAO HABITACIONAL
</STMTTRN>
<STMTTRN>
<TRNTYPE>OTHER
<DTPOSTED>20261111
<TRNAMT>0.00
<FITID>2026111100004
<MEMO>AJUSTE
</STMTTRN>
</BANKTRANLIST>
<LEDGERBAL><BALAMT>5000.23<DTASOF>20261115</LEDGERBAL>
</STMTRS></STMTTRNRS></BANKMSGSRSV1>
</OFX>
`

func TestImportOFXRecordsEachTransactionOnce(t *testing.T) {
	a := newAPI(t)
	checking := a.funded("checking", "1000.00")

	status, out := a.call("POST", "/api/accounts/"+checking+"/imports",
		body{"content": sgmlStatement, "fileName": "extrato.ofx"})
	require.Equal(t, http.StatusOK, status, "%v", out)
	assert.EqualValues(t, 3, out["imported"])
	assert.EqualValues(t, 0, out["duplicates"])
	assert.EqualValues(t, 1, out["skipped"], "o lançamento de valor zero")
	assert.Equal(t, "5000.23", out["available"], "1000 + 6240.50 - 89.90 - 2150.37")
	assert.Equal(t, "5000.23", out["bankBalance"], "e bate com o saldo do banco")

	transactions := out["transactions"].([]any)
	categories := map[string]string{}
	for _, raw := range transactions {
		tr := raw.(map[string]any)
		categories[tr["description"].(string)] = tr["kind"].(string) + ":" + tr["category"].(string)
	}
	assert.Equal(t, map[string]string{
		"COMPRA SUPERMERCADO ANGELONI": "expense:mercado",
		"CREDITO SALARIO EMPRESA X":    "income:salário",
		"CAIXA PRESTACAO HABITACIONAL": "expense:financiamento",
	}, categories)
	assert.Equal(t, "2026-11-03", transactions[0].(map[string]any)["occurredOn"], "na ordem das datas")

	// O mesmo extrato de novo: nada muda, nada é publicado.
	before := len(a.events())
	status, out = a.call("POST", "/api/accounts/"+checking+"/imports", body{"content": sgmlStatement})
	require.Equal(t, http.StatusOK, status, "%v", out)
	assert.EqualValues(t, 0, out["imported"])
	assert.EqualValues(t, 3, out["duplicates"])
	assert.Equal(t, "5000.23", out["available"])
	assert.Len(t, a.events(), before)

	// Cada lançamento importado publicou o balance.updated e o transaction.recorded.
	assert.Equal(t, 3, a.count(`SELECT count(*) FROM outbox WHERE subject = 'evt.transaction.recorded'
	                               AND envelope->>'correlationId' <> envelope->'payload'->>'transactionId'`))
	assert.Equal(t, 3, a.count(`SELECT count(*) FROM cash_transaction WHERE external_id IS NOT NULL`))
}

// No mesmo dia, a entrada vem antes da saída: o gasto pago com o salário do
// dia cabe no saldo.
func TestImportOFXAppliesCreditsBeforeDebitsOfTheSameDay(t *testing.T) {
	a := newAPI(t)
	checking := a.account("checking")
	content := `<OFX><STMTTRN><DTPOSTED>20261105<TRNAMT>-500.00<FITID>a</STMTTRN>
<STMTTRN><DTPOSTED>20261105<TRNAMT>800.00<FITID>b</STMTTRN></OFX>`
	status, out := a.call("POST", "/api/accounts/"+checking+"/imports", body{"content": content})
	require.Equal(t, http.StatusOK, status, "%v", out)
	assert.Equal(t, "300.00", out["available"])
}

// Ou tudo entra, ou nada: um gasto sem saldo recusa a importação inteira.
func TestImportOFXWithoutFundsChangesNothing(t *testing.T) {
	a := newAPI(t)
	checking := a.funded("checking", "100.00")
	before := len(a.events())
	content := `<OFX><STMTTRN><DTPOSTED>20261102<TRNAMT>50.00<FITID>1</STMTTRN>
<STMTTRN><DTPOSTED>20261103<TRNAMT>-500.00<FITID>2<MEMO>LOJA</STMTTRN></OFX>`

	status, out := a.call("POST", "/api/accounts/"+checking+"/imports", body{"content": content})
	assert.Equal(t, http.StatusConflict, status, "%v", out)
	assert.Contains(t, out["error"], "2026-11-03")
	available, _, _ := a.balance(checking)
	assert.Equal(t, "100.00", available)
	assert.Len(t, a.events(), before)
}

func TestImportXMLStatementWithoutFITID(t *testing.T) {
	a := newAPI(t)
	card := a.account("credit_card")
	// OFX 2.x (XML), de cartão de crédito, sem FITID: duas compras iguais no
	// mesmo dia são duas compras.
	content := `<?xml version="1.0"?><OFX><CREDITCARDMSGSRSV1><CCSTMTTRNRS><CCSTMTRS><BANKTRANLIST>
<STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20261104</DTPOSTED><TRNAMT>-30.00</TRNAMT><NAME>UBER TRIP</NAME></STMTTRN>
<STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20261104</DTPOSTED><TRNAMT>-30.00</TRNAMT><NAME>UBER TRIP</NAME></STMTTRN>
</BANKTRANLIST></CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1></OFX>`

	status, out := a.call("POST", "/api/accounts/"+card+"/imports", body{"content": content})
	require.Equal(t, http.StatusOK, status, "%v", out)
	assert.EqualValues(t, 2, out["imported"])
	assert.Equal(t, "-60.00", out["available"], "o cartão fica negativo, dentro do limite")
	assert.Nil(t, out["bankBalance"])
	tr := out["transactions"].([]any)[0].(map[string]any)
	assert.Equal(t, "transporte", tr["category"])

	status, out = a.call("POST", "/api/accounts/"+card+"/imports", body{"content": content})
	require.Equal(t, http.StatusOK, status, "%v", out)
	assert.EqualValues(t, 2, out["duplicates"], "o id calculado é o mesmo na segunda vez")
}

func TestImportRefusesWhatIsNotAStatement(t *testing.T) {
	a := newAPI(t)
	checking := a.account("checking")
	fgts := a.account("fgts")
	for name, content := range map[string]string{
		"texto qualquer":     "data;valor\n2026-11-01;10",
		"OFX sem transações": "<OFX><BANKTRANLIST></BANKTRANLIST></OFX>",
		"data inválida":      "<OFX><STMTTRN><DTPOSTED>ontem<TRNAMT>1.00</STMTTRN></OFX>",
		"valor inválido":     "<OFX><STMTTRN><DTPOSTED>20261101<TRNAMT>dez</STMTTRN></OFX>",
	} {
		status, out := a.call("POST", "/api/accounts/"+checking+"/imports", body{"content": content})
		assert.Equal(t, http.StatusUnprocessableEntity, status, "%s: %v", name, out)
	}
	status, _ := a.call("POST", "/api/accounts/"+fgts+"/imports", body{"content": sgmlStatement})
	assert.Equal(t, http.StatusUnprocessableEntity, status, "o FGTS não tem extrato")
	status, _ = a.call("POST", "/api/accounts/"+unknownID+"/imports", body{"content": sgmlStatement})
	assert.Equal(t, http.StatusNotFound, status)
}

// Alguns bancos repetem o FITID: as duas transações entram, e a segunda
// importação continua não duplicando nada.
func TestImportOFXWithARepeatedFITID(t *testing.T) {
	a := newAPI(t)
	checking := a.funded("checking", "1000.00")
	content := `<OFX><STMTTRN><DTPOSTED>20261103<TRNAMT>-10.00<FITID>000000<MEMO>PADARIA</STMTTRN>
<STMTTRN><DTPOSTED>20261103<TRNAMT>-25.00<FITID>000000<MEMO>FARMACIA &amp; CIA</STMTTRN></OFX>`

	status, out := a.call("POST", "/api/accounts/"+checking+"/imports", body{"content": content})
	require.Equal(t, http.StatusOK, status, "%v", out)
	assert.EqualValues(t, 2, out["imported"])
	assert.Equal(t, "965.00", out["available"])
	assert.Equal(t, "FARMACIA & CIA", out["transactions"].([]any)[1].(map[string]any)["description"])

	status, out = a.call("POST", "/api/accounts/"+checking+"/imports", body{"content": content})
	require.Equal(t, http.StatusOK, status, "%v", out)
	assert.EqualValues(t, 2, out["duplicates"])
}
