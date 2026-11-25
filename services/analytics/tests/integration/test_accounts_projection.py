"""A projeção das contas e o histórico diário do patrimônio, contra o Postgres real."""

from datetime import UTC, date, datetime
from decimal import Decimal
from uuid import UUID, uuid7

import pytest
from sqlalchemy import Engine, text

from analytics.messaging.envelope import Envelope
from tests.integration.conftest import apply
from tests.integration.test_orders_projection import executed, reversed_
from tests.integration.test_spending_projection import recorded

pytestmark = pytest.mark.integration

CHECKING = UUID("0193a1c4-0000-7000-8000-0000000000c1")
FGTS = UUID("0193a1c4-0000-7000-8000-0000000000f1")


def updated(
    version: int,
    available: str,
    *,
    account: UUID = CHECKING,
    reserved: str = "0.00",
    at: str = "2026-11-16T15:00:00Z",
    name: str = "Conta corrente",
    reason: str = "transaction",
    account_type: str = "checking",
    profile: str | None = None,
) -> Envelope:
    return Envelope(
        message_id=uuid7(),
        correlation_id=str(account),
        type="balance.updated",
        version=1,
        occurred_at=datetime.now(UTC),
        payload={
            "accountId": str(account),
            "name": name,
            "institution": "Banco X",
            "type": account_type,
            "currency": "BRL",
            "available": available,
            "reserved": reserved,
            "accountVersion": version,
            "reason": reason,
            "updatedAt": at,
        }
        | ({"profileId": profile} if profile else {}),
        subject="evt.balance.updated",
    )


def account(engine: Engine, account_id: UUID = CHECKING) -> tuple[int, Decimal, Decimal, Decimal]:
    with engine.connect() as conn:
        return tuple(
            conn.execute(
                text(
                    "SELECT version, available, reserved, balance FROM account_view"
                    " WHERE account_id = :id"
                ),
                {"id": account_id},
            ).one()
        )


def closings(engine: Engine, account_id: UUID = CHECKING) -> list[tuple[date, Decimal, int]]:
    with engine.connect() as conn:
        return [
            tuple(row)
            for row in conn.execute(
                text(
                    "SELECT day, balance, version FROM account_balance_daily"
                    " WHERE account_id = :id ORDER BY day"
                ),
                {"id": account_id},
            )
        ]


def net_worth(engine: Engine) -> list[tuple[date, Decimal, Decimal, Decimal]]:
    with engine.connect() as conn:
        return [
            tuple(row)
            for row in conn.execute(
                text("SELECT day, cash, invested, total FROM net_worth_daily ORDER BY day")
            )
        ]


def test_version_3_before_version_2_leaves_the_view_at_version_3(engine: Engine):
    """O critério da fase: o evento mais antigo, chegando depois, não vale mais."""
    assert apply(engine, updated(1, "0.00"))
    assert apply(engine, updated(3, "300.00"))
    assert apply(engine, updated(2, "200.00", name="Nome antigo"))

    assert account(engine)[:2] == (3, Decimal("300.00"))
    with engine.connect() as conn:
        name = conn.execute(text("SELECT name FROM account_view")).scalar_one()
    assert name == "Conta corrente", "nenhum campo do evento antigo foi aplicado"


def test_the_event_carries_the_whole_state(engine: Engine):
    """Um evento só basta para a conta existir, mesmo sem os anteriores."""
    assert apply(engine, updated(7, "900.00", reserved="100.00"))

    assert account(engine) == (7, Decimal("900.00"), Decimal("100.00"), Decimal("1000.00"))


def test_same_event_twice_has_one_effect(engine: Engine):
    env = updated(1, "50.00")
    assert apply(engine, env)
    assert not apply(engine, env)

    assert account(engine)[0] == 1
    assert len(closings(engine)) == 1


def test_same_version_in_another_message_changes_nothing(engine: Engine):
    """Segunda proteção: versão igual à aplicada é ignorada, mesmo com outro messageId."""
    assert apply(engine, updated(2, "200.00"))
    assert apply(engine, updated(2, "999.00"))

    assert account(engine)[1] == Decimal("200.00")
    assert closings(engine) == [(date(2026, 11, 16), Decimal("200.00"), 2)]


def test_daily_closing_is_the_highest_version_of_the_day(engine: Engine):
    assert apply(engine, updated(1, "100.00", at="2026-11-16T12:00:00Z"))
    assert apply(engine, updated(3, "300.00", at="2026-11-16T18:00:00Z"))
    assert apply(engine, updated(2, "200.00", at="2026-11-16T15:00:00Z"))

    assert closings(engine) == [(date(2026, 11, 16), Decimal("300.00"), 3)]


def test_late_event_still_closes_its_own_day(engine: Engine):
    """A versão 2 chega depois da 3, mas é de um dia anterior: é o fechamento dele."""
    assert apply(engine, updated(1, "100.00", at="2026-11-14T12:00:00Z"))
    assert apply(engine, updated(3, "300.00", at="2026-11-16T12:00:00Z"))
    assert apply(engine, updated(2, "200.00", at="2026-11-15T12:00:00Z"))

    assert account(engine)[0] == 3, "o estado atual continua sendo o da versão 3"
    assert closings(engine) == [
        (date(2026, 11, 14), Decimal("100.00"), 1),
        (date(2026, 11, 15), Decimal("200.00"), 2),
        (date(2026, 11, 16), Decimal("300.00"), 3),
    ]


