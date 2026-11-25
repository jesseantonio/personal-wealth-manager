"""Os endpoints de leitura, sobre visões montadas pelas projeções."""

from uuid import uuid7

import pytest
from fastapi.testclient import TestClient
from sqlalchemy import Engine

from tests.integration.conftest import apply
from tests.integration.test_accounts_projection import CHECKING, FGTS, updated
from tests.integration.test_orders_projection import executed
from tests.integration.test_spending_projection import recorded

pytestmark = pytest.mark.integration


@pytest.fixture
def seeded(engine: Engine) -> None:
    """Duas contas, uma compra e alguns lançamentos."""
    apply(engine, updated(1, "1000.00", at="2026-11-10T12:00:00Z"))
    apply(engine, updated(1, "5000.00", account=FGTS, at="2026-11-12T12:00:00Z", name="FGTS"))
    apply(engine, executed(uuid7(), "0.00100000", "100000.00", "100.00", "0.10"))
    apply(
        engine,
        updated(2, "799.90", reserved="100.00", at="2026-11-15T12:00:01Z", reason="order_executed"),
    )
    apply(engine, recorded("income", "5000.00", category="salário"))
    apply(engine, recorded("expense", "59.90"))
    apply(engine, recorded("expense", "40.10"))
    apply(engine, recorded("expense", "250.00", category="transporte"))


def test_accounts(client: TestClient, seeded: None):
    resp = client.get("/api/analytics/accounts")
    assert resp.status_code == 200
    data = resp.json()

    assert [a["name"] for a in data["accounts"]] == ["Conta corrente", "FGTS"]
    checking = data["accounts"][0]
    assert checking == {
        "accountId": str(CHECKING),
        "name": "Conta corrente",
        "institution": "Banco X",
        "type": "checking",
        "currency": "BRL",
        "available": "799.90",
        "reserved": "100.00",
        "balance": "899.90",
        "accountVersion": 2,
        "updatedAt": "2026-11-15T12:00:01Z",
    }
    assert data["total"] == "5899.90"


def test_holdings(client: TestClient, seeded: None):
    data = client.get("/api/analytics/holdings").json()

    assert len(data["holdings"]) == 1
    holding = data["holdings"][0]
    assert holding["symbol"] == "BTC"
    assert holding["quantity"] == "0.001", "sem zeros sobrando à direita"
    assert holding["invested"] == "100.10"
    assert holding["avgCost"] == "100100"
    assert (holding["price"], holding["priceAt"]) == (None, None), "ainda sem cotação"
    assert holding["marketValue"] == "100.10", "sem cotação, vale o que custou"
    assert (data["invested"], data["marketValue"]) == ("100.10", "100.10")


def point(day: str, cash: str, invested: str, total: str) -> dict:
    """Um dia do histórico, sem cotação: a carteira vale o que custou, e não há dólar."""
    return {
        "day": day,
        "cash": cash,
        "invested": invested,
        "marketValue": invested,
        "marketValueUsd": None,
        "total": total,
    }


def test_net_worth(client: TestClient, seeded: None):
    data = client.get("/api/analytics/net-worth").json()

    assert (data["cash"], data["invested"], data["total"]) == ("5899.90", "100.10", "6000.00")
    assert data["series"] == [
        point("2026-11-10", "1000.00", "0.00", "1000.00"),
        point("2026-11-12", "6000.00", "0.00", "6000.00"),
        point("2026-11-15", "5899.90", "100.10", "6000.00"),
    ]
    assert data["series"][-1]["total"] == data["total"], "o último dia bate com o valor de agora"

    recent = client.get("/api/analytics/net-worth", params={"from": "2026-11-12"}).json()
    assert [point["day"] for point in recent["series"]] == ["2026-11-12", "2026-11-15"]

    # Num dia de início sem movimento, o período começa nele, com o valor que vinha de antes.
    carried = client.get("/api/analytics/net-worth", params={"from": "2026-11-13"}).json()
    assert carried["series"] == [
        point("2026-11-13", "6000.00", "0.00", "6000.00"),
        point("2026-11-15", "5899.90", "100.10", "6000.00"),
    ]
    # Antes de qualquer histórico, não há o que trazer.
    early = client.get("/api/analytics/net-worth", params={"from": "2026-11-01"}).json()
    assert early["series"][0]["day"] == "2026-11-10"


def test_spending(client: TestClient, seeded: None):
    data = client.get("/api/analytics/spending", params={"month": "2026-11"}).json()

    assert data == {
        "month": "2026-11",
        "expenses": [
            {"category": "transporte", "total": "250.00", "entries": 1},
            {"category": "mercado", "total": "100.00", "entries": 2},
        ],
        "income": [{"category": "salário", "total": "5000.00", "entries": 1}],
        "totalExpenses": "350.00",
        "totalIncome": "5000.00",
    }


def test_empty_read_model(client: TestClient):
    assert client.get("/api/analytics/accounts").json() == {"accounts": [], "total": "0.00"}
    assert client.get("/api/analytics/holdings").json() == {
        "holdings": [],
        "invested": "0.00",
        "marketValue": "0.00",
        "marketValueUsd": None,
        "usd": None,
    }
    assert client.get("/api/analytics/net-worth").json() == {
        "cash": "0.00",
        "invested": "0.00",
        "marketValue": "0.00",
        "marketValueUsd": None,
        "usd": None,
        "assets": "0.00",
        "debts": "0.00",
        "total": "0.00",
        "pricesAt": None,
        "series": [],
    }
    assert client.get("/api/analytics/spending", params={"month": "2026-01"}).json() == {
        "month": "2026-01",
        "expenses": [],
        "income": [],
        "totalExpenses": "0.00",
        "totalIncome": "0.00",
    }


@pytest.mark.parametrize(
    "path",
    [
        "/api/analytics/spending",
        "/api/analytics/spending?month=2026-13",
        "/api/analytics/spending?month=novembro",
        "/api/analytics/net-worth?from=10/11/2026",
    ],
)
def test_invalid_parameters_are_refused(client: TestClient, path: str):
    resp = client.get(path)
    assert resp.status_code == 422
    assert set(resp.json()) == {"error"}, "o mesmo formato de erro do Core"


def test_net_worth_splits_assets_and_debts(client: TestClient, engine: Engine):
    """A dívida do cartão é saldo negativo: fica fora dos ativos, e dentro do patrimônio."""
    apply(engine, updated(1, "1000.00"))
    apply(engine, updated(1, "-450.00", account=FGTS, name="Cartão"))

    data = client.get("/api/analytics/net-worth").json()
    assert (data["assets"], data["debts"], data["total"]) == ("1000.00", "-450.00", "550.00")
