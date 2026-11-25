-- Planejamento (ADR-029 e ADR-030): salários, financiamentos e a importação
-- de extratos.

-- +goose Up

-- Um financiamento é uma conta de dívida: o saldo é o saldo devedor, negativo,
-- e só muda quando um saldo devedor é informado (o demonstrativo do banco).
-- Não tem extrato nem saldo informado pelo /snapshots: tem o próprio modo.
ALTER TABLE account DROP CONSTRAINT account_tracking_mode_check;
ALTER TABLE account
    ADD CONSTRAINT account_tracking_mode_check
    CHECK (tracking_mode IN ('transactions', 'balance_snapshot', 'loan'));

-- Salários: o que entra todo mês, para as projeções. É um cadastro: o
-- dinheiro recebido continua sendo lançado (ou importado) no extrato.
CREATE TABLE salary (
    id             uuid PRIMARY KEY,
    name           text NOT NULL,
    gross          numeric(20, 2) NOT NULL CHECK (gross > 0),
    net            numeric(20, 2) NOT NULL CHECK (net > 0 AND net <= gross),
    pay_day        integer NOT NULL CHECK (pay_day BETWEEN 1 AND 31),
    account_id     uuid REFERENCES account (id),
    -- Carteira assinada: 8% do bruto vai para o FGTS todo mês, e há 13º.
    fgts           boolean NOT NULL DEFAULT true,
    vacation_month integer CHECK (vacation_month BETWEEN 1 AND 12),
    -- Sobe a cada mudança e viaja no salary.updated.
    version        bigint NOT NULL DEFAULT 1,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    ended_at       timestamptz
);

-- As condições de um financiamento. A chave é a conta (tipo loan): o nome e o
-- banco ficam nela, e o saldo devedor aparece como dívida no patrimônio.
CREATE TABLE loan (
    account_id       uuid PRIMARY KEY REFERENCES account (id),
    system           text NOT NULL CHECK (system IN ('sac', 'price')),
    -- Taxa efetiva ao ano, em porcento ("8.47").
    annual_rate      numeric(7, 4) NOT NULL CHECK (annual_rate >= 0 AND annual_rate < 100),
    -- Seguros e taxa de administração, por mês.
    monthly_fees     numeric(20, 2) NOT NULL DEFAULT 0 CHECK (monthly_fees >= 0),
    original_amount  numeric(20, 2) CHECK (original_amount > 0),
    -- O último saldo devedor informado (a data mais recente de loan_statement).
    outstanding      numeric(20, 2) NOT NULL CHECK (outstanding >= 0),
    remaining_months integer NOT NULL CHECK (remaining_months BETWEEN 0 AND 600),
    next_due_date    date NOT NULL,
    as_of            date NOT NULL,
    version          bigint NOT NULL DEFAULT 1,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CHECK ((outstanding = 0) = (remaining_months = 0))
);

-- Os saldos devedores informados, um por data. Informar a mesma data de novo
-- corrige o valor.
CREATE TABLE loan_statement (
    account_id       uuid NOT NULL REFERENCES loan (account_id),
    as_of            date NOT NULL,
    outstanding      numeric(20, 2) NOT NULL CHECK (outstanding >= 0),
    remaining_months integer NOT NULL CHECK (remaining_months BETWEEN 0 AND 600),
    next_due_date    date NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, as_of)
);

-- Lançamento importado de um extrato: o id que o banco deu à transação (o
-- FITID do OFX). Importar o mesmo extrato de novo não duplica nada.
ALTER TABLE cash_transaction ADD COLUMN external_id text;
CREATE UNIQUE INDEX cash_transaction_external_idx
    ON cash_transaction (account_id, external_id) WHERE external_id IS NOT NULL;

-- +goose Down
DROP INDEX cash_transaction_external_idx;
ALTER TABLE cash_transaction DROP COLUMN external_id;
DROP TABLE loan_statement;
DROP TABLE loan;
DROP TABLE salary;
ALTER TABLE account DROP CONSTRAINT account_tracking_mode_check;
ALTER TABLE account
    ADD CONSTRAINT account_tracking_mode_check
    CHECK (tracking_mode IN ('transactions', 'balance_snapshot'));
