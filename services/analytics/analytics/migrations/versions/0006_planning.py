"""Salários e financiamentos no modelo de leitura, para as projeções (ADR-029).

Revision ID: 0006
Revises: 0005
"""

from alembic import op

revision = "0006"
down_revision = "0005"
branch_labels = None
depends_on = None


def upgrade() -> None:
    # Os salários, do salary.updated: fica o estado de maior versão. Um salário
    # encerrado continua aqui, com active falso.
    op.execute(
        """
        CREATE TABLE salary_view (
            salary_id      uuid PRIMARY KEY,
            name           text NOT NULL,
            gross          numeric(20, 2) NOT NULL,
            net            numeric(20, 2) NOT NULL,
            pay_day        integer NOT NULL,
            account_id     uuid,
            fgts           boolean NOT NULL,
            vacation_month integer,
            active         boolean NOT NULL,
            version        bigint NOT NULL,
            updated_at     timestamptz NOT NULL
        )
        """
    )

    # Os financiamentos, do loan.updated: as condições e o último saldo
    # devedor informado. A dívida em si também está em account_view (a conta
    # do financiamento), pelo balance.updated.
    op.execute(
        """
        CREATE TABLE loan_view (
            loan_id          uuid PRIMARY KEY,
            name             text NOT NULL,
            lender           text NOT NULL,
            system           text NOT NULL,
            annual_rate      numeric(7, 4) NOT NULL,
            monthly_fees     numeric(20, 2) NOT NULL,
            original_amount  numeric(20, 2),
            outstanding      numeric(20, 2) NOT NULL,
            remaining_months integer NOT NULL,
            next_due_date    date NOT NULL,
            as_of            date NOT NULL,
            version          bigint NOT NULL,
            updated_at       timestamptz NOT NULL
        )
        """
    )


def downgrade() -> None:
    op.execute("DROP TABLE loan_view")
    op.execute("DROP TABLE salary_view")
