// Package reversal desfaz na corretora uma execução que chegou tarde demais.
//
// Quando o resultado de uma ordem chega depois que o Core já a compensou, o
// Core pede o estorno: o Trading Engine faz a operação contrária, com a mesma
// quantidade, ao preço do momento, e publica a diferença (ADR-010).
package reversal

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/inbox"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/outbox"
	"github.com/jesseantonio/personal-wealth-manager/services/trading/internal/exchange"
)

// Service consome order.reversal.requested.
type Service struct {
	exchange *exchange.Client
	reg      *envelope.Registry
	log      *slog.Logger
}

// New cria o serviço.
func New(client *exchange.Client, reg *envelope.Registry, log *slog.Logger) *Service {
	return &Service{exchange: client, reg: reg, log: log}
}

// clientOrderID é o id do estorno na corretora. É fixo para a ordem, então
// repetir a chamada devolve o mesmo estorno, sem vender (ou comprar) duas vezes.
func clientOrderID(orderID string) string {
	return orderID + "-rev"
}

// Prepare faz na corretora a operação contrária à da ordem e devolve a função
// que grava o estorno e o order.reversed.
//
// Se a corretora falha, o erro volta para o consumidor, que tenta de novo.
// Não existe "desistir" de um estorno: depois da última tentativa a mensagem
// vai para a DLQ, e a ordem fica em reversal_requested até alguém resolver.
func (s *Service) Prepare(ctx context.Context, msg inbox.Message) (inbox.HandlerFunc, error) {
	p, err := envelope.Decode[messages.OrderReversalRequestedV1](msg.Envelope)
	if err != nil {
		return nil, err
	}
	log := s.log.With(msg.LogAttrs()...).With("orderId", p.OrderID)

	// Compra se desfaz vendendo; venda, comprando a mesma quantidade.
	side := "sell"
	if p.Side == messages.OrderReversalRequestedV1SideSell {
		side = "buy"
	}
	log.Info("estornando a ordem na corretora", "side", side, "quantity", p.Quantity, "attempt", msg.Attempt)
	result, raw, err := s.exchange.Execute(ctx, exchange.OrderRequest{
		ClientOrderID: clientOrderID(p.OrderID),
		Symbol:        p.Symbol,
		Side:          side,
		Quantity:      &p.Quantity,
	})
	if err != nil {
		return nil, fmt.Errorf("estornando a ordem %s: %w", p.OrderID, err)
	}

	return func(ctx context.Context, tx pgx.Tx, msg inbox.Message) error {
		// O resultado é o que sobrou (ou faltou) depois de ida e volta, com as
		// duas taxas. Para uma compra: o que a venda rendeu menos o que a
		// compra custou. Para uma venda: o que a venda rendeu menos o que a
		// recompra custou.
		inserted, err := tx.Exec(ctx, `
			INSERT INTO reversal (order_id, exchange_order_id, side, quantity, price, amount, fee,
			                      result, exchange_response, reversed_at)
			SELECT e.order_id, $2, $3, $4::numeric, $5::numeric, $6::numeric, $7::numeric,
			       CASE WHEN e.side = 'buy'
			            THEN ($6::numeric - $7::numeric) - (e.amount + e.fee)
			            ELSE (e.amount - e.fee) - ($6::numeric + $7::numeric)
			       END,
			       $8, $9
			  FROM execution e
			 WHERE e.order_id = $1
			ON CONFLICT (order_id) DO NOTHING`,
			p.OrderID, result.ExchangeOrderID, side, result.Quantity, result.Price,
			result.Amount, result.Fee, raw, result.ExecutedAt)
		if err != nil {
			return err
		}

		var outcome, originalPrice string
		err = tx.QueryRow(ctx, `
			SELECT r.result::text, trim_scale(e.price)::text
			  FROM reversal r JOIN execution e USING (order_id)
			 WHERE r.order_id = $1`, p.OrderID).Scan(&outcome, &originalPrice)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("estorno da ordem %s: a execução original não está registrada", p.OrderID)
		}
		if err != nil {
			return err
		}
		if inserted.RowsAffected() == 0 {
			// Outra réplica registrou o mesmo estorno enquanto esta esperava a corretora.
			log.Warn("estorno registrado por outra réplica; nada a fazer")
			return nil
		}

		out, err := s.reg.New("order.reversed", 1, msg.CorrelationID, messages.OrderReversedV1{
			OrderID:         p.OrderID,
			AccountID:       p.AccountID,
			Symbol:          p.Symbol,
			Side:            messages.OrderReversedV1Side(p.Side),
			Quantity:        result.Quantity,
			OriginalPrice:   originalPrice,
			ReversalPrice:   result.Price,
			Result:          outcome,
			Fee:             result.Fee,
			ExchangeOrderID: result.ExchangeOrderID,
			ReversedAt:      result.ExecutedAt,
		})
		if err != nil {
			return err
		}
		if err := outbox.Write(ctx, tx, out); err != nil {
			return err
		}
		log.Info("ordem estornada na corretora",
			"exchangeOrderId", result.ExchangeOrderID, "originalPrice", originalPrice,
			"reversalPrice", result.Price, "result", outcome)
		return nil
	}, nil
}
