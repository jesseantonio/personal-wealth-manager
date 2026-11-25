-- O histórico diário de cada ativo negociado, para o backtest (ADR-037): o
-- fechamento de cada dia (UTC), em reais, como a corretora mostra.
--
-- É também o que impede publicar o mesmo histórico duas vezes: o
-- market.history.updated só sai quando um fechamento entra ou muda.

-- +goose Up
CREATE TABLE price_daily (
    symbol     text NOT NULL,
    day        date NOT NULL,
    close      numeric(28, 10) NOT NULL CHECK (close > 0),
    source     text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (symbol, day)
);

-- +goose Down
DROP TABLE price_daily;
