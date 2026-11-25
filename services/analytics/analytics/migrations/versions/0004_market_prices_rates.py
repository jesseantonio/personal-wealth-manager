"""Cotações e taxas no modelo de leitura, e o patrimônio a valor de mercado.

Revision ID: 0004
Revises: 0003
"""

from alembic import op

revision = "0004"
down_revision = "0003"
branch_labels = None
depends_on = None

# A carteira a valor de mercado: a quantidade vezes a última cotação. Um ativo
# que ainda não tem cotação vale o que custou. A regra fica aqui, e os
# endpoints só leem.
HOLDING_VALUED = """
    CREATE VIEW holding_valued AS
    SELECT h.account_id, h.symbol, h.quantity, h.invested, h.avg_cost, h.updated_at,
           p.price, p.quoted_at AS price_at,
           coalesce(round(h.quantity * p.price, 2), h.invested) AS market_value,
           round(h.quantity * p.price, 2) - h.invested AS result
      FROM holding_view h
      LEFT JOIN price_view p USING (symbol)
"""

# O patrimônio ao fim de cada dia em que algo mudou: saldo, negócio ou preço.
#
# Cada ativo vale a quantidade que havia no dia vezes o último preço conhecido
# até o dia. Enquanto um ativo não tem preço nenhum, vale o que custou. Como
# na versão anterior, é uma consulta sobre dados que não dependem da ordem de
# chegada dos eventos, numa passada só: tudo é soma acumulada por dia.
NET_WORTH_DAILY = """
    CREATE VIEW net_worth_daily AS
    WITH cash_change AS (
        SELECT day, sum(moved) AS cash
          FROM (SELECT day,
                       balance - lag(balance, 1, 0::numeric)
                                     OVER (PARTITION BY account_id ORDER BY day) AS moved
                  FROM account_balance_daily) closing
         GROUP BY day
    ),
    holding_change AS (
        SELECT symbol, day, sum(quantity) AS quantity, sum(invested) AS invested
          FROM (SELECT symbol, executed_on AS day,
                       CASE side WHEN 'buy' THEN quantity ELSE -quantity END AS quantity,
                       invested_delta AS invested
                  FROM trade_view
                UNION ALL
                SELECT symbol, reversed_on,
                       CASE side WHEN 'buy' THEN -quantity ELSE quantity END,
                       -invested_delta
                  FROM trade_view
                 WHERE reversed_on IS NOT NULL) trade
         GROUP BY symbol, day
    ),
    days AS (
        SELECT day FROM cash_change
        UNION
        SELECT day FROM holding_change
        UNION
        -- Um dia de preço só é um ponto do histórico se já havia carteira.
        SELECT day FROM price_daily_view
         WHERE day >= (SELECT min(day) FROM holding_change)
    ),
    filled AS (
        SELECT d.day, s.symbol, p.close,
               sum(coalesce(h.quantity, 0)) OVER until_day AS quantity,
               sum(coalesce(h.invested, 0)) OVER until_day AS invested,
               -- Quantos preços houve até o dia: as linhas com o mesmo número
               -- usam o mesmo preço, o último conhecido.
               count(p.close) OVER until_day AS price_run
          FROM days d
         CROSS JOIN (SELECT DISTINCT symbol FROM holding_change) s
          LEFT JOIN holding_change h ON h.symbol = s.symbol AND h.day = d.day
          LEFT JOIN price_daily_view p ON p.symbol = s.symbol AND p.day = d.day
        WINDOW until_day AS (PARTITION BY s.symbol ORDER BY d.day)
    ),
    holdings AS (
        SELECT day, sum(invested) AS invested, bool_or(quantity > 0) AS held,
               sum(coalesce(round(quantity * last_close, 2), invested)) AS market_value
          FROM (SELECT day, quantity, invested,
                       max(close) OVER (PARTITION BY symbol, price_run) AS last_close
                  FROM filled) valued
         GROUP BY day
    ),
    cash AS (
        SELECT d.day, sum(coalesce(c.cash, 0)) OVER (ORDER BY d.day) AS cash
          FROM days d
          LEFT JOIN cash_change c USING (day)
    )
    SELECT c.day,
           c.cash::numeric(20, 2) AS cash,
           coalesce(h.invested, 0)::numeric(20, 2) AS invested,
           coalesce(h.market_value, 0)::numeric(20, 2) AS market_value,
           (c.cash + coalesce(h.market_value, 0))::numeric(20, 2) AS total
      FROM cash c
      LEFT JOIN holdings h USING (day)
     -- Depois que a carteira é toda vendida, um dia em que só o preço mudou
     -- não muda o patrimônio: não é um ponto do histórico.
     WHERE coalesce(h.held, false)
        OR c.day IN (SELECT day FROM cash_change UNION SELECT day FROM holding_change)
"""


def upgrade() -> None:
    # A cotação mais recente de cada ativo. Vem do market.price.updated: fica
    # a de quoted_at mais novo, chegue na ordem que chegar.
    op.execute(
        """
        CREATE TABLE price_view (
            symbol    text PRIMARY KEY,
            price     numeric(28, 10) NOT NULL,
            currency  char(3) NOT NULL,
            source    text NOT NULL,
            quoted_at timestamptz NOT NULL
        )
        """
    )

    # O fechamento de cada dia: a cotação mais recente daquele dia, no fuso do
    # usuário.
    op.execute(
        """
        CREATE TABLE price_daily_view (
            symbol    text NOT NULL,
            day       date NOT NULL,
            close     numeric(28, 10) NOT NULL,
            quoted_at timestamptz NOT NULL,
            PRIMARY KEY (symbol, day)
        )
        """
    )

    # A taxa de cada índice (CDI, IPCA) em cada mês, em porcento.
    op.execute(
        """
        CREATE TABLE index_rate_view (
            index_name   text NOT NULL,
            month        date NOT NULL,
            rate         numeric(12, 6) NOT NULL,
            source       text NOT NULL,
            collected_at timestamptz NOT NULL,
            PRIMARY KEY (index_name, month)
        )
        """
    )

    op.execute(HOLDING_VALUED)

    op.execute("DROP VIEW net_worth_daily")
    op.execute(NET_WORTH_DAILY)


def downgrade() -> None:
    # A view volta a ser a da 0003, que não conhece preço.
    op.execute("DROP VIEW net_worth_daily")
    op.execute(
        """
        CREATE VIEW net_worth_daily AS
        WITH change AS (
            SELECT day, sum(cash) AS cash, sum(invested) AS invested
              FROM (SELECT day,
                           balance - lag(balance, 1, 0::numeric)
                                         OVER (PARTITION BY account_id ORDER BY day) AS cash,
                           0::numeric AS invested
                      FROM account_balance_daily
                    UNION ALL
                    SELECT executed_on, 0, invested_delta FROM trade_view
                    UNION ALL
                    SELECT reversed_on, 0, -invested_delta FROM trade_view
                     WHERE reversed_on IS NOT NULL) moved
             GROUP BY day
        )
        SELECT day,
               (sum(cash) OVER until_day)::numeric(20, 2) AS cash,
               (sum(invested) OVER until_day)::numeric(20, 2) AS invested,
               (sum(cash + invested) OVER until_day)::numeric(20, 2) AS total
          FROM change
        WINDOW until_day AS (ORDER BY day)
        """
    )
    op.execute("DROP VIEW holding_valued")
    op.execute("DROP TABLE index_rate_view")
    op.execute("DROP TABLE price_daily_view")
    op.execute("DROP TABLE price_view")
