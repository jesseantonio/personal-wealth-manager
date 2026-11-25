-- A compra de um plano DCA espera a aprovação da pessoa (ADR-037): no modo
-- order, o sinal nasce pendente; aprovado, cria a ordem pela saga; dispensado,
-- não compra nada. Um sinal é decidido uma vez só.

-- +goose Up
ALTER TABLE dca_signal DROP CONSTRAINT dca_signal_status_check;
ALTER TABLE dca_signal
    ADD CONSTRAINT dca_signal_status_check
        CHECK (status IN ('alerted', 'pending', 'ordered', 'rejected', 'dismissed')),
    ADD COLUMN decided_at timestamptz;

-- +goose Down
ALTER TABLE dca_signal DROP COLUMN decided_at;
ALTER TABLE dca_signal DROP CONSTRAINT dca_signal_status_check;
ALTER TABLE dca_signal
    ADD CONSTRAINT dca_signal_status_check CHECK (status IN ('alerted', 'ordered', 'rejected'));
