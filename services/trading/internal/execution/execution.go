// Package execution executa as ordens pedidas pelo Core na corretora e
// publica o resultado: order.executed ou order.failed.
package execution

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/inbox"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/outbox"
	"github.com/jesseantonio/personal-wealth-manager/services/trading/internal/exchange"
	"github.com/jesseantonio/personal-wealth-manager/services/trading/internal/notes"
)

// Service consome order.execution.requested.
type Service struct {
	exchange *exchange.Client
	reg      *envelope.Registry
	log      *slog.Logger
}

// New cria o serviço.
func New(client *exchange.Client, reg *envelope.Registry, log *slog.Logger) *Service {
	return &Service{exchange: client, reg: reg, log: log}
}

// Prepare chama a corretora, fora da transação, e devolve a função que grava
// o resultado: a execução com o order.executed, ou o order.failed.
//
// Três camadas garantem um efeito só (R1), mesmo com reentrega ou com a
// réplica morrendo no meio:
//   - a inbox descarta a mesma mensagem entregue de novo, antes mesmo de a
//     corretora ser chamada (inbox.HandlePrepared);
//   - a corretora devolve a mesma execução para o mesmo clientOrderId, então
//     chamar de novo depois de uma queda não compra duas vezes;
//   - a chave primária de execution impede dois registros da mesma ordem.
//
// O que acontece quando a corretora falha:
//   - ela recusou o pedido: order.failed na hora, porque tentar de novo não
//     muda a resposta;
//   - ela não respondeu: o erro volta para o consumidor, que tenta de novo
//     com espera crescente. Na última tentativa, order.failed;
//   - o prazo da ordem venceu: nada de executar agora. Só se pergunta à
//     corretora se uma tentativa anterior chegou a ser executada. Se chegou,
//     o order.executed sai mesmo atrasado, e o Core pede o estorno. Se não,
//     order.failed.
func (s *Service) Prepare(ctx context.Context, msg inbox.Message) (inbox.HandlerFunc, error) {
	p, err := envelope.Decode[messages.OrderExecutionRequestedV1](msg.Envelope)
	if err != nil {
		return nil, err
	}
	log := s.log.With(msg.LogAttrs()...).With("orderId", p.OrderID)

	var (
		result exchange.Execution
		raw    []byte
	)
	if time.Now().After(p.ExpiresAt) {
		result, raw, err = s.exchange.Find(ctx, p.OrderID)
		if errors.Is(err, exchange.ErrNotFound) {
			return s.failed(p, messages.OrderFailedV1ReasonExpired, "o prazo da ordem venceu antes da execução"), nil
		}
	} else {
		log.Info("executando a ordem na corretora", "attempt", msg.Attempt)
		result, raw, err = s.exchange.Execute(ctx, exchange.OrderRequest{
			ClientOrderID: p.OrderID,
			Symbol:        p.Symbol,
			Side:          string(p.Side),
			Amount:        p.Amount,
			Quantity:      p.Quantity,
		})
		if errors.Is(err, exchange.ErrRejected) {
			return s.failed(p, messages.OrderFailedV1ReasonExchangeRejected, err.Error()), nil
		}
	}
	if err != nil {
		// Desistir é decisão desta tentativa, e não de um serviço que está parando.
		if msg.LastAttempt && ctx.Err() == nil {
			return s.failed(p, messages.OrderFailedV1ReasonExchangeUnavailable, err.Error()), nil
		}
		return nil, fmt.Errorf("executando a ordem %s: %w", p.OrderID, err)
	}
	return s.executed(p, result, raw), nil
}

