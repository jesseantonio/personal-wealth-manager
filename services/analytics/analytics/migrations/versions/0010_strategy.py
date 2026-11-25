"""A estratégia DCA (ADR-037): o histórico diário para o backtest e os sinais
dos planos.

- `price_history_view`: o fechamento de cada dia (UTC) de cada ativo, do
  market.history.updated. O evento leva o histórico inteiro; `price_history_meta`
  guarda até que dia cada ativo já foi aplicado, para um evento mais velho,
  chegando depois, não apagar os dias que um mais novo trouxe;
- `signal_view`: cada sinal de um plano DCA (strategy.signal.raised), com a
  ordem que ele criou. O acerto de cada alerta é calculado na leitura, pelo
  preço do dia do sinal e o preço de agora: não depende da ordem de chegada.

Revision ID: 0010
Revises: 0009
"""

from alembic import op

revision = "0010"
down_revision = "0009"
branch_labels = None
depends_on = None


def upgrade() -> None:
    op.execute(
        """
        CREATE TABLE price_history_view (
            symbol text NOT NULL,
            day    date NOT NULL,
            close  numeric(28, 10) NOT NULL,
            PRIMARY KEY (symbol, day)
        )
        """
    )
    op.execute(
        """
        CREATE TABLE price_history_meta (
            symbol     text PRIMARY KEY,
            source     text NOT NULL,
            first_day  date NOT NULL,
            through    date NOT NULL,
            applied_at timestamptz NOT NULL DEFAULT now()
        )
        """
    )
    op.execute(
        """
        CREATE TABLE signal_view (
            signal_id  uuid PRIMARY KEY,
            plan_id    uuid NOT NULL,
            account_id uuid NOT NULL,
            symbol     text NOT NULL,
            amount     numeric(20, 2) NOT NULL,
            due_on     date NOT NULL,
            mode       text NOT NULL CHECK (mode IN ('alert', 'order')),
            status     text NOT NULL CHECK (status IN ('alerted', 'ordered', 'rejected')),
            order_id   uuid,
            raised_at  timestamptz NOT NULL
        )
        """
    )
    op.execute("CREATE INDEX signal_view_account_idx ON signal_view (account_id, raised_at)")


def downgrade() -> None:
    op.execute("DROP TABLE signal_view")
    op.execute("DROP TABLE price_history_meta")
    op.execute("DROP TABLE price_history_view")
