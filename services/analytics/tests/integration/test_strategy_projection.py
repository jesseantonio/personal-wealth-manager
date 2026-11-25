"""O histórico diário, o backtest DCA e os sinais (ADR-037), contra o Postgres real."""

from datetime import UTC, date, datetime, timedelta
from uuid import UUID, uuid7

import pytest
from fastapi.testclient import TestClient
from sqlalchemy import Engine, text

from analytics.messaging.envelope import Envelope
from tests.integration.conftest import apply
from tests.integration.test_accounts_projection import CHECKING, updated
from tests.integration.test_market_projection import priced

pytestmark = pytest.mark.integration

PLAN = UUID("0193a1c4-0000-7000-8000-0000000000d1")


def history(symbol: str, start: date, prices: list[str], source: str = "binance") -> Envelope:
    closes = [
        {"day": (start + timedelta(days=i)).isoformat(), "close": p} for i, p in enumerate(prices)
    ]
    return Envelope(
        message_id=uuid7(),
        correlation_id=symbol,
        type="market.history.updated",
        version=1,
        occurred_at=datetime.now(UTC),
        payload={
            "symbol": symbol,
            "currency": "BRL",
            "source": source,
            "through": closes[-1]["day"],
            "closes": closes,
        },
        subject="evt.market.history.updated",
    )


def signal(status: str = "alerted", at: str = "2026-11-15T12:30:00Z", **extra) -> Envelope:
    payload = {
        "signalId": str(uuid7()),
        "planId": str(PLAN),
        "profileId": "0193a1c4-0000-7000-8000-000000000001",
        "accountId": str(CHECKING),
        "symbol": "BTC",
        "amount": "500.00",
        "dueOn": at[:10],
        "mode": "alert" if status == "alerted" else "order",
        "status": status,
        "raisedAt": at,
    } | extra
    return Envelope(
        message_id=uuid7(),
        correlation_id=payload["signalId"],
        type="strategy.signal.raised",
        version=1,
        occurred_at=datetime.now(UTC),
        payload=payload,
        subject="evt.strategy.signal.raised",
    )


def days(engine: Engine, symbol: str = "BTC") -> int:
    with engine.connect() as conn:
        return conn.execute(
            text("SELECT count(*) FROM price_history_view WHERE symbol = :s"), {"s": symbol}
        ).scalar_one()


def test_the_newest_history_wins(engine: Engine, client: TestClient):
    older = history("BTC", date(2024, 1, 1), ["100", "110"])
    newer = history("BTC", date(2024, 1, 1), ["100", "111", "120"])
    apply(engine, newer)
    apply(engine, older)  # atrasado: não apaga o dia que o mais novo trouxe
    assert days(engine) == 3
    assets = client.get("/api/analytics/strategy/history").json()["assets"]
    assert assets == [
        {
            "symbol": "BTC",
            "source": "binance",
            "firstDay": "2024-01-01",
            "through": "2024-01-03",
            "days": 3,
        }
    ]
    # Outra fonte, com outro começo: troca o histórico inteiro.
    apply(engine, history("BTC", date(2024, 1, 2), ["5", "6"], source="simulated"))
    assert days(engine) == 2


def test_backtest_from_the_read_model(engine: Engine, client: TestClient):
    # Um ano a 100 e outro a 200: o mesmo caso de tests/test_strategy.py.
    prices = ["100"] * 365 + ["200"] * 366
    apply(engine, history("BTC", date(2023, 1, 1), prices))
    resp = client.get(
        "/api/analytics/strategy/backtest", params={"symbol": "BTC", "amount": "100", "day": 1}
    )
    assert resp.status_code == 200, resp.text
    body = resp.json()
    assert (body["start"], body["end"], body["purchases"]) == ("2023-01-01", "2024-12-31", 24)
    assert (body["invested"], body["value"]) == ("2400.00", "3596.40")
    assert body["annualizedPercent"] == "44.27"
    assert [y["assetChangePercent"] for y in body["years"]] == ["0.00", "100.00"]
    assert body["lumpSum"]["returnPercent"] == "99.80"

    one_year = client.get(
        "/api/analytics/strategy/backtest",
        params={"symbol": "BTC", "amount": "100", "day": 1, "years": 1},
    ).json()
    assert one_year["start"] == "2023-12-31"
    assert one_year["purchases"] == 12

    missing = client.get(
        "/api/analytics/strategy/backtest", params={"symbol": "ETH", "amount": "1"}
    )
    assert missing.status_code == 422
    assert "histórico" in missing.json()["error"]


