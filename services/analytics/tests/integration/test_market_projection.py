"""As cotações, as taxas e o patrimônio a valor de mercado, contra o Postgres real."""

from datetime import UTC, date, datetime
from decimal import Decimal
from uuid import uuid7

import pytest
from fastapi.testclient import TestClient
from sqlalchemy import Engine, text

from analytics.messaging.envelope import Envelope
from tests.integration.conftest import apply
from tests.integration.test_accounts_projection import updated
from tests.integration.test_orders_projection import executed, reversed_

pytestmark = pytest.mark.integration


def priced(price: str, at: str, symbol: str = "BTC") -> Envelope:
    return Envelope(
        message_id=uuid7(),
        correlation_id="coleta-1",
        type="market.price.updated",
        version=1,
        occurred_at=datetime.now(UTC),
        payload={
            "symbol": symbol,
            "price": price,
            "currency": "BRL",
            "source": "exchange-sim",
            "quotedAt": at,
        },
        subject="evt.market.price.updated",
    )


def rate(
    index: str, month: str, value: str, collected_at: str = "2026-11-16T12:00:00Z"
) -> Envelope:
    return Envelope(
        message_id=uuid7(),
        correlation_id=f"{index}:{month}",
        type="market.rate.updated",
        version=1,
        occurred_at=datetime.now(UTC),
        payload={
            "index": index,
            "month": month,
            "rate": value,
            "source": "fixture",
            "collectedAt": collected_at,
        },
        subject="evt.market.rate.updated",
    )


def latest(engine: Engine, symbol: str = "BTC") -> Decimal:
    with engine.connect() as conn:
        return conn.execute(
            text("SELECT price FROM price_view WHERE symbol = :symbol"), {"symbol": symbol}
        ).scalar_one()


def closes(engine: Engine) -> list[tuple[date, Decimal]]:
    with engine.connect() as conn:
        return [
            tuple(row)
            for row in conn.execute(
                text("SELECT day, close FROM price_daily_view WHERE symbol = 'BTC' ORDER BY day")
            )
        ]


def net_worth(engine: Engine) -> list[tuple[date, Decimal, Decimal, Decimal, Decimal]]:
    with engine.connect() as conn:
        return [
            tuple(row)
            for row in conn.execute(
                text(
                    "SELECT day, cash, invested, market_value, total"
                    " FROM net_worth_daily ORDER BY day"
                )
            )
        ]


def test_the_most_recent_quote_wins_whatever_the_arrival_order(engine: Engine):
    assert apply(engine, priced("600000.00", "2026-11-16T12:00:00Z"))
    assert apply(engine, priced("620000.00", "2026-11-16T12:00:20Z"))
    assert apply(engine, priced("610000.00", "2026-11-16T12:00:10Z"))  # chegou atrasada

    assert latest(engine) == Decimal("620000")
    assert closes(engine) == [(date(2026, 11, 16), Decimal("620000"))]


def test_same_quote_twice_changes_nothing(engine: Engine):
    env = priced("600000.00", "2026-11-16T12:00:00Z")
    assert apply(engine, env)
    assert not apply(engine, env)
    assert apply(engine, priced("999999.00", "2026-11-16T12:00:00Z")), "outro messageId"

    assert latest(engine) == Decimal("600000"), "a mesma hora de cotação não substitui"


def test_a_late_quote_still_closes_its_own_day(engine: Engine):
    assert apply(engine, priced("620000.00", "2026-11-16T15:00:00Z"))
    assert apply(engine, priced("600000.00", "2026-11-15T15:00:00Z"))
    # 01:30 em UTC do dia 17 ainda é a noite do dia 16 em Brasília.
    assert apply(engine, priced("630000.00", "2026-11-17T01:30:00Z"))

    assert latest(engine) == Decimal("630000")
    assert closes(engine) == [
        (date(2026, 11, 15), Decimal("600000")),
        (date(2026, 11, 16), Decimal("630000")),
    ]


def test_rates_are_kept_by_index_and_month(engine: Engine):
    assert apply(engine, rate("cdi", "2026-10", "1.11"))
    assert apply(engine, rate("ipca", "2026-10", "0.38"))
    # O índice foi revisado: a coleta mais nova corrige o mês.
    assert apply(engine, rate("ipca", "2026-10", "0.41", "2026-11-17T12:00:00Z"))
    # Uma coleta mais antiga, chegando depois, não desfaz a correção.
    assert apply(engine, rate("ipca", "2026-10", "0.30", "2026-11-15T12:00:00Z"))

    with engine.connect() as conn:
        rows = [
            tuple(row)
            for row in conn.execute(
                text("SELECT index_name, month, rate FROM index_rate_view ORDER BY index_name")
            )
        ]
    assert rows == [
        ("cdi", date(2026, 10, 1), Decimal("1.11")),
        ("ipca", date(2026, 10, 1), Decimal("0.41")),
    ]


