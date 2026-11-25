package envelope_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
)

const (
	orderID   = "0193a1c4-71aa-7c41-9f0a-3b5d2e8c1f77"
	accountID = "0193a1c4-0000-7000-8000-000000000001"
)

func validRequest() messages.OrderExecutionRequestedV1 {
	amount := "100.00"
	return messages.OrderExecutionRequestedV1{
		OrderID:   orderID,
		AccountID: accountID,
		Symbol:    "BTC",
		Side:      messages.OrderExecutionRequestedV1SideBuy,
		Amount:    &amount,
		ExpiresAt: time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC),
	}
}

func TestNewCreatesAValidEnvelope(t *testing.T) {
	env, err := envelope.Default.New("order.execution.requested", 1, orderID, validRequest())
	require.NoError(t, err)

	assert.Equal(t, 7, int(env.MessageID.Version()), "messageId deve ser UUID v7")
	assert.Equal(t, orderID, env.CorrelationID)
	assert.Equal(t, "cmd.order.execution.requested", env.Subject)
	assert.WithinDuration(t, time.Now(), env.OccurredAt, 5*time.Second)
}

func TestParseRoundTrip(t *testing.T) {
	env, err := envelope.Default.New("order.execution.requested", 1, orderID, validRequest())
	require.NoError(t, err)
	raw, err := json.Marshal(env)
	require.NoError(t, err)

	parsed, err := envelope.Default.Parse(raw)
	require.NoError(t, err)
	assert.Equal(t, env.MessageID, parsed.MessageID)
	assert.Equal(t, env.Subject, parsed.Subject)

	payload, err := envelope.Decode[messages.OrderExecutionRequestedV1](parsed)
	require.NoError(t, err)
	assert.Equal(t, "100.00", *payload.Amount)
	assert.NotContains(t, string(raw), "Subject", "o subject não vai no JSON")
}

func TestNewRejectsInvalidPayload(t *testing.T) {
	cases := map[string]func(*messages.OrderExecutionRequestedV1){
		"compra sem amount":     func(p *messages.OrderExecutionRequestedV1) { p.Amount = nil },
		"amount como número":    func(p *messages.OrderExecutionRequestedV1) { v := "cem"; p.Amount = &v },
		"amount com 3 decimais": func(p *messages.OrderExecutionRequestedV1) { v := "1.234"; p.Amount = &v },
		"orderId não é uuid":    func(p *messages.OrderExecutionRequestedV1) { p.OrderID = "abc" },
		"side desconhecido":     func(p *messages.OrderExecutionRequestedV1) { p.Side = "hold" },
		"símbolo minúsculo":     func(p *messages.OrderExecutionRequestedV1) { p.Symbol = "btc" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			payload := validRequest()
			mutate(&payload)
			_, err := envelope.Default.New("order.execution.requested", 1, orderID, payload)
			assert.ErrorIs(t, err, envelope.ErrInvalid)
		})
	}
}

