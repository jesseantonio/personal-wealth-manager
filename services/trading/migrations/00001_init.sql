-- Schema inicial do Trading Engine: as execuções feitas na corretora.
-- As tabelas outbox e inbox vêm de libs/go/db (tabelas comuns).

-- +goose Up

-- Uma linha por ordem executada. A chave primária em order_id garante que uma
-- ordem nunca é registrada duas vezes, mesmo que o comando chegue de novo.
CREATE TABLE execution (
    order_id          uuid PRIMARY KEY,
    account_id        uuid NOT NULL,
    symbol            text NOT NULL,
    side              text NOT NULL CHECK (side IN ('buy', 'sell')),
    exchange_order_id text NOT NULL,
    quantity          numeric(28, 10) NOT NULL CHECK (quantity > 0),
    price             numeric(28, 10) NOT NULL CHECK (price > 0),
    amount            numeric(20, 2) NOT NULL,
    fee               numeric(20, 2) NOT NULL,
    -- A resposta da corretora como chegou, para auditoria.
    exchange_response jsonb NOT NULL,
    executed_at       timestamptz NOT NULL,
    -- Quando a nota de corretagem (notes/<order_id>.json) chegou ao S3. Ela é
    -- enviada depois, pelo consumidor de order.executed: o fluxo da ordem não
    -- depende do S3 estar no ar.
    note_uploaded_at  timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now()
);

-- O estorno de uma execução que chegou depois de a ordem ser compensada: a
-- operação contrária, com a mesma quantidade, ao preço do momento. Uma linha
-- por ordem, pela mesma razão de execution.
CREATE TABLE reversal (
    order_id          uuid PRIMARY KEY REFERENCES execution (order_id),
    exchange_order_id text NOT NULL,
    -- O lado do estorno, contrário ao da ordem.
    side              text NOT NULL CHECK (side IN ('buy', 'sell')),
    quantity          numeric(28, 10) NOT NULL CHECK (quantity > 0),
    price             numeric(28, 10) NOT NULL CHECK (price > 0),
    amount            numeric(20, 2) NOT NULL,
    fee               numeric(20, 2) NOT NULL,
    -- O que sobrou (positivo) ou faltou (negativo) depois de ida e volta.
    result            numeric(20, 2) NOT NULL,
    exchange_response jsonb NOT NULL,
    reversed_at       timestamptz NOT NULL,
    created_at        timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE reversal;
DROP TABLE execution;
