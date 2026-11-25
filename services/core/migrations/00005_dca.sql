-- Planos DCA (ADR-037): comprar o mesmo valor de um ativo em datas fixas.
--
-- O plano é da conta de corretora (e, por ela, do perfil). Em cada data do
-- calendário, o Core grava um sinal: no modo alert, só o aviso; no modo
-- order, também a ordem de compra, pela saga, na mesma transação.

-- +goose Up
CREATE TABLE dca_plan (
    id          uuid PRIMARY KEY,
    account_id  uuid NOT NULL REFERENCES account (id),
    asset_id    uuid NOT NULL REFERENCES asset (id),
    amount      numeric(20, 2) NOT NULL CHECK (amount > 0),
    frequency   text NOT NULL CHECK (frequency IN ('monthly', 'weekly')),
    -- Dia do mês (1 a 28) ou da semana (1, segunda, a 7, domingo).
    day         smallint NOT NULL,
    mode        text NOT NULL CHECK (mode IN ('alert', 'order')),
    active      boolean NOT NULL DEFAULT true,
    -- O plano só vale a partir deste dia: nenhuma data anterior gera sinal.
    starts_on   date NOT NULL,
    -- A última data do calendário que já gerou sinal.
    last_due_on date,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CHECK ((frequency = 'monthly' AND day BETWEEN 1 AND 28)
        OR (frequency = 'weekly' AND day BETWEEN 1 AND 7))
);

CREATE INDEX dca_plan_account_idx ON dca_plan (account_id);

-- Um sinal por plano e por data: o mesmo dia nunca gera dois alertas, nem
-- duas ordens, mesmo que o verificador rode duas vezes ou o Core reinicie.
CREATE TABLE dca_signal (
    id         uuid PRIMARY KEY,
    plan_id    uuid NOT NULL REFERENCES dca_plan (id),
    due_on     date NOT NULL,
    status     text NOT NULL CHECK (status IN ('alerted', 'ordered', 'rejected')),
    order_id   uuid REFERENCES orders (id),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (plan_id, due_on)
);

-- +goose Down
DROP TABLE dca_signal;
DROP TABLE dca_plan;