def test_signals_measure_each_alert(engine: Engine, client: TestClient):
    apply(engine, updated(1, "1000.00"))  # a conta do plano: é por ela que o sinal é do perfil
    apply(engine, priced("100000.00", "2026-11-15T12:10:00Z"))  # o preço na hora do sinal
    apply(engine, signal())
    apply(engine, priced("90000.00", "2026-11-16T09:00:00Z"))
    apply(engine, signal(at="2026-11-16T09:30:00Z"))
    apply(engine, priced("95000.00", "2026-11-16T15:00:00Z"))  # agora

    body = client.get("/api/analytics/strategy/signals").json()
    first, second = body["signals"][1], body["signals"][0]
    assert (first["signalPrice"], first["currentPrice"]) == ("100000.00", "95000.00")
    assert (first["returnPercent"], first["hit"]) == ("-5.00", False)
    assert (second["signalPrice"], second["returnPercent"], second["hit"]) == (
        "90000.00",
        "5.56",
        True,
    )
    assert body["summary"] == {
        "signals": 2,
        "measured": 2,
        "hits": 1,
        "hitRatePercent": "50.00",
        "averageReturnPercent": "0.28",
    }
    other = client.get(
        "/api/analytics/strategy/signals",
        headers={"X-Profile-Id": "0193a1c4-0000-7000-8000-0000000000a1"},
    ).json()
    assert other["signals"] == [], "os sinais são do perfil da conta do plano"


def decided(signal_id: str, status: str, order_id: str | None = None) -> Envelope:
    payload = {
        "signalId": signal_id,
        "planId": str(PLAN),
        "profileId": "0193a1c4-0000-7000-8000-000000000001",
        "accountId": str(CHECKING),
        "symbol": "BTC",
        "amount": "500.00",
        "status": status,
        "decidedAt": "2026-11-15T13:00:00Z",
    } | ({"orderId": order_id} if order_id else {})
    return Envelope(
        message_id=uuid7(),
        correlation_id=signal_id,
        type="strategy.signal.decided",
        version=1,
        occurred_at=datetime.now(UTC),
        payload=payload,
        subject="evt.strategy.signal.decided",
    )


def test_the_decision_joins_the_signal_in_any_order(engine: Engine, client: TestClient):
    apply(engine, updated(1, "1000.00"))
    approved, dismissed = signal("pending"), signal("pending", at="2026-11-16T09:30:00Z")
    order = str(uuid7())
    # A decisão chega antes do sinal (na reconstrução, cada um vem por um consumidor).
    apply(engine, decided(approved.payload["signalId"], "ordered", order))
    apply(engine, approved)
    apply(engine, dismissed)

    by_id = {
        s["signalId"]: s for s in client.get("/api/analytics/strategy/signals").json()["signals"]
    }
    assert (
        by_id[approved.payload["signalId"]]["status"],
        by_id[approved.payload["signalId"]]["orderId"],
    ) == (
        "ordered",
        order,
    )
    assert by_id[dismissed.payload["signalId"]]["status"] == "pending"

    apply(engine, decided(dismissed.payload["signalId"], "dismissed"))
    by_id = {
        s["signalId"]: s for s in client.get("/api/analytics/strategy/signals").json()["signals"]
    }
    assert by_id[dismissed.payload["signalId"]]["status"] == "dismissed"
    assert by_id[dismissed.payload["signalId"]]["orderId"] is None
