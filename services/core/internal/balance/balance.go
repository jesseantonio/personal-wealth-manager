// Package balance é o único lugar do Core que escreve em cash_balance.
//
// Toda mudança de saldo passa por aqui, e cada função faz as três coisas que
// não podem se separar, na transação de quem chamou:
//   - muda o saldo, sem nunca passar do limite da conta (requisito R2);
//   - soma 1 na versão da conta;
//   - grava na outbox o balance.updated, com o saldo como ficou.
//
// Assim nenhum código novo consegue mudar um saldo e esquecer a versão ou o
// evento: o Analytics só sabe o que os eventos contam, e descarta em silêncio
// um evento com versão repetida. O evento leva o estado inteiro, e não a
// diferença: quem consome fica com a maior versão, chegue na ordem que chegar.
package balance

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/outbox"
)

// Reason é o que mudou o saldo. Viaja no evento.
type Reason = messages.BalanceUpdatedV1Reason

// As colunas que o evento leva, lidas da conta (a) e do saldo já alterado (b).
const state = `a.name, a.institution, a.type, a.currency, a.profile_id::text, b.available::text, b.reserved::text, b.version`

// Apply soma available ao saldo disponível e reserved ao reservado (valores
// negativos tiram). Devolve a versão em que a conta ficou.
//
// Devolve ok = false, sem mudar nada, se o disponível passaria do limite da
// conta: abaixo de zero, ou além do limite de crédito, no cartão. A
// conferência e a mudança são uma instrução só: nenhuma outra transação
// enxerga um saldo que já foi usado, e não há "ler, decidir e gravar".
//
// correlationID é o id da operação que mudou o saldo: a ordem, o lançamento
// ou a transferência.
func Apply(
	ctx context.Context, tx pgx.Tx, reg *envelope.Registry, accountID uuid.UUID,
	available, reserved decimal.Decimal, reason Reason, correlationID string,
) (version int64, ok bool, err error) {
	version, err = change(ctx, tx, reg, accountID, reason, correlationID, `
		UPDATE cash_balance b
		   SET available = b.available + $2::numeric,
		       reserved  = b.reserved  + $3::numeric,
		       version   = b.version + 1
		  FROM account a
		 WHERE b.account_id = $1
		   AND a.id = b.account_id
		   AND b.available + $2::numeric >= -b.credit_limit
		RETURNING `+state, accountID, available.String(), reserved.String())
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return version, err == nil, err
}

// Touch só soma 1 na versão da conta e publica o estado, sem mudar o saldo.
// Serve para um evento de outra coisa da conta que precisa de uma versão
// nova (a compensação de uma venda, que devolve quantidade, e não dinheiro).
func Touch(
	ctx context.Context, tx pgx.Tx, reg *envelope.Registry, accountID uuid.UUID,
	reason Reason, correlationID string,
) (int64, error) {
	version, _, err := Apply(ctx, tx, reg, accountID, decimal.Zero, decimal.Zero, reason, correlationID)
	return version, err
}

// Set troca o saldo disponível pelo valor informado (FGTS, previdência).
func Set(
	ctx context.Context, tx pgx.Tx, reg *envelope.Registry, accountID uuid.UUID,
	available string, reason Reason, correlationID string,
) (int64, error) {
	return change(ctx, tx, reg, accountID, reason, correlationID, `
		UPDATE cash_balance b
		   SET available = $2::numeric, version = b.version + 1
		  FROM account a
		 WHERE b.account_id = $1
		   AND a.id = b.account_id
		RETURNING `+state, accountID, available)
}

// SetDebt troca o saldo de uma conta de financiamento pelo saldo devedor
// informado (outstanding, positivo): o disponível fica negativo, e é assim que
// a dívida entra no patrimônio. O limite da conta acompanha o maior saldo
// devedor já informado, para o CHECK de cash_balance continuar valendo (um
// saldo devedor pode subir, com a correção pela TR).
func SetDebt(
	ctx context.Context, tx pgx.Tx, reg *envelope.Registry, accountID uuid.UUID,
	outstanding, correlationID string,
) (int64, error) {
	return change(ctx, tx, reg, accountID, messages.BalanceUpdatedV1ReasonSnapshot, correlationID, `
		UPDATE cash_balance b
		   SET available = -($2::numeric), credit_limit = greatest(b.credit_limit, $2::numeric),
		       version = b.version + 1
		  FROM account a
		 WHERE b.account_id = $1
		   AND a.id = b.account_id
		RETURNING `+state, accountID, outstanding)
}

// Open cria o saldo de uma conta que acabou de ser inserida, com o saldo
// inicial e o limite de crédito dados, e publica o primeiro estado dela. A
// conta nasce na versão 1.
func Open(
	ctx context.Context, tx pgx.Tx, reg *envelope.Registry, accountID uuid.UUID,
	opening, creditLimit string,
) error {
	_, err := change(ctx, tx, reg, accountID, messages.BalanceUpdatedV1ReasonAccountOpened, accountID.String(), `
		WITH b AS (
		    INSERT INTO cash_balance (account_id, available, credit_limit, version)
		    VALUES ($1, $2::numeric, $3::numeric, 1)
		    RETURNING *
		)
		SELECT `+state+`
		  FROM b
		  JOIN account a ON a.id = b.account_id`, accountID, opening, creditLimit)
	return err
}

// change roda a instrução que altera o saldo e devolve o estado novo, e grava
// o balance.updated na outbox.
func change(
	ctx context.Context, tx pgx.Tx, reg *envelope.Registry, accountID uuid.UUID,
	reason Reason, correlationID, query string, args ...any,
) (int64, error) {
	payload := messages.BalanceUpdatedV1{
		AccountID: accountID.String(),
		Reason:    reason,
		UpdatedAt: time.Now().UTC().Truncate(time.Millisecond),
	}
	var version int64
	var profileID string
	if err := tx.QueryRow(ctx, query, args...).Scan(
		&payload.Name, &payload.Institution, &payload.Type, &payload.Currency, &profileID,
		&payload.Available, &payload.Reserved, &version); err != nil {
		return 0, err
	}
	payload.ProfileID = &profileID
	payload.AccountVersion = int(version)

	env, err := reg.New("balance.updated", 1, correlationID, payload)
	if err != nil {
		return 0, err
	}
	return version, outbox.Write(ctx, tx, env)
}
