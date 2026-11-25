// Package notify transforma os eventos das ordens em avisos para o usuário.
//
// Por enquanto o aviso sai no log e fica registrado em sent_message. O envio
// pelo Telegram ainda não foi ligado.
package notify

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/inbox"
)

// Service consome os eventos que viram aviso.
type Service struct {
	log *slog.Logger
}

// New cria o serviço.
func New(log *slog.Logger) *Service {
	return &Service{log: log}
}

// Subscription é um tipo de evento, na versão que o aviso lê.
type Subscription struct {
	Type    string
	Version int
}

// Handlers devolve o handler de cada tipo de evento que vira aviso.
//
// O order.executed é lido na v2 (ADR-038), que traz o total da ordem com a
// taxa; os outros serviços continuam na v1.
func (s *Service) Handlers() map[Subscription]inbox.HandlerFunc {
	v1 := func(t string) Subscription { return Subscription{t, 1} }
	return map[Subscription]inbox.HandlerFunc{
		{"order.executed", 2}:   handler(s, executedText),
		v1("order.failed"):      handler(s, failedText),
		v1("order.compensated"): handler(s, compensatedText),
		v1("order.reversed"):    handler(s, reversedText),
		// O sinal de um plano DCA (ADR-037): o alerta, ou a compra esperando
		// aprovação; e a decisão da pessoa.
		v1("strategy.signal.raised"):  handler(s, signalText),
		v1("strategy.signal.decided"): handler(s, decidedText),
	}
}

// handler monta o handler de um evento a partir do texto do aviso: lê o
// payload, escreve o texto e registra o aviso na transação da inbox.
func handler[P any](s *Service, text func(P) string) inbox.HandlerFunc {
	return func(ctx context.Context, tx pgx.Tx, msg inbox.Message) error {
		p, err := envelope.Decode[P](msg.Envelope)
		if err != nil {
			return err
		}
		return s.record(ctx, tx, msg, text(p))
	}
}

// operation devolve o nome da operação, para o texto do aviso.
func operation[S ~string](side S) string {
	if side == "sell" {
		return "venda"
	}
	return "compra"
}

func executedText(p messages.OrderExecutedV2) string {
	moved := "saíram da conta"
	if p.Side == messages.OrderExecutedV2SideSell {
		moved = "entraram na conta"
	}
	return fmt.Sprintf("Ordem de %s executada: %s %s a R$ %s (valor R$ %s, taxa R$ %s; R$ %s %s).",
		operation(p.Side), p.Quantity, p.Symbol, p.Price, p.Amount, p.Fee, p.Total, moved)
}

func failedText(p messages.OrderFailedV1) string {
	var why string
	switch p.Reason {
	case messages.OrderFailedV1ReasonExchangeRejected:
		why = "a corretora recusou o pedido"
	case messages.OrderFailedV1ReasonExpired:
		why = "o prazo venceu antes da execução"
	default:
		why = fmt.Sprintf("a corretora não respondeu em %d tentativas", p.Attempts)
	}
	return fmt.Sprintf("Ordem de %s de %s não executada: %s.", operation(p.Side), p.Symbol, why)
}

func compensatedText(p messages.OrderCompensatedV1) string {
	why := "a execução falhou"
	if p.Reason == messages.OrderCompensatedV1ReasonTimeout {
		why = "o prazo venceu sem resposta da corretora"
	}
	released := "a reserva foi liberada"
	switch {
	case p.ReleasedAmount != nil:
		released = fmt.Sprintf("R$ %s voltaram para o saldo", *p.ReleasedAmount)
	case p.ReleasedQuantity != nil:
		released = fmt.Sprintf("%s %s voltaram para a carteira", *p.ReleasedQuantity, p.Symbol)
	}
	return fmt.Sprintf("Ordem de %s de %s cancelada (%s): %s.", operation(p.Side), p.Symbol, why, released)
}

func reversedText(p messages.OrderReversedV1) string {
	return fmt.Sprintf(
		"A %s de %s %s foi executada depois do cancelamento e desfeita na corretora: "+
			"preço original R$ %s, preço do estorno R$ %s. Resultado: R$ %s.",
		operation(p.Side), p.Quantity, p.Symbol, p.OriginalPrice, p.ReversalPrice, p.Result)
}

func signalText(p messages.StrategySignalRaisedV1) string {
	if p.Status == messages.StrategySignalRaisedV1StatusPending {
		return fmt.Sprintf("Plano DCA: compra de R$ %s de %s (data %s) esperando a sua aprovação no painel.",
			p.Amount, p.Symbol, p.DueOn)
	}
	return fmt.Sprintf("Plano DCA: hoje (%s) é dia de comprar R$ %s de %s.", p.DueOn, p.Amount, p.Symbol)
}

func decidedText(p messages.StrategySignalDecidedV1) string {
	switch p.Status {
	case messages.StrategySignalDecidedV1StatusOrdered:
		return fmt.Sprintf("Plano DCA: compra de R$ %s de %s aprovada; ordem enviada à corretora.", p.Amount, p.Symbol)
	case messages.StrategySignalDecidedV1StatusRejected:
		return fmt.Sprintf("Plano DCA: compra de R$ %s de %s aprovada, mas não saiu: falta saldo na corretora.",
			p.Amount, p.Symbol)
	default:
		return fmt.Sprintf("Plano DCA: compra de R$ %s de %s dispensada.", p.Amount, p.Symbol)
	}
}

// record registra o aviso na transação da inbox e escreve no log.
func (s *Service) record(ctx context.Context, tx pgx.Tx, msg inbox.Message, body string) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO sent_message (message_id, correlation_id, type, channel, body)
		VALUES ($1, $2, $3, 'log', $4)
		ON CONFLICT (message_id) DO NOTHING`,
		msg.MessageID, msg.CorrelationID, msg.Type, body); err != nil {
		return err
	}
	s.log.With(msg.LogAttrs()...).Info("aviso ao usuário", "type", msg.Type, "channel", "log", "body", body)
	return nil
}