def test_net_worth_follows_the_price(engine: Engine):
    """A carteira vale a quantidade do dia vezes o último preço conhecido até o dia."""
    assert apply(engine, updated(1, "1000.00", at="2026-11-10T12:00:00Z"))
    # Dia 15: compra de 0,001 BTC por R$ 100,00 mais R$ 0,10 de taxa.
    assert apply(engine, executed(uuid7(), "0.00100000", "100000.00", "100.00", "0.10"))
    assert apply(engine, updated(2, "899.90", at="2026-11-15T12:00:01Z"))
    assert apply(engine, priced("110000.00", "2026-11-15T18:00:00Z"))
    assert apply(engine, priced("120000.00", "2026-11-17T12:00:00Z"))
    # Um preço de antes de haver carteira não vira ponto do histórico.
    assert apply(engine, priced("90000.00", "2026-11-12T12:00:00Z"))

    assert net_worth(engine) == [
        # dia, saldo, custo, valor de mercado, patrimônio
        (
            date(2026, 11, 10),
            Decimal("1000.00"),
            Decimal("0.00"),
            Decimal("0.00"),
            Decimal("1000.00"),
        ),
        (
            date(2026, 11, 15),
            Decimal("899.90"),
            Decimal("100.10"),
            Decimal("110.00"),
            Decimal("1009.90"),
        ),
        (
            date(2026, 11, 17),
            Decimal("899.90"),
            Decimal("100.10"),
            Decimal("120.00"),
            Decimal("1019.90"),
        ),
    ]


def test_without_any_price_the_holding_is_worth_what_it_cost(engine: Engine):
    assert apply(engine, updated(1, "899.90", at="2026-11-15T12:00:01Z"))
    assert apply(engine, executed(uuid7(), "0.00100000", "100000.00", "100.00", "0.10"))

    assert net_worth(engine) == [
        (
            date(2026, 11, 15),
            Decimal("899.90"),
            Decimal("100.10"),
            Decimal("100.10"),
            Decimal("1000.00"),
        ),
    ]


def test_price_days_stop_being_points_once_everything_is_sold(engine: Engine):
    assert apply(engine, updated(1, "899.90", at="2026-11-15T12:00:01Z"))
    assert apply(engine, executed(uuid7(), "0.00100000", "100000.00", "100.00", "0.10"))
    assert apply(
        engine, executed(uuid7(), "0.00100000", "110000.00", "110.00", "0.11", side="sell")
    )
    assert apply(engine, updated(2, "1009.79", at="2026-11-15T13:00:00Z"))
    assert apply(engine, priced("120000.00", "2026-11-17T12:00:00Z"))
    assert apply(engine, priced("130000.00", "2026-11-18T12:00:00Z"))

    assert net_worth(engine) == [
        (
            date(2026, 11, 15),
            Decimal("1009.79"),
            Decimal("0.00"),
            Decimal("0.00"),
            Decimal("1009.79"),
        ),
    ]


def test_a_reversed_trade_leaves_no_market_value(engine: Engine):
    late = uuid7()
    assert apply(engine, updated(1, "1000.00", at="2026-11-10T12:00:00Z"))
    assert apply(engine, executed(late, "0.00200000", "100000.00", "200.00", "0.20"))
    assert apply(engine, reversed_(late, "0.00200000", "-2.40"))
    assert apply(engine, priced("150000.00", "2026-11-16T12:00:00Z"))

    # O negócio e o estorno são do dia 15. O preço do dia 16 não é um ponto:
    # não há mais nada na carteira para ele mudar.
    assert net_worth(engine)[-1] == (
        date(2026, 11, 15),
        Decimal("1000.00"),
        Decimal("0.00"),
        Decimal("0.00"),
        Decimal("1000.00"),
    )


