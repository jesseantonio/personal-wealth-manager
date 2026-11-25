// Package orders é a saga da ordem no Core: recebe o pedido, reserva o saldo
// (compra) ou a quantidade (venda), pede a execução ao Trading Engine e aplica
// o resultado. Este arquivo cuida do pedido e da consulta; saga.go, do que
// vem depois.
package orders

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/money"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/outbox"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/balance"
)

// Estados da ordem.
const (
	StatusReserved          = "reserved"
	StatusExecuted          = "executed"
	StatusCompensated       = "compensated"
	StatusReversalRequested = "reversal_requested"
	StatusReversed          = "reversed"
	StatusRejected          = "rejected"
)

const (
	sideBuy  = "buy"
	sideSell = "sell"

	// accountBrokerage é o único tipo de conta que negocia ativos.
	accountBrokerage = "brokerage"
)

// Os erros que a API traduz em resposta (svc.Fail).
var (
	// ErrInvalid indica um pedido que não passa na validação.
	ErrInvalid = svc.ErrInvalid
	// ErrNotFound indica uma ordem que não existe.
	ErrNotFound = svc.ErrNotFound
)

// Service implementa a saga.
type Service struct {
	pool    *pgxpool.Pool
	reg     *envelope.Registry
	log     *slog.Logger
	timeout time.Duration
}

// New cria o serviço. timeout é o prazo de execução de cada ordem
// (ORDER_TIMEOUT_SECONDS).
func New(pool *pgxpool.Pool, reg *envelope.Registry, log *slog.Logger, timeout time.Duration) *Service {
	return &Service{pool: pool, reg: reg, log: log, timeout: timeout}
}

// CreateRequest é o corpo de POST /api/orders. A compra informa amount; a
// venda, quantity.
type CreateRequest struct {
	AccountID string `json:"accountId"`
	Symbol    string `json:"symbol"`
	Side      string `json:"side"`
	// Amount é o valor em reais a gastar, como texto ("100.00"). Só na compra.
	Amount string `json:"amount,omitempty"`
	// Quantity é a quantidade do ativo a vender, como texto ("0.005"). Só na venda.
	Quantity string `json:"quantity,omitempty"`
}

