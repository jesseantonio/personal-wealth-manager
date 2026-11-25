package orders

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/inbox"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/outbox"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/balance"
)

// As transições da saga, depois que a ordem foi reservada:
//
//	reserved            + order.executed  -> executed
//	reserved            + order.failed    -> compensated
//	reserved            + prazo vencido   -> compensated
//	compensated         + order.executed  -> reversal_requested (a execução chegou tarde)
//	reversal_requested  + order.reversed  -> reversed
//
// Qualquer outra combinação é ignorada com um aviso no log, e nunca vira
// erro: o NATS não garante a ordem das mensagens, e uma mensagem atrasada
// (um order.failed depois do prazo, por exemplo) não é um defeito.
//
// Todo handler roda na transação da inbox: uma entrega repetida da mesma
// mensagem nem chega aqui. E todo handler começa travando a linha da ordem,
// então o prazo e uma mensagem nunca decidem a mesma ordem ao mesmo tempo.

// order é a linha da ordem, travada para a transação.
type order struct {
	id, accountID, assetID uuid.UUID
	symbol, side, status   string
	// Na compra só amount tem valor; na venda, só quantity.
	amount, quantity *string
}

// lockOrder lê e trava a ordem. id é um UUID ou o texto dele.
func lockOrder(ctx context.Context, tx pgx.Tx, id any) (order, error) {
	var o order
	err := tx.QueryRow(ctx, `
		SELECT o.id, o.account_id, o.asset_id, a.symbol, o.side, o.status, o.amount::text, trim_scale(o.quantity)::text
		  FROM orders o
		  JOIN asset a ON a.id = o.asset_id
		 WHERE o.id = $1
		   FOR UPDATE OF o`, id).
		Scan(&o.id, &o.accountID, &o.assetID, &o.symbol, &o.side, &o.status, &o.amount, &o.quantity)
	return o, err
}

// lockFor trava a ordem de que a mensagem fala. Se a ordem não existe, deixa
// um aviso no log e devolve ok = false, sem erro: a mensagem é confirmada sem
// efeito, porque tentar de novo não faria a ordem aparecer.
func lockFor(ctx context.Context, tx pgx.Tx, log *slog.Logger, msgType, orderID string) (o order, ok bool, err error) {
	o, err = lockOrder(ctx, tx, orderID)
	if errors.Is(err, pgx.ErrNoRows) {
		log.Warn(msgType + " de uma ordem desconhecida; ignorado")
		return order{}, false, nil
	}
	return o, err == nil, err
}

// OnExecuted aplica um order.executed.
//
// Na ordem ainda reservada, é o caminho feliz: a reserva é baixada e o saldo
// e a posição são atualizados. Na ordem já compensada, a execução chegou
// tarde: o Core não mexe em saldo nem em posição, e pede ao Trading Engine que
// desfaça a operação na corretora (cenário F7).
func (s *Service) OnExecuted(ctx context.Context, tx pgx.Tx, msg inbox.Message) error {
	p, err := envelope.Decode[messages.OrderExecutedV1](msg.Envelope)
	if err != nil {
		return err
	}
	log := s.log.With(msg.LogAttrs()...).With("orderId", p.OrderID)

	o, ok, err := lockFor(ctx, tx, log, msg.Type, p.OrderID)
	if !ok {
		return err
	}

	switch o.status {
	case StatusReserved:
		if o.side == sideBuy {
			err = s.settleBuy(ctx, tx, o, p)
		} else {
			err = s.settleSell(ctx, tx, o, p)
		}
		if err != nil {
			return err
		}
		if err := finish(ctx, tx, o, StatusExecuted, p, &msg.MessageID, nil); err != nil {
			return err
		}
		log.Info("ordem executada", "quantity", p.Quantity, "price", p.Price, "amount", p.Amount, "fee", p.Fee)
		return nil

	case StatusCompensated:
		late := "late_execution"
		if err := finish(ctx, tx, o, StatusReversalRequested, p, &msg.MessageID, &late); err != nil {
			return err
		}
		out, err := s.reg.New("order.reversal.requested", 1, msg.CorrelationID, messages.OrderReversalRequestedV1{
			OrderID:   o.id.String(),
			AccountID: o.accountID.String(),
			Symbol:    o.symbol,
			Side:      messages.OrderReversalRequestedV1Side(o.side),
			Quantity:  p.Quantity,
		})
		if err != nil {
			return err
		}
		if err := outbox.Write(ctx, tx, out); err != nil {
			return err
		}
		log.Warn("a execução chegou depois da compensação; estorno pedido", "quantity", p.Quantity, "price", p.Price)
		return nil

	default:
		log.Warn("order.executed fora de hora; transição ignorada", "status", o.status)
		return nil
	}
}

