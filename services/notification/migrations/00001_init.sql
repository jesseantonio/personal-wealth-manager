-- Schema inicial do Notification: os avisos enviados.
-- As tabelas outbox e inbox vêm de libs/go/db (tabelas comuns).

-- +goose Up
CREATE TABLE sent_message (
    -- A mensagem que provocou o aviso. Como chave, garante um aviso por evento.
    message_id     uuid PRIMARY KEY,
    correlation_id text NOT NULL,
    type           text NOT NULL,
    -- 'log': sem token do Telegram, o aviso sai só no log.
    channel        text NOT NULL CHECK (channel IN ('log', 'telegram')),
    body           text NOT NULL,
    sent_at        timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX sent_message_correlation_idx ON sent_message (correlation_id);

-- +goose Down
DROP TABLE sent_message;