def test_the_day_is_the_users_not_the_utc_one(engine: Engine):
    """01:30 em UTC ainda é a noite do dia anterior em Brasília."""
    assert apply(engine, updated(1, "100.00", at="2026-11-16T01:30:00Z"))

    assert closings(engine)[0][0] == date(2026, 11, 15)


def test_net_worth_adds_every_account_by_day(engine: Engine):
    """Num dia em que a conta não mudou, vale o fechamento do dia anterior dela."""
    assert apply(engine, updated(1, "1000.00", at="2026-11-10T12:00:00Z"))
    assert apply(engine, updated(1, "5000.00", account=FGTS, at="2026-11-12T12:00:00Z"))
    assert apply(engine, updated(2, "800.00", at="2026-11-14T12:00:00Z"))

    assert net_worth(engine) == [
        (date(2026, 11, 10), Decimal("1000.00"), Decimal("0.00"), Decimal("1000.00")),
        (date(2026, 11, 12), Decimal("6000.00"), Decimal("0.00"), Decimal("6000.00")),
        (date(2026, 11, 14), Decimal("5800.00"), Decimal("0.00"), Decimal("5800.00")),
    ]


def test_net_worth_counts_what_is_invested_at_cost(engine: Engine):
    """Comprar troca saldo por ativo: o patrimônio, pelo custo, não muda."""
    assert apply(engine, updated(1, "1000.00", at="2026-11-10T12:00:00Z"))
    # A compra do dia 15 (o negócio é de 2026-11-15T12:00Z): R$ 100,00 mais R$ 0,10 de taxa.
    assert apply(engine, executed(uuid7(), "0.00100000", "100000.00", "100.00", "0.10"))
    assert apply(engine, updated(2, "899.90", at="2026-11-15T12:00:01Z"))

    assert net_worth(engine) == [
        (date(2026, 11, 10), Decimal("1000.00"), Decimal("0.00"), Decimal("1000.00")),
        (date(2026, 11, 15), Decimal("899.90"), Decimal("100.10"), Decimal("1000.00")),
    ]


def test_net_worth_takes_a_reversed_trade_out_on_the_reversal_day(engine: Engine):
    late = uuid7()
    assert apply(engine, updated(1, "1000.00", at="2026-11-10T12:00:00Z"))
    assert apply(engine, executed(late, "0.00200000", "100000.00", "200.00", "0.20"))
    assert apply(engine, reversed_(late, "0.00200000", "-2.40"))

    rows = net_worth(engine)
    assert rows[-1] == (
        date(2026, 11, 15),
        Decimal("1000.00"),
        Decimal("0.00"),
        Decimal("1000.00"),
    ), "o negócio e o estorno são do mesmo dia: nada fica investido"


def test_net_worth_puts_each_entry_on_its_business_day(engine: Engine):
    """O extrato de setembro lançado hoje entra em setembro, e não hoje (ADR-034).

    A abertura da conta é o saldo de partida: vale para todo o histórico.
    Os lançamentos chegam antes dos saldos: a ordem de chegada não importa.
    """
    assert apply(engine, recorded("expense", "300.00", on="2026-10-10", version=3))
    assert apply(
        engine, recorded("income", "1000.00", category="salário", on="2026-09-05", version=2)
    )
    today = "2026-11-17T12:00:00Z"
    assert apply(engine, updated(3, "3550.00", at=today))
    assert apply(engine, updated(1, "2850.00", at=today, reason="account_opened"))
    assert apply(engine, updated(2, "3850.00", at=today))

    assert net_worth(engine) == [
        (date(2026, 9, 5), Decimal("3850.00"), Decimal("0.00"), Decimal("3850.00")),
        (date(2026, 10, 10), Decimal("3550.00"), Decimal("0.00"), Decimal("3550.00")),
        (date(2026, 11, 17), Decimal("3550.00"), Decimal("0.00"), Decimal("3550.00")),
    ]


def test_an_entry_still_on_its_way_stays_on_the_recording_day(engine: Engine):
    """Até o lançamento chegar, a mudança de saldo fica no dia em que foi gravada."""
    assert apply(engine, updated(1, "100.00", at="2026-11-10T12:00:00Z", reason="account_opened"))
    assert apply(engine, updated(2, "150.00", at="2026-11-17T12:00:00Z"))
    assert net_worth(engine)[-1][:2] == (date(2026, 11, 17), Decimal("150.00"))

    assert apply(engine, recorded("income", "50.00", category="salário", on="2026-11-12"))
    assert [row[:2] for row in net_worth(engine)] == [
        (date(2026, 11, 10), Decimal("100.00")),
        (date(2026, 11, 12), Decimal("150.00")),
    ]


def test_only_the_first_informed_balance_is_the_starting_one(engine: Engine):
    """O primeiro saldo informado é o de partida; os seguintes entram no dia em que chegaram."""
    assert apply(
        engine, updated(1, "0.00", account=FGTS, at="2026-11-01T12:00:00Z", reason="account_opened")
    )
    assert apply(
        engine, updated(2, "18000.00", account=FGTS, at="2026-11-01T12:00:00Z", reason="snapshot")
    )
    assert apply(
        engine, updated(3, "18450.32", account=FGTS, at="2026-11-16T12:00:00Z", reason="snapshot")
    )

    assert [row[:2] for row in net_worth(engine)] == [
        (date(2026, 11, 1), Decimal("18000.00")),
        (date(2026, 11, 16), Decimal("18450.32")),
    ]
