"""A compra de um plano DCA espera a aprovação (ADR-037).

No modo order, o sinal nasce pendente (strategy.signal.raised com status
pending), e a decisão chega depois, em strategy.signal.decided. A decisão fica
numa tabela própria e é juntada ao sinal na leitura: os dois eventos podem
chegar em qualquer ordem (na reconstrução, cada um vem por um consumidor), e o
resultado é o mesmo.

Revision ID: 0011
Revises: 0010
"""

from alembic import op

revision = "0011"
down_revision = "0010"
branch_labels = None
depends_on = None


def upgrade() -> None:
    op.execute("ALTER TABLE signal_view DROP CONSTRAINT signal_view_status_check")
    op.execute(
        "ALTER TABLE signal_view ADD CONSTRAINT signal_view_status_check"
        " CHECK (status IN ('alerted', 'pending', 'ordered', 'rejected'))"
    )
    op.execute(
        """
        CREATE TABLE signal_decision_view (
            signal_id  uuid PRIMARY KEY,
            status     text NOT NULL CHECK (status IN ('ordered', 'rejected', 'dismissed')),
            order_id   uuid,
            decided_at timestamptz NOT NULL
        )
        """
    )


def downgrade() -> None:
    op.execute("DROP TABLE signal_decision_view")
    op.execute("ALTER TABLE signal_view DROP CONSTRAINT signal_view_status_check")
    op.execute(
        "ALTER TABLE signal_view ADD CONSTRAINT signal_view_status_check"
        " CHECK (status IN ('alerted', 'ordered', 'rejected'))"
    )
