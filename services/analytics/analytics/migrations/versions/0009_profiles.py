"""Os resumos por perfil (ADR-036).

Cada conta e cada salário é de um perfil, uma pessoa: o balance.updated e o
salary.updated levam o `profileId` (sem ele, o perfil Principal). O resto é
do perfil pela conta: lançamentos, negócios, a carteira e os financiamentos.

- `account_view` e `salary_view` guardam o perfil, do estado de maior versão:
  uma conta que muda de perfil leva junto o histórico dela;
- `spending_monthly` passa a somar por conta também, para os gastos de um
  perfil serem só os das contas dele;
- o histórico do patrimônio e a carteira hora a hora viram funções com o
  perfil (`net_worth_daily_for`, `holding_hourly_for`). Com nulo, valem para
  todas as contas, e as views `net_worth_daily` e `holding_hourly` são isso:
  a mesma conta, num lugar só.

Os gastos já somados antes desta migração não têm conta: ficam com a conta
nula (o UUID zero), fora de todo perfil, até o modelo ser remontado a partir
do stream EVT (`scripts/remontar-analytics.sh`).

Revision ID: 0009
Revises: 0008
"""

import importlib.util
from pathlib import Path
from types import ModuleType

from alembic import op

revision = "0009"
down_revision = "0008"
branch_labels = None
depends_on = None

# O perfil Principal, criado pela migração 00004 do Core.
DEFAULT_PROFILE = "0193a1c4-0000-7000-8000-000000000001"
NO_ACCOUNT = "00000000-0000-0000-0000-000000000000"

# As linhas que entram no cálculo: as das contas do perfil, ou todas, com nulo.
MY_ACCOUNTS = """
        SELECT account_id FROM account_view
         WHERE p_profile IS NULL OR profile_id = p_profile
"""
MY_BALANCE = f"""my_balance AS (
        SELECT * FROM account_balance_version
         WHERE p_profile IS NULL OR account_id IN ({MY_ACCOUNTS})
    ),"""
MY_TRADES = f"""my_trades AS (
        SELECT * FROM trade_view
         WHERE p_profile IS NULL OR account_id IN ({MY_ACCOUNTS})
    ),"""
SWAPS = {"account_balance_version": "my_balance", "trade_view": "my_trades"}


def _migration(name: str) -> ModuleType:
    path = Path(__file__).with_name(name)
    spec = importlib.util.spec_from_file_location(f"analytics_migration_{path.stem}", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def _function(view_sql: str, view: str, columns: str, ctes: str, swaps: dict[str, int]) -> str:
    """A view de antes como função do perfil: cada tabela de swaps (com quantas
    vezes ela aparece) trocada pela mesma tabela só com as linhas do perfil."""
    body = view_sql
    for table, count in swaps.items():
        found = body.count(f"FROM {table}\n")
        assert found == count, (view, table, found)
        body = body.replace(f"FROM {table}\n", f"FROM {SWAPS[table]}\n")
    header = f"CREATE VIEW {view} AS\n    WITH "
    assert body.count(header) == 1, view
    body = body.replace(header, f"WITH {ctes}\n    ")
    return f"""
    CREATE FUNCTION {view}_for(p_profile uuid)
    RETURNS TABLE ({columns})
    LANGUAGE sql STABLE
    -- Os nomes das tabelas valem no schema do Analytics, como numa view, e não
    -- no de quem chama (os scripts consultam analytics.net_worth_daily de fora).
    SET search_path FROM CURRENT
    AS $fn$
    {body}
    $fn$
    """


def upgrade() -> None:
    op.execute(
        f"ALTER TABLE account_view ADD COLUMN profile_id uuid NOT NULL DEFAULT '{DEFAULT_PROFILE}'"
    )
    op.execute(
        f"ALTER TABLE salary_view ADD COLUMN profile_id uuid NOT NULL DEFAULT '{DEFAULT_PROFILE}'"
    )
    op.execute("CREATE INDEX account_view_profile_idx ON account_view (profile_id)")

    op.execute(
        f"ALTER TABLE spending_monthly ADD COLUMN account_id uuid NOT NULL DEFAULT '{NO_ACCOUNT}'"
    )
    op.execute("ALTER TABLE spending_monthly ALTER COLUMN account_id DROP DEFAULT")
    op.execute("ALTER TABLE spending_monthly DROP CONSTRAINT spending_monthly_pkey")
    op.execute("ALTER TABLE spending_monthly ADD PRIMARY KEY (month, kind, category, account_id)")

    net_worth = _migration("0007_business_day_history.py").NET_WORTH_DAILY
    hourly = _migration("0008_hourly_holdings.py").HOLDING_HOURLY
    op.execute("DROP VIEW net_worth_daily")
    op.execute("DROP VIEW holding_hourly")
    op.execute(
        _function(
            net_worth,
            "net_worth_daily",
            "day date, cash numeric, invested numeric, market_value numeric,"
            " market_value_usd numeric, total numeric",
            MY_BALANCE + "\n    " + MY_TRADES,
            {"account_balance_version": 1, "trade_view": 2},
        )
    )
    op.execute(
        _function(
            hourly,
            "holding_hourly",
            "hour timestamptz, invested numeric, market_value numeric, market_value_usd numeric",
            MY_TRADES,
            {"trade_view": 2},
        )
    )
    op.execute("CREATE VIEW net_worth_daily AS SELECT * FROM net_worth_daily_for(NULL)")
    op.execute("CREATE VIEW holding_hourly AS SELECT * FROM holding_hourly_for(NULL)")


def downgrade() -> None:
    op.execute("DROP VIEW holding_hourly")
    op.execute("DROP VIEW net_worth_daily")
    op.execute("DROP FUNCTION holding_hourly_for(uuid)")
    op.execute("DROP FUNCTION net_worth_daily_for(uuid)")
    op.execute(_migration("0008_hourly_holdings.py").HOLDING_HOURLY)
    op.execute(_migration("0007_business_day_history.py").NET_WORTH_DAILY)
    # As somas de contas diferentes, no mesmo mês e categoria, voltam a ser uma linha.
    op.execute(
        """
        CREATE TABLE spending_merged AS
        SELECT month, kind, category, sum(total) AS total, sum(entries)::integer AS entries
          FROM spending_monthly GROUP BY month, kind, category
        """
    )
    op.execute("DELETE FROM spending_monthly")
    op.execute("ALTER TABLE spending_monthly DROP CONSTRAINT spending_monthly_pkey")
    op.execute("ALTER TABLE spending_monthly DROP COLUMN account_id")
    op.execute("ALTER TABLE spending_monthly ADD PRIMARY KEY (month, kind, category)")
    op.execute("INSERT INTO spending_monthly SELECT * FROM spending_merged")
    op.execute("DROP TABLE spending_merged")
    op.execute("DROP INDEX account_view_profile_idx")
    op.execute("ALTER TABLE salary_view DROP COLUMN profile_id")
    op.execute("ALTER TABLE account_view DROP COLUMN profile_id")