def test_holdings_and_net_worth_at_market_value(client: TestClient, engine: Engine):
    apply(engine, updated(1, "899.90", at="2026-11-15T12:00:01Z"))
    apply(engine, executed(uuid7(), "0.00100000", "100000.00", "100.00", "0.10"))
    apply(engine, executed(uuid7(), "0.01000000", "20000.00", "200.00", "0.20", symbol="ETH"))
    apply(engine, priced("110000.00", "2026-11-15T18:00:00Z"))

    data = client.get("/api/analytics/holdings").json()
    btc, eth = data["holdings"]
    assert (btc["price"], btc["priceAt"]) == ("110000", "2026-11-15T18:00:00Z")
    assert (btc["marketValue"], btc["result"]) == ("110.00", "9.90")
    # O ETH ainda não tem cotação: vale o que custou, e não há resultado.
    assert (eth["price"], eth["priceAt"], eth["result"]) == (None, None, None)
    assert eth["marketValue"] == "200.20"
    assert (data["invested"], data["marketValue"]) == ("300.30", "310.20")

    worth = client.get("/api/analytics/net-worth").json()
    assert (worth["cash"], worth["invested"], worth["marketValue"]) == (
        "899.90",
        "300.30",
        "310.20",
    )
    assert worth["total"] == "1210.10"
    assert worth["pricesAt"] == "2026-11-15T18:00:00Z"
    assert worth["series"][-1]["total"] == worth["total"], "o último dia bate com o valor de agora"


def test_prices_and_rates_endpoints(client: TestClient, engine: Engine):
    apply(engine, priced("110000.00", "2026-11-15T18:00:00Z"))
    apply(engine, priced("21800.50", "2026-11-15T18:00:00Z", symbol="ETH"))
    apply(engine, rate("cdi", "2026-09", "1.06"))
    apply(engine, rate("cdi", "2026-10", "1.11"))
    apply(engine, rate("ipca", "2026-10", "-0.04"))

    assert client.get("/api/analytics/prices").json() == {
        "prices": [
            {
                "symbol": "BTC",
                "price": "110000",
                "currency": "BRL",
                "source": "exchange-sim",
                "quotedAt": "2026-11-15T18:00:00Z",
                "priceUsd": None,
            },
            {
                "symbol": "ETH",
                "price": "21800.5",
                "currency": "BRL",
                "source": "exchange-sim",
                "quotedAt": "2026-11-15T18:00:00Z",
                "priceUsd": None,
            },
        ]
    }
    assert client.get("/api/analytics/rates").json()["rates"] == [
        {"index": "cdi", "month": "2026-09", "rate": "1.06", "source": "fixture"},
        {"index": "cdi", "month": "2026-10", "rate": "1.11", "source": "fixture"},
        {"index": "ipca", "month": "2026-10", "rate": "-0.04", "source": "fixture"},
    ]
    only = client.get("/api/analytics/rates", params={"index": "ipca"}).json()["rates"]
    assert [r["index"] for r in only] == ["ipca"]

    assert client.get("/api/analytics/rates", params={"index": "selic"}).status_code == 422


def test_crypto_values_in_dollars(client: TestClient, engine: Engine):
    """A cotação do dólar chega como outra qualquer (USD), e os valores saem em US$ também."""
    apply(engine, updated(1, "899.90", at="2026-11-15T12:00:01Z"))
    apply(engine, executed(uuid7(), "0.00100000", "100000.00", "100.00", "0.10"))
    apply(engine, executed(uuid7(), "0.01000000", "20000.00", "200.00", "0.20", symbol="ETH"))
    apply(engine, priced("110000.00", "2026-11-15T18:00:00Z"))
    apply(engine, priced("5.5000", "2026-11-15T18:00:00Z", symbol="USD"))

    data = client.get("/api/analytics/holdings").json()
    btc, eth = data["holdings"]
    # 110.000 / 5,50 = 20.000; 0,001 BTC vale R$ 110,00 = US$ 20,00.
    assert (btc["priceUsd"], btc["marketValueUsd"]) == ("20000.00", "20.00")
    # O ETH ainda não tem cotação: vale o que custou (R$ 200,20), também em dólar.
    assert (eth["priceUsd"], eth["marketValueUsd"]) == (None, "36.40")
    assert data["marketValueUsd"] == "56.40"
    assert data["usd"] == {"rate": "5.5", "quotedAt": "2026-11-15T18:00:00Z"}
    assert all(h["symbol"] != "USD" for h in data["holdings"]), "o dólar não é um ativo da carteira"

    worth = client.get("/api/analytics/net-worth").json()
    assert (worth["marketValue"], worth["marketValueUsd"]) == ("310.20", "56.40")
    assert worth["total"] == "1210.10", "o patrimônio continua em reais"
    assert worth["series"][-1]["marketValueUsd"] == "56.40"

    prices = {p["symbol"]: p for p in client.get("/api/analytics/prices").json()["prices"]}
    assert prices["BTC"]["priceUsd"] == "20000.00"
    assert (prices["USD"]["price"], prices["USD"]["priceUsd"]) == ("5.5", None)


