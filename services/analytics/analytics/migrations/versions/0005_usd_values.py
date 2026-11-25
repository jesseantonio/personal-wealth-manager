"""Valores em dólar: a carteira e o histórico também em US$.

A cotação do dólar chega como qualquer outra (market.price.updated, símbolo
USD): quantos reais vale um dólar. A conversão é feita aqui, em numeric, e não
na tela: dinheiro não passa por ponto flutuante.

Revision ID: 0005
Revises: 0004
"""

import importlib.util
from pathlib import Path
from types import ModuleType

from alembic import op

revision = "0005"
down_revision = "0004"
branch_labels = None
depends_on = None

# O símbolo da cotação do dólar em price_view e price_daily_view.
USD = "USD"

# A carteira a valor de mercado, em reais e em dólar. Um ativo que ainda não
# tem cotação vale o que custou; sem a cotação do dólar, os valores em dólar
# ficam vazios.
HOLDING_VALUED = f"""
    CREATE VIEW holding_valued AS
    SELECT h.account_id, h.symbol, h.quantity, h.invested, h.avg_cost, h.updated_at,
           p.price, p.quoted_at AS price_at,
           coalesce(round(h.quantity * p.price, 2), h.invested) AS market_value,
           round(h.quantity * p.price, 2) - h.invested AS result,
           -- Uma cotação do dólar zerada (o contrato aceita "0") deixa os valores
           -- em dólar vazios, em vez de quebrar a leitura com divisão por zero.
           round(p.price / nullif(fx.price, 0), 2) AS price_usd,
           round(coalesce(h.quantity * p.price, h.invested) / nullif(fx.price, 0), 2)
               AS market_value_usd
      FROM holding_view h
      LEFT JOIN price_view p USING (symbol)
      LEFT JOIN price_view fx ON fx.symbol = '{USD}'
"""

# O histórico do patrimônio, como na 0004, com o valor de mercado da carteira
# também em dólar: o de cada dia dividido pela última cotação do dólar
# conhecida até o dia. A busca dessa cotação usa a chave de price_daily_view
# (símbolo e dia), de trás para frente: uma linha por dia do histórico.
NET_WORTH_DAILY = f"""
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
        -- Um dia de preço (ou de dólar) só é um ponto do histórico se já havia carteira.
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
           round(coalesce(h.market_value, 0)
                 / (SELECT nullif(f.close, 0) FROM price_daily_view f
                     WHERE f.symbol = '{USD}' AND f.day <= c.day
                     ORDER BY f.day DESC
                     LIMIT 1), 2)::numeric(20, 2) AS market_value_usd,
           (c.cash + coalesce(h.market_value, 0))::numeric(20, 2) AS total
      FROM cash c
      LEFT JOIN holdings h USING (day)
     -- Depois que a carteira é toda vendida, um dia em que só o preço mudou
     -- não muda o patrimônio: não é um ponto do histórico.
     WHERE coalesce(h.held, false)
        OR c.day IN (SELECT day FROM cash_change UNION SELECT day FROM holding_change)
"""


def upgrade() -> None:
    op.execute("DROP VIEW net_worth_daily")
    op.execute("DROP VIEW holding_valued")
    op.execute(HOLDING_VALUED)
    op.execute(NET_WORTH_DAILY)


def _previous() -> ModuleType:
    """A migração 0004, de onde vêm as views que a 0005 troca."""
    path = Path(__file__).with_name("0004_market_prices_rates.py")
    spec = importlib.util.spec_from_file_location("analytics_migration_0004", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def downgrade() -> None:
    previous = _previous()
    op.execute("DROP VIEW net_worth_daily")
    op.execute("DROP VIEW holding_valued")
    op.execute(previous.HOLDING_VALUED)
    op.execute(previous.NET_WORTH_DAILY)