// Order é a ordem como a API a devolve. Valores são decimais em texto.
type Order struct {
	ID               uuid.UUID `json:"orderId"`
	AccountID        uuid.UUID `json:"accountId"`
	Symbol           string    `json:"symbol"`
	Side             string    `json:"side"`
	Amount           *string   `json:"amount,omitempty"`
	Quantity         *string   `json:"quantity,omitempty"`
	Status           string    `json:"status"`
	Origin           string    `json:"origin"`
	ExecutedQuantity *string   `json:"executedQuantity,omitempty"`
	ExecutedPrice    *string   `json:"executedPrice,omitempty"`
	ExecutedAmount   *string   `json:"executedAmount,omitempty"`
	Fees             *string   `json:"fees,omitempty"`
	// ReversalResult é o que sobrou (positivo) ou faltou (negativo) quando
	// uma execução atrasada foi desfeita na corretora.
	ReversalResult *string   `json:"reversalResult,omitempty"`
	FailureReason  *string   `json:"failureReason,omitempty"`
	ExpiresAt      time.Time `json:"expiresAt"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

var symbolRe = regexp.MustCompile(`^[A-Z0-9]{2,12}$`)

// validate confere o pedido, sem tocar no banco.
func (req CreateRequest) validate() (accountID uuid.UUID, err error) {
	accountID, err = uuid.Parse(req.AccountID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: accountId deve ser um UUID", ErrInvalid)
	}
	if !symbolRe.MatchString(req.Symbol) {
		return uuid.Nil, fmt.Errorf("%w: symbol", ErrInvalid)
	}
	switch req.Side {
	case sideBuy:
		if req.Quantity != "" {
			return uuid.Nil, fmt.Errorf("%w: a compra informa amount, e não quantity", ErrInvalid)
		}
		if _, err := money.Amount(req.Amount); err != nil {
			return uuid.Nil, fmt.Errorf("%w: amount: %w", ErrInvalid, err)
		}
	case sideSell:
		if req.Amount != "" {
			return uuid.Nil, fmt.Errorf("%w: a venda informa quantity, e não amount", ErrInvalid)
		}
		if _, err := money.Quantity(req.Quantity); err != nil {
			return uuid.Nil, fmt.Errorf("%w: quantity: %w", ErrInvalid, err)
		}
	default:
		return uuid.Nil, fmt.Errorf(`%w: side deve ser "buy" ou "sell"`, ErrInvalid)
	}
	return accountID, nil
}

// Origens de uma ordem: quem a pediu.
const (
	OriginPanel = "panel"
	// OriginAlert é a ordem criada por um sinal de um plano DCA (ADR-037).
	OriginAlert = "alert"
)

// Create recebe o pedido e devolve o id e o estado da ordem criada: reserved
// (o recurso foi reservado e a execução foi pedida) ou rejected (não havia
// saldo ou quantidade).
//
// A reserva, a ordem e a mensagem para o Trading Engine são gravadas na mesma
// transação: ou tudo acontece, ou nada. Depois do commit nada mais pode
// falhar: quem chamou sempre recebe o id de uma ordem que foi criada.
func (s *Service) Create(ctx context.Context, req CreateRequest) (uuid.UUID, string, error) {
	orderID, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, "", err
	}
	var status string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		status, err = s.CreateTx(ctx, tx, orderID, req, OriginPanel)
		return err
	})
	if err != nil {
		return uuid.Nil, "", err
	}
	s.log.Info("ordem recebida",
		"correlationId", orderID, "orderId", orderID, "status", status,
		"symbol", req.Symbol, "side", req.Side, "amount", req.Amount, "quantity", req.Quantity)
	return orderID, status, nil
}

// CreateTx é Create na transação de quem chama: o sinal de um plano DCA cria
// a ordem junto com o sinal (ADR-037). origin diz quem pediu.
func (s *Service) CreateTx(
	ctx context.Context, tx pgx.Tx, orderID uuid.UUID, req CreateRequest, origin string,
) (string, error) {
	accountID, err := req.validate()
	if err != nil {
		return "", err
	}
	expiresAt := time.Now().UTC().Add(s.timeout).Truncate(time.Millisecond)

	// O ativo e o tipo da conta, numa ida só ao banco. O tipo de uma conta
	// não muda: conferir antes de reservar não abre corrida nenhuma.
	var (
		asset       *uuid.UUID
		accountType *string
	)
	if err := tx.QueryRow(ctx, `
		SELECT (SELECT id FROM asset WHERE symbol = $1), (SELECT type FROM account WHERE id = $2)`,
		req.Symbol, accountID).Scan(&asset, &accountType); err != nil {
		return "", err
	}
	switch {
	case asset == nil:
		return "", fmt.Errorf("%w: ativo %s não cadastrado", ErrInvalid, req.Symbol)
	case accountType == nil:
		return "", fmt.Errorf("%w: a conta %s não existe", ErrInvalid, accountID)
	case *accountType != accountBrokerage:
		return "", fmt.Errorf("%w: só uma conta de corretora negocia ativos", ErrInvalid)
	}
	assetID := *asset

	status := StatusReserved
	reserved, err := s.reserve(ctx, tx, orderID, accountID, assetID, req)
	if err != nil {
		return "", err
	}
	var reason *string
	if !reserved {
		insufficient := "insufficient_funds"
		if req.Side == sideSell {
			insufficient = "insufficient_position"
		}
		status, reason = StatusRejected, &insufficient
	}

	// Na compra só amount tem valor; na venda, só quantity.
	if _, err := tx.Exec(ctx, `
		INSERT INTO orders (id, account_id, asset_id, side, amount, quantity, status, failure_reason, expires_at, origin)
		VALUES ($1, $2, $3, $4, NULLIF($5, '')::numeric, NULLIF($6, '')::numeric, $7, $8, $9, $10)`,
		orderID, accountID, assetID, req.Side, req.Amount, req.Quantity, status, reason, expiresAt, origin); err != nil {
		return "", err
	}
	if err := recordTransition(ctx, tx, orderID, nil, status, nil, reason); err != nil {
		return "", err
	}
	if status == StatusRejected {
		return status, nil
	}

	payload := messages.OrderExecutionRequestedV1{
		OrderID:   orderID.String(),
		AccountID: accountID.String(),
		Symbol:    req.Symbol,
		Side:      messages.OrderExecutionRequestedV1Side(req.Side),
		ExpiresAt: expiresAt,
	}
	if req.Side == sideBuy {
		payload.Amount = &req.Amount
	} else {
		payload.Quantity = &req.Quantity
	}
	env, err := s.reg.New("order.execution.requested", 1, orderID.String(), payload)
	if err != nil {
		return "", err
	}
	return status, outbox.Write(ctx, tx, env)
}

// reserve separa o recurso escasso da ordem (R2): o saldo, na compra, ou a
// quantidade do ativo, na venda. Devolve false se não havia o bastante.
//
// A reserva e a conferência são uma instrução só. Nenhuma outra ordem enxerga
// um saldo ou uma quantidade que já foi usada, e não há "ler, decidir e
// gravar" no código.
func (s *Service) reserve(ctx context.Context, tx pgx.Tx, orderID, accountID, assetID uuid.UUID, req CreateRequest) (bool, error) {
	if req.Side == sideBuy {
		amount, err := decimal.NewFromString(req.Amount)
		if err != nil {
			return false, err
		}
		// Sai do disponível e entra no reservado.
		_, ok, err := balance.Apply(ctx, tx, s.reg, accountID, amount.Neg(), amount,
			messages.BalanceUpdatedV1ReasonOrderReserved, orderID.String())
		return ok, err
	}
	// Na venda o saldo não muda: o que fica reservado é a quantidade do ativo.
	tag, err := tx.Exec(ctx, `
		UPDATE position
		   SET quantity          = quantity          - $3::numeric,
		       reserved_quantity = reserved_quantity + $3::numeric,
		       updated_at        = now()
		 WHERE account_id = $1
		   AND asset_id = $2
		   AND quantity >= $3::numeric`, accountID, assetID, req.Quantity)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// As colunas de uma ordem como a API a devolve, e a leitura delas.
const selectOrder = `
	SELECT o.id, o.account_id, a.symbol, o.side, o.amount::text, trim_scale(o.quantity)::text, o.status, o.origin,
	       trim_scale(o.executed_quantity)::text, trim_scale(o.executed_price)::text,
	       o.executed_amount::text, o.fees::text,
	       o.reversal_result::text, o.failure_reason, o.expires_at, o.created_at, o.updated_at
	  FROM orders o
	  JOIN asset a ON a.id = o.asset_id`

func scanOrder(row pgx.CollectableRow) (Order, error) {
	var o Order
	err := row.Scan(&o.ID, &o.AccountID, &o.Symbol, &o.Side, &o.Amount, &o.Quantity, &o.Status, &o.Origin,
		&o.ExecutedQuantity, &o.ExecutedPrice, &o.ExecutedAmount, &o.Fees,
		&o.ReversalResult, &o.FailureReason, &o.ExpiresAt, &o.CreatedAt, &o.UpdatedAt)
	return o, err
}

// Get devolve a ordem.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Order, error) {
	rows, err := s.pool.Query(ctx, selectOrder+` WHERE o.id = $1`, id)
	if err != nil {
		return Order{}, err
	}
	o, err := pgx.CollectExactlyOneRow(rows, scanOrder)
	if errors.Is(err, pgx.ErrNoRows) {
		return Order{}, fmt.Errorf("%w: ordem %s", ErrNotFound, id)
	}
	return o, err
}

// List devolve as limit ordens mais recentes do perfil, em qualquer estado. A
// ordem é do perfil da conta (ADR-036).
func (s *Service) List(ctx context.Context, profileID uuid.UUID, limit int) ([]Order, error) {
	rows, err := s.pool.Query(ctx, selectOrder+`
		 WHERE o.account_id IN (SELECT id FROM account WHERE profile_id = $2)
		 ORDER BY o.created_at DESC, o.id DESC LIMIT $1`, limit, profileID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanOrder)
}

// Asset é um ativo que pode ser negociado.
type Asset struct {
	Symbol string `json:"symbol"`
	Name   string `json:"name"`
	Class  string `json:"class"`
}

// Assets devolve os ativos negociáveis, em ordem de símbolo.
func (s *Service) Assets(ctx context.Context) ([]Asset, error) {
	rows, err := s.pool.Query(ctx, `SELECT symbol, name, class FROM asset ORDER BY symbol`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Asset])
}

func recordTransition(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, from *string, to string, messageID *uuid.UUID, reason *string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO order_status_history (order_id, from_status, to_status, message_id, reason)
		VALUES ($1, $2, $3, $4, $5)`, orderID, from, to, messageID, reason)
	return err
}
