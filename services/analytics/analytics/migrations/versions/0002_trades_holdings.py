"""Modelo de leitura das ordens: negócios executados e carteira.

Revision ID: 0002
Revises: 0001
"""

from alembic import op

revision = "0002"
down_revision = "0001"
branch_labels = None
depends_on = None


def upgrade() -> None:
    # Um negócio por ordem executada. É a base do cálculo de rentabilidade.
    op.execute(
        """
        CREATE TABLE trade_view (
            order_id        uuid PRIMARY KEY,
            account_id      uuid NOT NULL,
            symbol          text NOT NULL,
            side            text NOT NULL CHECK (side IN ('buy', 'sell')),
            quantity        numeric(28, 10) NOT NULL,
            price           numeric(28, 10) NOT NULL,
            amount          numeric(20, 2) NOT NULL,
            fee             numeric(20, 2) NOT NULL,
            executed_at     timestamptz NOT NULL,
            -- Quanto o negócio mexeu no valor investido da carteira: positivo na
            -- compra, negativo na venda. Serve para desfazer o negócio.
            invested_delta  numeric(20, 2) NOT NULL,
            -- Preenchidos se a execução chegou tarde e foi desfeita na corretora.
            reversed_at     timestamptz,
            reversal_result numeric(20, 2)
        )
        """
    )
    op.execute("CREATE INDEX trade_view_account_idx ON trade_view (account_id, executed_at DESC)")

    # A carteira: quanto há de cada ativo em cada conta, e quanto custou.
    op.execute(
        """
        CREATE TABLE holding_view (
            account_id uuid NOT NULL,
            symbol     text NOT NULL,
            quantity   numeric(28, 10) NOT NULL,
            -- Total pago pelo que está na carteira, com as taxas.
            invested   numeric(20, 2) NOT NULL,
            -- Calculado pelo banco: a projeção só soma quantity e invested.
            avg_cost   numeric(28, 10)
                       GENERATED ALWAYS AS (invested / NULLIF(quantity, 0)) STORED,
            updated_at timestamptz NOT NULL DEFAULT now(),
            PRIMARY KEY (account_id, symbol)
        )
        """
    )


def downgrade() -> None:
    op.execute("DROP TABLE holding_view")
    op.execute("DROP TABLE trade_view")