// executed grava a execução e o order.executed, na transação da inbox.
func (s *Service) executed(p messages.OrderExecutionRequestedV1, result exchange.Execution, raw []byte) inbox.HandlerFunc {
	return func(ctx context.Context, tx pgx.Tx, msg inbox.Message) error {
		log := s.log.With(msg.LogAttrs()...).With("orderId", p.OrderID)

		inserted, err := tx.Exec(ctx, `
			INSERT INTO execution (order_id, account_id, symbol, side, exchange_order_id,
			                       quantity, price, amount, fee, exchange_response, executed_at)
			VALUES ($1, $2, $3, $4, $5, $6::numeric, $7::numeric, $8::numeric, $9::numeric, $10, $11)
			ON CONFLICT (order_id) DO NOTHING`,
			p.OrderID, p.AccountID, p.Symbol, string(p.Side), result.ExchangeOrderID,
			result.Quantity, result.Price, result.Amount, result.Fee, raw, result.ExecutedAt)
		if err != nil {
			return err
		}
		if inserted.RowsAffected() == 0 {
			// Outra réplica registrou a mesma ordem enquanto esta esperava a corretora.
			log.Warn("ordem registrada por outra réplica; nada a fazer")
			return nil
		}

		// A nota sobe depois, pelo consumidor deste mesmo evento (pacote notes).
		// A chave já vai no evento, porque só depende do id da ordem.
		noteKey := notes.Key(p.OrderID)
		out, err := s.reg.New("order.executed", 1, msg.CorrelationID, messages.OrderExecutedV1{
			OrderID:         p.OrderID,
			AccountID:       p.AccountID,
			Symbol:          p.Symbol,
			Side:            messages.OrderExecutedV1Side(p.Side),
			Quantity:        result.Quantity,
			Price:           result.Price,
			Amount:          result.Amount,
			Fee:             result.Fee,
			ExchangeOrderID: result.ExchangeOrderID,
			NoteKey:         &noteKey,
			ExecutedAt:      result.ExecutedAt,
		})
		if err != nil {
			return err
		}
		if err := outbox.Write(ctx, tx, out); err != nil {
			return err
		}
		// A v2 sai ao lado da v1, na mesma transação, num assunto próprio
		// (ADR-038): os consumidores da v1 continuam como estão.
		v2, err := executedV2(p, result, noteKey, msg.CorrelationID, s.reg)
		if err != nil {
			return err
		}
		if err := outbox.Write(ctx, tx, v2); err != nil {
			return err
		}

		log.Info("ordem executada na corretora",
			"exchangeOrderId", result.ExchangeOrderID, "quantity", result.Quantity,
			"price", result.Price, "amount", result.Amount, "fee", result.Fee)
		return nil
	}
}

// failed grava o order.failed, na transação da inbox. É o que faz o Core
// liberar a reserva (compensação).
func (s *Service) failed(p messages.OrderExecutionRequestedV1, reason messages.OrderFailedV1Reason, detail string) inbox.HandlerFunc {
	// Em caracteres, e não em bytes: o corte nunca cai no meio de um acento.
	const maxDetail = 300
	if runes := []rune(detail); len(runes) > maxDetail {
		detail = string(runes[:maxDetail])
	}
	return func(ctx context.Context, tx pgx.Tx, msg inbox.Message) error {
		out, err := s.reg.New("order.failed", 1, msg.CorrelationID, messages.OrderFailedV1{
			OrderID:   p.OrderID,
			AccountID: p.AccountID,
			Symbol:    p.Symbol,
			Side:      messages.OrderFailedV1Side(p.Side),
			Reason:    reason,
			Detail:    &detail,
			Attempts:  msg.Attempt,
			FailedAt:  time.Now().UTC().Truncate(time.Millisecond),
		})
		if err != nil {
			return err
		}
		if err := outbox.Write(ctx, tx, out); err != nil {
			return err
		}
		s.log.With(msg.LogAttrs()...).Warn("ordem não executada; o Core vai liberar a reserva",
			"orderId", p.OrderID, "reason", reason, "attempts", msg.Attempt, "detail", detail)
		return nil
	}
}

// executedV2 monta o order.executed v2 (ADR-038): o mesmo da v1, mais a moeda
// e o total que a ordem movimentou na conta, com a taxa.
func executedV2(
	p messages.OrderExecutionRequestedV1, result exchange.Execution, noteKey, correlationID string, reg *envelope.Registry,
) (envelope.Envelope, error) {
	amount, err := decimal.NewFromString(result.Amount)
	if err != nil {
		return envelope.Envelope{}, fmt.Errorf("valor da execução ilegível: %w", err)
	}
	fee, err := decimal.NewFromString(result.Fee)
	if err != nil {
		return envelope.Envelope{}, fmt.Errorf("taxa da execução ilegível: %w", err)
	}
	// Na compra, a taxa sai junto com o valor; na venda, sai do que entra.
	total := amount.Add(fee)
	if p.Side == messages.OrderExecutionRequestedV1SideSell {
		total = amount.Sub(fee)
	}
	return reg.New("order.executed", 2, correlationID, messages.OrderExecutedV2{
		OrderID:         p.OrderID,
		AccountID:       p.AccountID,
		Symbol:          p.Symbol,
		Side:            messages.OrderExecutedV2Side(p.Side),
		Quantity:        result.Quantity,
		Price:           result.Price,
		Amount:          result.Amount,
		Fee:             result.Fee,
		Currency:        "BRL",
		Total:           total.StringFixed(2),
		ExchangeOrderID: result.ExchangeOrderID,
		NoteKey:         &noteKey,
		ExecutedAt:      result.ExecutedAt,
	})
}