func TestParseRejectsBrokenEnvelopes(t *testing.T) {
	cases := map[string]string{
		"não é JSON":          `{"messageId":`,
		"sem messageId":       `{"correlationId":"c","type":"order.executed","version":1,"occurredAt":"2026-11-13T12:00:00Z","payload":{}}`,
		"campo extra":         `{"messageId":"0193a1c4-7e2b-7c41-9f0a-3b5d2e8c1f77","correlationId":"c","type":"order.executed","version":1,"occurredAt":"2026-11-13T12:00:00Z","payload":{},"extra":1}`,
		"occurredAt inválido": `{"messageId":"0193a1c4-7e2b-7c41-9f0a-3b5d2e8c1f77","correlationId":"c","type":"order.executed","version":1,"occurredAt":"ontem","payload":{}}`,
		"payload vazio":       `{"messageId":"0193a1c4-7e2b-7c41-9f0a-3b5d2e8c1f77","correlationId":"c","type":"order.executed","version":1,"occurredAt":"2026-11-13T12:00:00Z","payload":{}}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := envelope.Default.Parse([]byte(raw))
			assert.ErrorIs(t, err, envelope.ErrInvalid)
		})
	}
}

func TestParseRejectsUnknownTypeAndVersion(t *testing.T) {
	for _, raw := range []string{
		`{"messageId":"0193a1c4-7e2b-7c41-9f0a-3b5d2e8c1f77","correlationId":"c","type":"order.teleported","version":1,"occurredAt":"2026-11-13T12:00:00Z","payload":{}}`,
		`{"messageId":"0193a1c4-7e2b-7c41-9f0a-3b5d2e8c1f77","correlationId":"c","type":"order.executed","version":99,"occurredAt":"2026-11-13T12:00:00Z","payload":{}}`,
	} {
		_, err := envelope.Default.Parse([]byte(raw))
		assert.ErrorIs(t, err, envelope.ErrUnknownType)
	}
}

func TestSubjectsFollowTheKind(t *testing.T) {
	want := map[string]string{
		"order.execution.requested": "cmd.order.execution.requested",
		"order.reversal.requested":  "cmd.order.reversal.requested",
		"order.executed":            "evt.order.executed",
		"order.failed":              "evt.order.failed",
		"order.compensated":         "evt.order.compensated",
		"order.reversed":            "evt.order.reversed",
	}
	for msgType, subject := range want {
		got, err := envelope.Default.Subject(msgType)
		require.NoError(t, err, msgType)
		assert.Equal(t, subject, got)
	}
	_, err := envelope.Default.Subject("order.teleported")
	assert.ErrorIs(t, err, envelope.ErrUnknownType)
}

// Versões incompatíveis convivem em assuntos diferentes (ADR-038): a v1 no
// assunto do tipo, a v2 em "<assunto>.v2". Quem consome uma não recebe a outra.
func TestEachVersionHasItsOwnSubject(t *testing.T) {
	v1, err := envelope.Default.SubjectFor("order.executed", 1)
	require.NoError(t, err)
	assert.Equal(t, "evt.order.executed", v1)
	v2, err := envelope.Default.SubjectFor("order.executed", 2)
	require.NoError(t, err)
	assert.Equal(t, "evt.order.executed.v2", v2)
	_, err = envelope.Default.SubjectFor("order.executed", 9)
	assert.ErrorIs(t, err, envelope.ErrUnknownType)

	env, err := envelope.Default.New("order.executed", 2, orderID, messages.OrderExecutedV2{
		OrderID: orderID, AccountID: accountID, Symbol: "BTC", Side: messages.OrderExecutedV2SideBuy,
		Quantity: "0.00026", Price: "378000.00", Amount: "99.90", Fee: "0.10", Currency: "BRL", Total: "100.00",
		ExchangeOrderID: "ex-1", ExecutedAt: time.Now().UTC(),
	})
	require.NoError(t, err)
	assert.Equal(t, "evt.order.executed.v2", env.Subject)

	// A v1 não aceita os campos novos: é por isso que a v2 é outra versão.
	raw, err := json.Marshal(env)
	require.NoError(t, err)
	var asV1 map[string]any
	require.NoError(t, json.Unmarshal(raw, &asV1))
	asV1["version"] = 1
	raw, err = json.Marshal(asV1)
	require.NoError(t, err)
	_, err = envelope.Default.Parse(raw)
	assert.ErrorIs(t, err, envelope.ErrInvalid)
}

// O contrato de transaction.recorded depende do tipo do lançamento: receita e
// gasto precisam de categoria; as pontas de uma transferência, do transferId.
func TestTransactionRecordedDependsOnTheKind(t *testing.T) {
	category, transferID := "mercado", orderID
	entry := func(kind messages.TransactionRecordedV1Kind) messages.TransactionRecordedV1 {
		return messages.TransactionRecordedV1{
			TransactionID:  orderID,
			AccountID:      accountID,
			Kind:           kind,
			Amount:         "59.90",
			OccurredOn:     "2026-11-16",
			AccountVersion: 2,
			RecordedAt:     time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC),
		}
	}

	expense := entry(messages.TransactionRecordedV1KindExpense)
	_, err := envelope.Default.New("transaction.recorded", 1, orderID, expense)
	require.ErrorIs(t, err, envelope.ErrInvalid, "gasto sem categoria")
	expense.Category = &category
	_, err = envelope.Default.New("transaction.recorded", 1, orderID, expense)
	require.NoError(t, err)

	leg := entry(messages.TransactionRecordedV1KindTransferOut)
	_, err = envelope.Default.New("transaction.recorded", 1, orderID, leg)
	require.ErrorIs(t, err, envelope.ErrInvalid, "transferência sem transferId")
	leg.TransferID = &transferID
	_, err = envelope.Default.New("transaction.recorded", 1, orderID, leg)
	require.NoError(t, err)
}
