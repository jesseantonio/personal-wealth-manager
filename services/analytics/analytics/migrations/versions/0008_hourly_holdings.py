"""A carteira hora a hora, para o gráfico de uma carteira com menos de dois dias (ADR-035).

O histórico do patrimônio tem um ponto por dia. Uma carteira comprada hoje tem
um dia só, e o gráfico de Investimentos ficava vazio até o dia seguinte. Aqui,
a cotação de cada ativo também é guardada por hora (o fechamento da hora, como
o do dia), e `holding_hourly` vale a carteira em cada hora.

A hora é a hora cheia do instante, truncada em UTC: no fuso do usuário
(`America/Sao_Paulo`, três horas inteiras de diferença) é a mesma hora cheia.
A API mostra a hora no fuso do usuário.

Revision ID: 0008
Revises: 0007
"""

from alembic import op

revision = "0008"
down_revision = "0007"
branch_labels = None
depends_on = None

USD = "USD"

# O mesmo cálculo da carteira em net_worth_daily, por hora em vez de por dia.
HOLDING_HOURLY = f"""
    CREATE VIEW holding_hourly AS
    WITH holding_change AS (
        SELECT symbol, hour, sum(quantity) AS quantity, sum(invested) AS invested
          FROM (SELECT symbol, date_trunc('hour', executed_at, 'UTC') AS hour,
                       CASE side WHEN 'buy' THEN quantity ELSE -quantity END AS quantity,
                       invested_delta AS invested
                  FROM trade_view
                UNION ALL
                SELECT symbol, date_trunc('hour', reversed_at, 'UTC'),
                       CASE side WHEN 'buy' THEN -quantity ELSE quantity END,
                       -invested_delta
                  FROM trade_view
                 WHERE reversed_at IS NOT NULL) trade
         GROUP BY symbol, hour
    ),
    hours AS (
        SELECT hour FROM holding_change
        UNION
        -- Uma hora de preço só é um ponto se já havia carteira.
        SELECT hour FROM price_hourly_view
         WHERE hour >= (SELECT min(hour) FROM holding_change)
    ),
    filled AS (
        SELECT d.hour, s.symbol, p.close,
               sum(coalesce(h.quantity, 0)) OVER until_hour AS quantity,
               sum(coalesce(h.invested, 0)) OVER until_hour AS invested,
               -- As linhas com o mesmo número usam o mesmo preço, o último conhecido.
               count(p.close) OVER until_hour AS price_run
          FROM hours d
         CROSS JOIN (SELECT DISTINCT symbol FROM holding_change) s
          LEFT JOIN holding_change h ON h.symbol = s.symbol AND h.hour = d.hour
          LEFT JOIN price_hourly_view p ON p.symbol = s.symbol AND p.hour = d.hour
        WINDOW until_hour AS (PARTITION BY s.symbol ORDER BY d.hour)
    ),
    holdings AS (
        SELECT hour, sum(invested) AS invested, bool_or(quantity > 0) AS held,
               sum(coalesce(round(quantity * last_close, 2), invested)) AS market_value
          FROM (SELECT hour, quantity, invested,
                       max(close) OVER (PARTITION BY symbol, price_run) AS last_close
                  FROM filled) valued
         GROUP BY hour
    )
    SELECT h.hour,
           h.invested::numeric(20, 2) AS invested,
           h.market_value::numeric(20, 2) AS market_value,
           round(h.market_value
                 / (SELECT nullif(f.close, 0) FROM price_hourly_view f
                     WHERE f.symbol = '{USD}' AND f.hour <= h.hour
                     ORDER BY f.hour DESC
                     LIMIT 1), 2)::numeric(20, 2) AS market_value_usd
      FROM holdings h
     -- Depois que a carteira é toda vendida, uma hora em que só o preço mudou
     -- não é um ponto.
     WHERE h.held OR h.hour IN (SELECT hour FROM holding_change)
"""


def upgrade() -> None:
    # O fechamento de cada hora: a cotação mais recente entre as daquela hora.
    op.execute(
        """
        CREATE TABLE price_hourly_view (
            symbol    text NOT NULL,
            hour      timestamptz NOT NULL,
            close     numeric(28, 10) NOT NULL,
            quoted_at timestamptz NOT NULL,
            PRIMARY KEY (symbol, hour)
        )
        """
    )
    op.execute(HOLDING_HOURLY)


def downgrade() -> None:
    op.execute("DROP VIEW holding_hourly")
    op.execute("DROP TABLE price_hourly_view")
