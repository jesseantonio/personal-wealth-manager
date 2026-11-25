-- Schema inicial do Core: contas, saldo, ativos, posições e ordens.
-- As tabelas outbox e inbox vêm de libs/go/db (tabelas comuns).

-- +goose Up
CREATE TABLE account (
    id            uuid PRIMARY KEY,
    name          text NOT NULL,
    institution   text NOT NULL DEFAULT '',
    type          text NOT NULL
                  CHECK (type IN ('checking', 'savings', 'brokerage', 'fgts', 'pension', 'credit_card', 'loan')),
    currency      char(3) NOT NULL DEFAULT 'BRL',
    -- 'transactions': extrato completo. 'balance_snapshot': só o saldo informado (FGTS, previdência).
    tracking_mode text NOT NULL DEFAULT 'transactions'
                  CHECK (tracking_mode IN ('transactions', 'balance_snapshot')),
    details       jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at    timestamptz NOT NULL DEFAULT now(),
    archived_at   timestamptz
);

-- Saldo das contas de corretora. É o recurso escasso da compra (requisito R2):
-- a reserva é um UPDATE condicional, e o CHECK protege contra erro de código.
CREATE TABLE cash_balance (
    account_id uuid PRIMARY KEY REFERENCES account (id),
    available  numeric(20, 2) NOT NULL DEFAULT 0 CHECK (available >= 0),
    reserved   numeric(20, 2) NOT NULL DEFAULT 0 CHECK (reserved >= 0),
    -- Aumenta a cada mudança e viaja nos eventos (accountVersion).
    version    bigint NOT NULL DEFAULT 0
);

CREATE TABLE asset (
    id       uuid PRIMARY KEY,
    symbol   text NOT NULL UNIQUE,
    name     text NOT NULL,
    class    text NOT NULL CHECK (class IN ('crypto', 'stock', 'fii', 'etf', 'fixed_income')),
    currency char(3) NOT NULL DEFAULT 'BRL'
);

INSERT INTO asset (id, symbol, name, class) VALUES
    ('0193a1c4-0000-7000-8000-0000000000b1', 'BTC', 'Bitcoin', 'crypto'),
    ('0193a1c4-0000-7000-8000-0000000000e1', 'ETH', 'Ethereum', 'crypto');

-- Posição por conta e ativo. É o recurso escasso da venda.
CREATE TABLE position (
    account_id        uuid NOT NULL REFERENCES account (id),
    asset_id          uuid NOT NULL REFERENCES asset (id),
    quantity          numeric(28, 10) NOT NULL DEFAULT 0 CHECK (quantity >= 0),
    reserved_quantity numeric(28, 10) NOT NULL DEFAULT 0 CHECK (reserved_quantity >= 0),
    avg_cost          numeric(28, 10) NOT NULL DEFAULT 0,
    updated_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, asset_id)
);

CREATE TABLE orders (
    id                uuid PRIMARY KEY,
    account_id        uuid NOT NULL REFERENCES account (id),
    asset_id          uuid NOT NULL REFERENCES asset (id),
    side              text NOT NULL CHECK (side IN ('buy', 'sell')),
    -- Compra: valor em reais a gastar. Venda: quantidade a vender.
    amount            numeric(20, 2) CHECK (amount > 0),
    quantity          numeric(28, 10) CHECK (quantity > 0),
    status            text NOT NULL
                      CHECK (status IN ('reserved', 'executed', 'compensated',
                                        'reversal_requested', 'reversed', 'rejected')),
    origin            text NOT NULL DEFAULT 'panel' CHECK (origin IN ('panel', 'claude', 'alert')),
    executed_quantity numeric(28, 10),
    executed_price    numeric(28, 10),
    executed_amount   numeric(20, 2),
    fees              numeric(20, 2),
    reversal_result   numeric(20, 2),
    failure_reason    text,
    expires_at        timestamptz NOT NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CHECK ((side = 'buy' AND amount IS NOT NULL) OR (side = 'sell' AND quantity IS NOT NULL))
);

-- O verificador de prazo só olha as ordens ainda reservadas.
CREATE INDEX orders_reserved_idx ON orders (expires_at) WHERE status = 'reserved';
CREATE INDEX orders_account_idx ON orders (account_id, created_at DESC);

-- Toda transição da saga, com a mensagem que a provocou.
CREATE TABLE order_status_history (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    order_id    uuid NOT NULL REFERENCES orders (id),
    from_status text,
    to_status   text NOT NULL,
    message_id  uuid,
    reason      text,
    at          timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX order_status_history_order_idx ON order_status_history (order_id, at);

-- +goose Down
DROP TABLE order_status_history;
DROP TABLE orders;
DROP TABLE position;
DROP TABLE asset;
DROP TABLE cash_balance;
DROP TABLE account;
