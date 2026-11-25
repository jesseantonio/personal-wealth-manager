"""A projeção dos gastos por categoria, contra o Postgres real."""

from datetime import UTC, datetime
from decimal import Decimal
from uuid import UUID, uuid7

import pytest
from sqlalchemy import Engine, text

from analytics.messaging.envelope import Envelope
from tests.integration.conftest import apply

pytestmark = pytest.mark.integration

ACCOUNT = UUID("0193a1c4-0000-7000-8000-0000000000c1")


def recorded(
    kind: str,
    amount: str,
    category: str | None = "mercado",
    on: str = "2026-11-16",
    version: int = 2,
) -> Envelope:
    payload = {
        "transactionId": str(uuid7()),
        "accountId": str(ACCOUNT),
        "kind": kind,
        "amount": amount,
        "occurredOn": on,
        "accountVersion": version,
        "recordedAt": "2026-11-16T15:00:00Z",
    }
    if category is not None:
        payload["category"] = category
    else:
        payload["transferId"] = str(uuid7())
    return Envelope(
        message_id=uuid7(),
        correlation_id=payload["transactionId"],
        type="transaction.recorded",
        version=1,
        occurred_at=datetime.now(UTC),
        payload=payload,
        subject="evt.transaction.recorded",
    )


def months(engine: Engine) -> dict[tuple[str, str, str], tuple[Decimal, int]]:
    with engine.connect() as conn:
        return {
            (str(month)[:7], kind, category): (total, entries)
            for month, kind, category, total, entries in conn.execute(
                text("SELECT month, kind, category, total, entries FROM spending_monthly")
            )
        }


def test_expenses_add_up_by_month_and_category(engine: Engine):
    assert apply(engine, recorded("expense", "59.90"))
    assert apply(engine, recorded("expense", "40.10"))
    assert apply(engine, recorded("expense", "120.00", category="transporte"))
    assert apply(engine, recorded("expense", "30.00", on="2026-10-31"))

    assert months(engine) == {
        ("2026-11", "expense", "mercado"): (Decimal("100.00"), 2),
        ("2026-11", "expense", "transporte"): (Decimal("120.00"), 1),
        ("2026-10", "expense", "mercado"): (Decimal("30.00"), 1),
    }


def test_income_is_kept_apart_from_expenses(engine: Engine):
    assert apply(engine, recorded("income", "5000.00", category="salário"))
    assert apply(engine, recorded("expense", "10.00", category="salário"))

    assert months(engine) == {
        ("2026-11", "income", "salário"): (Decimal("5000.00"), 1),
        ("2026-11", "expense", "salário"): (Decimal("10.00"), 1),
    }


def test_transfers_are_not_spending(engine: Engine):
    assert apply(engine, recorded("transfer_out", "300.00", category=None))
    assert apply(engine, recorded("transfer_in", "300.00", category=None))

    assert months(engine) == {}


def test_same_message_twice_is_added_once(engine: Engine):
    env = recorded("expense", "59.90")
    assert apply(engine, env)
    assert not apply(engine, env)

    assert months(engine) == {("2026-11", "expense", "mercado"): (Decimal("59.90"), 1)}


def test_an_older_account_version_is_still_added(engine: Engine):
    """É uma soma, e não um estado: o lançamento que chega atrasado também conta."""
    assert apply(engine, recorded("expense", "30.00", version=5))
    assert apply(engine, recorded("expense", "20.00", version=4))

    assert months(engine) == {("2026-11", "expense", "mercado"): (Decimal("50.00"), 2)}
