-- Tabelas comuns a todo schema de serviço: outbox e inbox.
-- Aplicadas por db.MigrateBase, com tabela de versão própria (pwm_base_version).

-- +goose Up
CREATE TABLE outbox (
    id              uuid PRIMARY KEY,                    -- = messageId
    subject         text NOT NULL,
    envelope        jsonb NOT NULL,
    headers         jsonb NOT NULL DEFAULT '{}'::jsonb,  -- traceparent etc.
    created_at      timestamptz NOT NULL DEFAULT now(),
    published_at    timestamptz,
    -- Uma linha que o broker recusa não trava as outras: ela ganha uma espera
    -- crescente e o motivo fica registrado.
    attempts        integer NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    last_error      text
);

-- O publicador só olha o que ainda não saiu.
CREATE INDEX outbox_pending_idx ON outbox (created_at, id) WHERE published_at IS NULL;
-- A limpeza apaga o que já foi publicado há mais tempo.
CREATE INDEX outbox_published_idx ON outbox (published_at) WHERE published_at IS NOT NULL;

-- Acorda o publicador na hora (ADR-018). O canal leva o nome do schema.
-- +goose StatementBegin
CREATE FUNCTION outbox_notify() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('outbox_' || TG_TABLE_SCHEMA, '');
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER outbox_notify
    AFTER INSERT ON outbox
    FOR EACH STATEMENT EXECUTE FUNCTION outbox_notify();

CREATE TABLE inbox (
    message_id   uuid NOT NULL,
    consumer     text NOT NULL,
    processed_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (message_id, consumer)
);

CREATE INDEX inbox_processed_at_idx ON inbox (processed_at);

-- +goose Down
DROP TABLE inbox;
DROP TRIGGER outbox_notify ON outbox;
DROP FUNCTION outbox_notify();
DROP TABLE outbox;
