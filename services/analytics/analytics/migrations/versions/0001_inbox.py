"""Tabela inbox: messageId processado, por consumidor.

Revision ID: 0001
Revises:
"""

from alembic import op

revision = "0001"
down_revision = None
branch_labels = None
depends_on = None


def upgrade() -> None:
    op.execute(
        """
        CREATE TABLE inbox (
            message_id   uuid NOT NULL,
            consumer     text NOT NULL,
            processed_at timestamptz NOT NULL DEFAULT now(),
            PRIMARY KEY (message_id, consumer)
        )
        """
    )
    op.execute("CREATE INDEX inbox_processed_at_idx ON inbox (processed_at)")


def downgrade() -> None:
    op.execute("DROP TABLE inbox")
