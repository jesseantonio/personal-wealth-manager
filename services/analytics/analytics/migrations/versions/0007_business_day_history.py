"""O histórico do patrimônio pela data de negócio (ADR-034).

Até a 0006, o saldo de cada dia era o fechamento pelo dia em que o evento foi
gravado. Quem lança o extrato de setembro hoje via o histórico inteiro cair
num dia só, e o gráfico não aparecia. Aqui, cada mudança de saldo vai para o
dia dela:

- lançamento e transferência: a data de negócio (`occurredOn` do
  `transaction.recorded` de mesma `accountVersion`);
- ordens (reserva, execução, compensação) e saldo informado depois do
  primeiro: o dia em que aconteceram;
- abertura da conta e primeiro saldo informado: são o saldo de partida da
  conta e valem para todo o histórico.

Tudo continua sendo uma view sobre tabelas que não dependem da ordem de
chegada: cada versão de saldo e cada lançamento entram uma vez só.

Revision ID: 0007
Revises: 0006
"""

import importlib.util
from pathlib import Path
from types import ModuleType

from alembic import op

revision = "0007"
down_revision = "0006"
branch_labels = None
depends_on = None

USD = "USD"

# O histórico do patrimônio da 0005, com o caixa pela data de negócio. A
# carteira não muda: o dia de cada negócio já é o dia em que ele aconteceu.
NET_WORTH_DAILY = f"""
    CREATE VIEW net_worth_daily AS
    WITH balance_move AS (
        -- Quanto cada versão mudou o saldo da conta, e o motivo. Uma versão que
        -- ainda não chegou fica somada à seguinte, até chegar.
        SELECT account_id, version, reason, day,
               balance - lag(balance, 1, 0::numeric)
                             OVER (PARTITION BY account_id ORDER BY version) AS moved,
               row_number() OVER (PARTITION BY account_id, reason ORDER BY version) AS nth
          FROM account_balance_version
    ),
    dated AS (
        -- O dia de cada mudança. Nulo é o saldo de partida da conta.
        SELECT m.moved,
               CASE
                   WHEN m.reason = 'account_opened' THEN NULL
                   WHEN m.reason = 'snapshot' AND m.nth = 1 THEN NULL
                   WHEN m.reason IN ('transaction', 'transfer') THEN coalesce(
                       (SELECT min(t.occurred_on) FROM transaction_view t
                         WHERE t.account_id = m.account_id
                           AND t.account_version = m.version),
                       -- O lançamento ainda não chegou: fica no dia da gravação até chegar.
                       m.day)
                   ELSE m.day
               END AS day,
               m.day AS recorded_on
          FROM balance_move m
    ),
    opening AS (
        SELECT coalesce(sum(moved), 0) AS cash, min(recorded_on) AS day
          FROM dated
         WHERE day IS NULL
    ),
    cash_change AS (
        SELECT day, sum(moved) AS cash
          FROM dated
         WHERE day IS NOT NULL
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
    moved_days AS (
        SELECT day FROM cash_change
        UNION
        SELECT day FROM holding_change
        UNION
        -- O dia em que o saldo de partida foi informado também é um ponto,
        -- para uma conta sem nenhum movimento ainda ter histórico.
        SELECT day FROM opening WHERE day IS NOT NULL
    ),
    days AS (
        SELECT day FROM moved_days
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
        SELECT d.day,
               (SELECT cash FROM opening)
                 + sum(coalesce(c.cash, 0)) OVER (ORDER BY d.day) AS cash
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
        OR c.day IN (SELECT day FROM moved_days)
"""


def upgrade() -> None:
    # Cada versão do saldo de cada conta, como chegou. Uma versão só entra uma
    # vez; o que muda entre uma e a anterior é calculado na view.
    op.execute(
        """
        CREATE TABLE account_balance_version (
            account_id uuid NOT NULL,
            version    bigint NOT NULL,
            balance    numeric(20, 2) NOT NULL,
            reason     text NOT NULL,
            day        date NOT NULL,
            PRIMARY KEY (account_id, version)
        )
        """
    )
    # Cada lançamento, com a data de negócio e a versão da conta que ele gerou.
    op.execute(
        """
        CREATE TABLE transaction_view (
            transaction_id  uuid PRIMARY KEY,
            account_id      uuid NOT NULL,
            account_version bigint NOT NULL,
            occurred_on     date NOT NULL
        )
        """
    )
    op.execute(
        "CREATE INDEX transaction_view_version_idx"
        " ON transaction_view (account_id, account_version)"
    )
    op.execute("DROP VIEW net_worth_daily")
    op.execute(NET_WORTH_DAILY)


def _previous() -> ModuleType:
    """A migração 0005, de onde vem a view que a 0007 troca."""
    path = Path(__file__).with_name("0005_usd_values.py")
    spec = importlib.util.spec_from_file_location("analytics_migration_0005", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def downgrade() -> None:
    op.execute("DROP VIEW net_worth_daily")
    op.execute(_previous().NET_WORTH_DAILY)
    op.execute("DROP TABLE transaction_view")
    op.execute("DROP TABLE account_balance_version")