// settleBuy baixa a reserva de uma compra executada.
//
// O que foi reservado sai da reserva. O que não foi gasto (a compra executa
// um pouco abaixo do valor pedido) volta para o saldo disponível.
func (s *Service) settleBuy(ctx context.Context, tx pgx.Tx, o order, p messages.OrderExecutedV1) error {
	v, err := decimals(*o.amount, p.Amount, p.Fee)
	if err != nil {
		return err
	}
	reserved, spent := v[0], v[1].Add(v[2])
	if err := s.settle(ctx, tx, o, reserved.Sub(spent), reserved.Neg()); err != nil {
		return err
	}
	// O custo médio inclui a taxa: é o que saiu do saldo, por unidade comprada.
	_, err = tx.Exec(ctx, `
		INSERT INTO position AS pos (account_id, asset_id, quantity, avg_cost)
		VALUES ($1, $2, $3::numeric, ($4::numeric + $5::numeric) / $3::numeric)
		ON CONFLICT (account_id, asset_id) DO UPDATE
		   SET avg_cost   = (pos.quantity * pos.avg_cost + EXCLUDED.quantity * EXCLUDED.avg_cost)
		                    / (pos.quantity + EXCLUDED.quantity),
		       quantity   = pos.quantity + EXCLUDED.quantity,
		       updated_at = now()`,
		o.accountID, o.assetID, p.Quantity, p.Amount, p.Fee)
	return err
}

// settleSell baixa a reserva de uma venda executada: a quantidade reservada
// sai de vez da posição, e o valor da venda, menos a taxa, entra no saldo.
func (s *Service) settleSell(ctx context.Context, tx pgx.Tx, o order, p messages.OrderExecutedV1) error {
	if _, err := tx.Exec(ctx, `
		UPDATE position
		   SET reserved_quantity = reserved_quantity - $3::numeric,
		       updated_at        = now()
		 WHERE account_id = $1 AND asset_id = $2`,
		o.accountID, o.assetID, o.quantity); err != nil {
		return err
	}
	v, err := decimals(p.Amount, p.Fee)
	if err != nil {
		return err
	}
	return s.settle(ctx, tx, o, v[0].Sub(v[1]), decimal.Zero)
}

// settle aplica no saldo da conta o resultado de uma ordem executada.
func (s *Service) settle(ctx context.Context, tx pgx.Tx, o order, available, reserved decimal.Decimal) error {
	_, ok, err := balance.Apply(ctx, tx, s.reg, o.accountID, available, reserved,
		messages.BalanceUpdatedV1ReasonOrderExecuted, o.id.String())
	if err == nil && !ok {
		// Só acontece se a corretora cobrar mais que o reservado e a conta não
		// tiver a diferença. O erro devolve a mensagem, e ela acaba na DLQ.
		err = fmt.Errorf("a execução da ordem %s custou mais que o reservado, e a conta não cobre a diferença", o.id)
	}
	return err
}

// decimals lê valores que já foram validados: vieram do banco ou de uma
// mensagem que passou pelo schema.
func decimals(values ...string) ([]decimal.Decimal, error) {
	out := make([]decimal.Decimal, len(values))
	for i, value := range values {
		var err error
		if out[i], err = decimal.NewFromString(value); err != nil {
			return nil, fmt.Errorf("valor %q: %w", value, err)
		}
	}
	return out, nil
}

