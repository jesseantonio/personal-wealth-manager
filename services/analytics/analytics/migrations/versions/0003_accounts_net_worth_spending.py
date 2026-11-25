"""Modelo de leitura do patrimônio: contas, histórico diário e gastos do mês.

Revision ID: 0003
Revises: 0002
"""

from alembic import op
from sqlalchemy import text

from analytics import settings

revision = "0003"
down_revision = "0002"
branch_labels = None
depends_on = None


def upgrade() -> None:
    # Como está cada conta agora. Vem do balance.updated, que leva o estado
    # inteiro: fica a linha de maior versão, chegue na ordem que chegar.
    op.execute(
        """
        CREATE TABLE account_view (
            account_id  uuid PRIMARY KEY,
            name        text NOT NULL,
            institution text NOT NULL,
            type        text NOT NULL,
            currency    char(3) NOT NULL,
            available   numeric(20, 2) NOT NULL,
            reserved    numeric(20, 2) NOT NULL,
            balance     numeric(20, 2) GENERATED ALWAYS AS (available + reserved) STORED,
            version     bigint NOT NULL,
            -- A hora do evento, e não a do processamento: reconstruir o modelo
            -- de leitura dá exatamente a mesma linha.
            updated_at  timestamptz NOT NULL
        )
        """
    )

    # O saldo de fechamento de cada conta, em cada dia em que ela mudou. Fica
    # o estado de maior versão do dia. Num dia sem linha, vale o do dia
    # anterior mais próximo.
    op.execute(
        """
        CREATE TABLE account_balance_daily (
            account_id uuid NOT NULL,
            day        date NOT NULL,
            balance    numeric(20, 2) NOT NULL,
            version    bigint NOT NULL,
            PRIMARY KEY (account_id, day)
        )
        """
    )

    # Receitas e gastos somados por mês e categoria. Transferências não entram.
    op.execute(
        """
        CREATE TABLE spending_monthly (
            month    date NOT NULL,
            kind     text NOT NULL CHECK (kind IN ('income', 'expense')),
            category text NOT NULL,
            total    numeric(20, 2) NOT NULL,
            entries  integer NOT NULL,
            PRIMARY KEY (month, kind, category)
        )
        """
    )

    # O dia de cada negócio e de cada estorno, no fuso do usuário.
    op.execute("ALTER TABLE trade_view ADD COLUMN executed_on date, ADD COLUMN reversed_on date")
    op.get_bind().execute(
        text(
            """
            UPDATE trade_view
               SET executed_on = (executed_at AT TIME ZONE :tz)::date,
                   reversed_on = (reversed_at AT TIME ZONE :tz)::date
            """
        ),
        {"tz": settings.REPORT_TIMEZONE},
    )
    op.execute("ALTER TABLE trade_view ALTER COLUMN executed_on SET NOT NULL")

    # O patrimônio ao fim de cada dia em que algo mudou: o saldo de todas as
    # contas mais o que está investido, pelo custo. É uma consulta sobre as
    # tabelas acima, e não uma tabela mantida evento a evento: o resultado não
    # depende da ordem em que os eventos chegaram.
    #
    # É uma passada só: cada linha vira quanto mudou naquele dia (o fechamento
    # da conta menos o fechamento anterior dela; o custo que cada negócio pôs
    # ou tirou da carteira), e o patrimônio do dia é a soma acumulada até ele.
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


def downgrade() -> None:
    op.execute("DROP VIEW net_worth_daily")
    op.execute("ALTER TABLE trade_view DROP COLUMN executed_on, DROP COLUMN reversed_on")
    op.execute("DROP TABLE spending_monthly")
    op.execute("DROP TABLE account_balance_daily")
    op.execute("DROP TABLE account_view")
