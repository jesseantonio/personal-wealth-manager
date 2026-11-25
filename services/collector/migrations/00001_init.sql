-- Schema do Collector: cotações e taxas de índices.
-- As tabelas outbox e inbox vêm de libs/go/db (tabelas comuns).

-- +goose Up

-- A cotação mais recente de cada ativo. É também o que impede publicar a
-- mesma cotação duas vezes: só uma cotação mais nova muda a linha.
--
-- O histórico não fica aqui: cada cotação vira um evento, e o fechamento de
-- cada dia é do modelo de leitura do Analytics, no fuso do usuário.
CREATE TABLE quote_latest (
    symbol     text PRIMARY KEY,
    price      numeric(28, 10) NOT NULL CHECK (price > 0),
    source     text NOT NULL,
    quoted_at  timestamptz NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- A taxa de um índice num mês, em porcento ("1.02" é 1,02%).
CREATE TABLE index_rate (
    index_name text NOT NULL CHECK (index_name IN ('cdi', 'ipca')),
    month      date NOT NULL CHECK (extract(day FROM month) = 1),
    rate       numeric(12, 6) NOT NULL,
    source     text NOT NULL CHECK (source IN ('fixture', 'bcb')),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (index_name, month)
);

-- +goose Down
DROP TABLE index_rate;
DROP TABLE quote_latest;