// finish grava na ordem os valores da execução e a transição de estado.
func finish(ctx context.Context, tx pgx.Tx, o order, to string, p messages.OrderExecutedV1, messageID *uuid.UUID, reason *string) error {
	if _, err := tx.Exec(ctx, `
		UPDATE orders
		   SET status = $2, executed_quantity = $3::numeric, executed_price = $4::numeric,
		       executed_amount = $5::numeric, fees = $6::numeric, updated_at = now()
		 WHERE id = $1`,
		o.id, to, p.Quantity, p.Price, p.Amount, p.Fee); err != nil {
		return err
	}
	return recordTransition(ctx, tx, o.id, &o.status, to, messageID, reason)
}

// OnFailed aplica um order.failed: o Trading Engine desistiu da ordem, e o
// Core libera o que estava reservado (compensação, cenário F1).
func (s *Service) OnFailed(ctx context.Context, tx pgx.Tx, msg inbox.Message) error {
	p, err := envelope.Decode[messages.OrderFailedV1](msg.Envelope)
	if err != nil {
		return err
	}
	log := s.log.With(msg.LogAttrs()...).With("orderId", p.OrderID)

	o, ok, err := lockFor(ctx, tx, log, msg.Type, p.OrderID)
	if !ok {
		return err
	}
	if o.status != StatusReserved {
		// O caso comum: o prazo venceu antes, e a ordem já foi compensada.
		log.Warn("order.failed fora de hora; transição ignorada", "status", o.status, "reason", p.Reason)
		return nil
	}

	if err := s.compensate(ctx, tx, o, messages.OrderCompensatedV1ReasonExecutionFailed,
		string(p.Reason), &msg.MessageID); err != nil {
		return err
	}
	log.Warn("ordem compensada: a execução falhou", "reason", p.Reason, "attempts", p.Attempts)
	return nil
}

// compensate desfaz a reserva de uma ordem que não vai ser executada, e
// publica order.compensated. A ordem precisa estar travada e em reserved.
func (s *Service) compensate(
	ctx context.Context, tx pgx.Tx, o order,
	reason messages.OrderCompensatedV1Reason, failureReason string, messageID *uuid.UUID,
) error {
	// A versão da conta sobe nos dois casos, e viaja no order.compensated e no
	// balance.updated: é como quem consome descarta um evento que chegou
	// atrasado.
	var (
		version int64
		err     error
	)
	const released = messages.BalanceUpdatedV1ReasonOrderCompensated
	if o.side == sideBuy {
		// O que estava reservado volta para o disponível.
		var v []decimal.Decimal
		if v, err = decimals(*o.amount); err != nil {
			return err
		}
		version, _, err = balance.Apply(ctx, tx, s.reg, o.accountID, v[0], v[0].Neg(), released, o.id.String())
	} else {
		// Na venda o saldo não muda: a quantidade reservada volta para a posição.
		if _, err = tx.Exec(ctx, `
			UPDATE position
			   SET quantity          = quantity          + $3::numeric,
			       reserved_quantity = reserved_quantity - $3::numeric,
			       updated_at        = now()
			 WHERE account_id = $1 AND asset_id = $2`,
			o.accountID, o.assetID, o.quantity); err != nil {
			return err
		}
		version, err = balance.Touch(ctx, tx, s.reg, o.accountID, released, o.id.String())
	}
	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, `
		UPDATE orders SET status = $2, failure_reason = $3, updated_at = now() WHERE id = $1`,
		o.id, StatusCompensated, failureReason); err != nil {
		return err
	}
	if err := recordTransition(ctx, tx, o.id, &o.status, StatusCompensated, messageID, &failureReason); err != nil {
		return err
	}

	// O correlationId de uma ordem é o id dela.
	out, err := s.reg.New("order.compensated", 1, o.id.String(), messages.OrderCompensatedV1{
		OrderID:          o.id.String(),
		AccountID:        o.accountID.String(),
		Symbol:           o.symbol,
		Side:             messages.OrderCompensatedV1Side(o.side),
		Reason:           reason,
		ReleasedAmount:   o.amount,
		ReleasedQuantity: o.quantity,
		AccountVersion:   int(version),
		CompensatedAt:    time.Now().UTC().Truncate(time.Millisecond),
	})
	if err != nil {
		return err
	}
	return outbox.Write(ctx, tx, out)
}

