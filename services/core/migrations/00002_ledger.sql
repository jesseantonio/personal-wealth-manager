-- Patrimônio: toda conta passa a ter saldo, extrato de lançamentos, saldos
-- informados (FGTS, previdência) e assinaturas.

-- +goose Up

-- O saldo deixa de ser só das contas de corretora: toda conta tem uma linha em
-- cash_balance. O cartão de crédito fica negativo até o limite dele; as outras
-- contas têm limite zero, e o CHECK continua sendo "nunca abaixo de zero".
ALTER TABLE cash_balance
    ADD COLUMN credit_limit numeric(20, 2) NOT NULL DEFAULT 0 CHECK (credit_limit >= 0);
ALTER TABLE cash_balance DROP CONSTRAINT cash_balance_available_check;
ALTER TABLE cash_balance
    ADD CONSTRAINT cash_balance_available_check CHECK (available >= -credit_limit);

-- Extrato: receitas, gastos e as duas pontas de cada transferência. Os
-- negócios de cripto não entram aqui: o registro deles é a tabela orders.
CREATE TABLE cash_transaction (
    id              uuid PRIMARY KEY,
    account_id      uuid NOT NULL REFERENCES account (id),
    kind            text NOT NULL CHECK (kind IN ('income', 'expense', 'transfer_in', 'transfer_out')),
    -- Sempre positivo: a direção vem de kind.
    amount          numeric(20, 2) NOT NULL CHECK (amount > 0),
    category        text,
    description     text NOT NULL DEFAULT '',
    -- O mesmo id nas duas pontas de uma transferência.
    transfer_id     uuid,
    occurred_on     date NOT NULL,
    -- A versão da conta depois deste lançamento (a mesma do balance.updated).
    account_version bigint NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    CHECK ((kind IN ('income', 'expense')) = (category IS NOT NULL)),
    CHECK ((kind IN ('transfer_in', 'transfer_out')) = (transfer_id IS NOT NULL))
);

CREATE INDEX cash_transaction_account_idx ON cash_transaction (account_id, occurred_on DESC, id DESC);

-- Saldo informado pelo usuário, para as contas sem extrato (FGTS, previdência).
-- Um por conta e data: informar a mesma data de novo corrige o valor.
CREATE TABLE balance_snapshot (
    account_id uuid NOT NULL REFERENCES account (id),
    as_of      date NOT NULL,
    balance    numeric(20, 2) NOT NULL CHECK (balance >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, as_of)
);

-- Assinaturas: cadastro do que é cobrado todo mês, e em qual conta.
CREATE TABLE subscription (
    id           uuid PRIMARY KEY,
    account_id   uuid NOT NULL REFERENCES account (id),
    name         text NOT NULL,
    amount       numeric(20, 2) NOT NULL CHECK (amount > 0),
    category     text NOT NULL,
    billing_day  integer NOT NULL CHECK (billing_day BETWEEN 1 AND 31),
    created_at   timestamptz NOT NULL DEFAULT now(),
    cancelled_at timestamptz
);

CREATE INDEX subscription_active_idx ON subscription (billing_day, name) WHERE cancelled_at IS NULL;

-- +goose Down
DROP TABLE subscription;
DROP TABLE balance_snapshot;
DROP TABLE cash_transaction;
ALTER TABLE cash_balance DROP CONSTRAINT cash_balance_available_check;
ALTER TABLE cash_balance ADD CONSTRAINT cash_balance_available_check CHECK (available >= 0);
ALTER TABLE cash_balance DROP COLUMN credit_limit;