def test_dollar_history_uses_the_rate_of_each_day(engine: Engine):
    apply(engine, updated(1, "1000.00", at="2026-11-15T12:00:00Z"))
    apply(engine, executed(uuid7(), "0.00100000", "100000.00", "100.00", "0.10"))
    apply(engine, priced("110000.00", "2026-11-15T18:00:00Z"))
    apply(engine, priced("5.0000", "2026-11-15T18:00:00Z", symbol="USD"))
    apply(engine, priced("5.5000", "2026-11-17T12:00:00Z", symbol="USD"))

    with engine.connect() as conn:
        rows = [
            tuple(row)
            for row in conn.execute(
                text("SELECT day, market_value, market_value_usd FROM net_worth_daily ORDER BY day")
            )
        ]
    assert rows == [
        (date(2026, 11, 15), Decimal("110.00"), Decimal("22.00")),
        # O preço do BTC não mudou; o dólar subiu: a carteira vale menos dólares.
        (date(2026, 11, 17), Decimal("110.00"), Decimal("20.00")),
    ]


def test_a_zero_dollar_quote_does_not_break_the_summaries(client: TestClient, engine: Engine):
    """O contrato aceita "0": os valores em dólar ficam vazios, e a leitura continua."""
    apply(engine, updated(1, "899.90", at="2026-11-15T12:00:01Z"))
    apply(engine, executed(uuid7(), "0.00100000", "100000.00", "100.00", "0.10"))
    apply(engine, priced("110000.00", "2026-11-15T18:00:00Z"))
    apply(engine, priced("0", "2026-11-15T18:00:00Z", symbol="USD"))

    for path in ("holdings", "prices", "net-worth"):
        assert client.get(f"/api/analytics/{path}").status_code == 200, path
    holdings = client.get("/api/analytics/holdings").json()
    assert holdings["holdings"][0]["marketValueUsd"] is None
    assert holdings["marketValueUsd"] is None
    assert client.get("/api/analytics/net-worth").json()["series"][-1]["marketValueUsd"] is None


def test_holdings_hour_by_hour(client: TestClient, engine: Engine):
    """Uma carteira comprada hoje já tem gráfico: a cotação de cada hora (ADR-035)."""
    # A compra é de 2026-11-15T12:00Z (09h em Brasília): 0,001 BTC, R$ 100,10 com a taxa.
    apply(engine, updated(1, "0.00"))
    apply(engine, executed(uuid7(), "0.00100000", "100000.00", "100.00", "0.10"))
    apply(engine, priced("99000.00", "2026-11-15T11:30:00Z"))  # antes da compra: não é ponto
    apply(engine, priced("105000.00", "2026-11-15T12:40:00Z"))
    apply(engine, priced("101000.00", "2026-11-15T12:10:00Z"))  # atrasada: a das 12:40 fecha a hora
    apply(engine, priced("5.00", "2026-11-15T12:20:00Z", symbol="USD"))
    apply(engine, priced("110000.00", "2026-11-15T14:05:00Z"))

    data = client.get("/api/analytics/holdings/history").json()
    assert data["series"] == [
        {
            "hour": "2026-11-15T09:00",
            "invested": "100.10",
            "marketValue": "105.00",
            "marketValueUsd": "21.00",
        },
        {
            "hour": "2026-11-15T11:00",
            "invested": "100.10",
            "marketValue": "110.00",
            "marketValueUsd": "22.00",
        },
    ]
    last = client.get("/api/analytics/holdings/history", params={"hours": 1}).json()
    assert [p["hour"] for p in last["series"]] == ["2026-11-15T11:00"]
    assert client.get("/api/analytics/holdings/history", params={"hours": 0}).status_code == 422


def test_holdings_hour_by_hour_without_a_portfolio(client: TestClient, engine: Engine):
    apply(engine, priced("105000.00", "2026-11-15T12:40:00Z"))

    assert client.get("/api/analytics/holdings/history").json() == {"series": []}
