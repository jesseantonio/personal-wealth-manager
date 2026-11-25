package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// CreateSubscriptionRequest é o corpo de POST /api/subscriptions.
type CreateSubscriptionRequest struct {
	// AccountID é a conta (ou o cartão) em que a assinatura é cobrada.
	AccountID string `json:"accountId"`
	Name      string `json:"name"`
	// Amount é o valor mensal em reais, como texto ("55.90").
	Amount   string `json:"amount"`
	Category string `json:"category"`
	// BillingDay é o dia do mês da cobrança, de 1 a 31.
	BillingDay int `json:"billingDay"`
}

// Subscription é uma assinatura ativa. É só um cadastro: a cobrança de cada
// mês é lançada pelo usuário, como um gasto.
type Subscription struct {
	ID         uuid.UUID `json:"subscriptionId"`
	AccountID  uuid.UUID `json:"accountId"`
	Name       string    `json:"name"`
	Amount     string    `json:"amount"`
	Category   string    `json:"category"`
	BillingDay int       `json:"billingDay"`
	CreatedAt  time.Time `json:"createdAt"`
}

// SubscriptionList é a resposta de GET /api/subscriptions.
type SubscriptionList struct {
	Subscriptions []Subscription `json:"subscriptions"`
	// MonthlyTotal é a soma das assinaturas ativas, em reais.
	MonthlyTotal string `json:"monthlyTotal"`
}

// CreateSubscription cadastra uma assinatura.
func (s *Service) CreateSubscription(ctx context.Context, req CreateSubscriptionRequest) (Subscription, error) {
	accountID, err := parseID("accountId", req.AccountID)
	if err != nil {
		return Subscription{}, err
	}
	name, err := parseText("name", req.Name, maxName, true)
	if err != nil {
		return Subscription{}, err
	}
	if _, err := parseAmount("amount", req.Amount); err != nil {
		return Subscription{}, err
	}
	category, err := parseText("category", req.Category, maxCategory, true)
	if err != nil {
		return Subscription{}, err
	}
	if req.BillingDay < 1 || req.BillingDay > 31 {
		return Subscription{}, fmt.Errorf("%w: billingDay deve ser de 1 a 31", ErrInvalid)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Subscription{}, err
	}

	sub := Subscription{
		ID: id, AccountID: accountID, Name: name, Amount: req.Amount, Category: category, BillingDay: req.BillingDay,
	}
	// A conta é conferida na própria inserção: sem ela, nada é inserido.
	err = s.pool.QueryRow(ctx, `
		INSERT INTO subscription (id, account_id, name, amount, category, billing_day)
		SELECT $1, a.id, $3, $4::numeric, $5, $6 FROM account a WHERE a.id = $2
		RETURNING created_at`,
		id, accountID, name, req.Amount, category, req.BillingDay).Scan(&sub.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Subscription{}, fmt.Errorf("%w: a conta %s não existe", ErrInvalid, accountID)
	}
	if err != nil {
		return Subscription{}, err
	}
	s.log.Info("assinatura cadastrada", "correlationId", id, "accountId", accountID, "name", name, "amount", req.Amount)
	return sub, nil
}

// ListSubscriptions devolve as assinaturas ativas, pelo dia da cobrança, e
// quanto elas somam por mês. São as do perfil: a assinatura é do perfil da
// conta em que é cobrada.
func (s *Service) ListSubscriptions(ctx context.Context, profileID uuid.UUID) (SubscriptionList, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, account_id, name, amount::text, category, billing_day, created_at
		  FROM subscription
		 WHERE cancelled_at IS NULL
		   AND account_id IN (SELECT id FROM account WHERE profile_id = $1)
		 ORDER BY billing_day, name, id`, profileID)
	if err != nil {
		return SubscriptionList{}, err
	}
	total := decimal.Zero
	subs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Subscription, error) {
		var sub Subscription
		if err := row.Scan(&sub.ID, &sub.AccountID, &sub.Name, &sub.Amount, &sub.Category,
			&sub.BillingDay, &sub.CreatedAt); err != nil {
			return sub, err
		}
		amount, err := decimal.NewFromString(sub.Amount)
		total = total.Add(amount)
		return sub, err
	})
	if err != nil {
		return SubscriptionList{}, err
	}
	return SubscriptionList{Subscriptions: subs, MonthlyTotal: total.StringFixed(2)}, nil
}

// CancelSubscription encerra a assinatura. Ela deixa de aparecer na lista, e
// o registro fica guardado.
func (s *Service) CancelSubscription(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE subscription SET cancelled_at = now() WHERE id = $1 AND cancelled_at IS NULL`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: assinatura %s", ErrNotFound, id)
	}
	s.log.Info("assinatura cancelada", "correlationId", id)
	return nil
}