// OnReversed aplica um order.reversed: a execução atrasada foi desfeita na
// corretora. O Core registra a diferença na ordem e encerra a saga. Saldo e
// posição não mudam: a reserva já tinha sido liberada na compensação.
func (s *Service) OnReversed(ctx context.Context, tx pgx.Tx, msg inbox.Message) error {
	p, err := envelope.Decode[messages.OrderReversedV1](msg.Envelope)
	if err != nil {
		return err
	}
	log := s.log.With(msg.LogAttrs()...).With("orderId", p.OrderID)

	o, ok, err := lockFor(ctx, tx, log, msg.Type, p.OrderID)
	if !ok {
		return err
	}
	if o.status != StatusReversalRequested {
		log.Warn("order.reversed fora de hora; transição ignorada", "status", o.status)
		return nil
	}

	if _, err := tx.Exec(ctx, `
		UPDATE orders SET status = $2, reversal_result = $3::numeric, updated_at = now() WHERE id = $1`,
		o.id, StatusReversed, p.Result); err != nil {
		return err
	}
	if err := recordTransition(ctx, tx, o.id, &o.status, StatusReversed, &msg.MessageID, nil); err != nil {
		return err
	}
	log.Info("ordem estornada", "result", p.Result, "originalPrice", p.OriginalPrice, "reversalPrice", p.ReversalPrice)
	return nil
}

const (
	expireInterval = time.Second
	expireBatch    = 50
	// expireLogEvery é de quantas em quantas voltas com falha o aviso volta
	// ao log (cerca de um minuto).
	expireLogEvery = 60
)

// RunTimeouts compensa as ordens que passaram do prazo sem resposta do
// Trading Engine, até ctx terminar. É a garantia de que nenhuma ordem fica
// com o saldo preso, aconteça o que acontecer do outro lado.
func (s *Service) RunTimeouts(ctx context.Context) {
	ticker := time.NewTicker(expireInterval)
	defer ticker.Stop()

	failures := 0
	for {
		n, err := s.expire(ctx)
		switch {
		case err != nil:
			failures++
			// Na primeira falha e depois de minuto em minuto: um erro que não
			// passa sozinho precisa continuar visível.
			if ctx.Err() == nil && failures%expireLogEvery == 1 {
				s.log.Warn("prazo das ordens: a verificação falhou; tentando de novo até dar certo", "error", err)
			}
		case failures > 0:
			s.log.Info("prazo das ordens: a verificação voltou ao normal")
			failures = 0
		}
		if err == nil && n == expireBatch {
			continue // lote cheio: pode haver mais
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// expire compensa um lote de ordens vencidas e devolve quantas foram.
//
// Cada ordem tem a própria transação. Se a compensação de uma falhar, as
// outras são compensadas assim mesmo: uma ordem com problema não prende o
// saldo de todas.
func (s *Service) expire(ctx context.Context) (int, error) {
	// Quase sempre não há nada vencido: uma consulta só, sem abrir transação.
	rows, err := s.pool.Query(ctx, `
		SELECT id FROM orders
		 WHERE status = 'reserved' AND expires_at <= now()
		 ORDER BY expires_at
		 LIMIT $1`, expireBatch)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, err
	}

	var (
		expired, failed int
		first           error
	)
	for _, id := range ids {
		done, err := s.expireOne(ctx, id)
		switch {
		case err != nil:
			failed++
			if first == nil {
				first = fmt.Errorf("ordem %s: %w", id, err)
			}
		case done:
			expired++
		}
	}
	if failed > 0 {
		return expired, fmt.Errorf("%d ordem(ns) vencida(s) sem compensar; a primeira: %w", failed, first)
	}
	return expired, nil
}

// expireOne compensa a ordem id, se ela ainda estiver reservada.
func (s *Service) expireOne(ctx context.Context, id uuid.UUID) (bool, error) {
	var o order
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) (err error) {
		if o, err = lockOrder(ctx, tx, id); err != nil {
			return err
		}
		if o.status != StatusReserved {
			// Um handler decidiu a ordem entre a consulta e a trava.
			return nil
		}
		return s.compensate(ctx, tx, o, messages.OrderCompensatedV1ReasonTimeout, "timeout", nil)
	})
	if err != nil || o.status != StatusReserved {
		return false, err
	}
	s.log.Warn("ordem compensada: o prazo venceu sem resposta",
		"correlationId", id, "orderId", id, "side", o.side)
	return true, nil
}
