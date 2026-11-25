from uuid import uuid4

import pytest
from sqlalchemy import Connection, Engine, text

from analytics.messaging import inbox

pytestmark = pytest.mark.integration


def count(engine: Engine, table: str) -> int:
    with engine.connect() as conn:
        return conn.execute(text(f"SELECT count(*) FROM {table}")).scalar_one()


def apply_effect(message_id):
    def fn(conn: Connection) -> None:
        conn.execute(text("INSERT INTO effect (message_id) VALUES (:id)"), {"id": message_id})

    return fn


def test_process_applies_the_effect_once(engine):
    message_id = uuid4()

    assert inbox.process(engine, "analytics-test", message_id, apply_effect(message_id)) is True
    for _ in range(4):
        assert (
            inbox.process(engine, "analytics-test", message_id, apply_effect(message_id)) is False
        )

    assert count(engine, "effect") == 1


def test_process_rolls_back_effect_and_inbox_on_error(engine):
    message_id = uuid4()

    def failing(conn: Connection) -> None:
        apply_effect(message_id)(conn)
        raise RuntimeError("falha depois de gravar")

    with pytest.raises(RuntimeError):
        inbox.process(engine, "analytics-test", message_id, failing)
    assert count(engine, "effect") == 0
    assert count(engine, "inbox") == 0

    assert inbox.process(engine, "analytics-test", message_id, apply_effect(message_id)) is True
    assert count(engine, "effect") == 1


def test_purge_removes_only_old_records(engine):
    with engine.begin() as conn:
        conn.execute(
            text(
                "INSERT INTO inbox (message_id, consumer, processed_at) VALUES "
                "(:old, 'c', now() - interval '8 days'), (:new, 'c', now())"
            ),
            {"old": uuid4(), "new": uuid4()},
        )

    assert inbox.purge(engine) == 1
    assert count(engine, "inbox") == 1


def test_migrate_is_idempotent(engine):
    from analytics import db

    db.migrate(engine)
    assert count(engine, "alembic_version") == 1
