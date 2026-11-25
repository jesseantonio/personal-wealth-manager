"""Os resumos por perfil (ADR-036), contra o Postgres real."""

from uuid import UUID, uuid7

import pytest
from fastapi.testclient import TestClient
from sqlalchemy import Engine

from analytics import settings
from tests.integration.conftest import apply
from tests.integration.test_accounts_projection import CHECKING, updated
from tests.integration.test_orders_projection import executed
from tests.integration.test_planning import salary
from tests.integration.test_spending_projection import recorded

pytestmark = pytest.mark.integration

ANA = "0193a1c4-0000-7000-8000-0000000000a1"
ANA_CHECKING = UUID("0193a1c4-0000-7000-8000-0000000000a2")


def as_ana(client: TestClient, path: str, **params) -> dict:
    resp = client.get(path, params=params, headers={"X-Profile-Id": ANA})
    assert resp.status_code == 200, resp.text
    return resp.json()


@pytest.fixture
def two_people(engine: Engine) -> None:
    """A conta corrente (e a compra de BTC) no Principal; a da Ana, com um gasto, no dela."""
    apply(engine, updated(1, "1000.00", at="2026-11-10T12:00:00Z"))
    apply(engine, executed(uuid7(), "0.00100000", "100000.00", "100.00", "0.10"))
    apply(engine, recorded("expense", "59.90"))
    apply(
        engine,
        updated(
            1,
            "300.00",
            account=ANA_CHECKING,
            name="Conta da Ana",
            profile=ANA,
            at="2026-11-11T12:00:00Z",
        ),
    )
    entry = recorded("expense", "25.00", category="farmácia")
    entry.payload["accountId"] = str(ANA_CHECKING)
    apply(engine, entry)


def test_each_profile_sees_only_its_accounts(client: TestClient, two_people: None):
    mine = client.get("/api/analytics/accounts").json()
    assert [a["name"] for a in mine["accounts"]] == ["Conta corrente"]
    hers = as_ana(client, "/api/analytics/accounts")
    assert [a["name"] for a in hers["accounts"]] == ["Conta da Ana"]
    assert hers["total"] == "300.00"

    assert len(client.get("/api/analytics/holdings").json()["holdings"]) == 1
    assert as_ana(client, "/api/analytics/holdings")["holdings"] == []
    assert as_ana(client, "/api/analytics/holdings/history")["series"] == []

    worth = as_ana(client, "/api/analytics/net-worth")
    assert (worth["cash"], worth["invested"], worth["total"]) == ("300.00", "0.00", "300.00")
    assert [p["total"] for p in worth["series"]] == ["300.00"]
    assert client.get("/api/analytics/net-worth").json()["invested"] == "100.10"

    month = "2026-11"
    spent = client.get("/api/analytics/spending", params={"month": month}).json()
    assert [e["category"] for e in spent["expenses"]] == ["mercado"]
    hers = as_ana(client, "/api/analytics/spending", month=month)
    assert hers["expenses"] == [{"category": "farmácia", "total": "25.00", "entries": 1}]


def test_the_salary_is_of_its_profile(client: TestClient, engine: Engine):
    event = salary(1)
    event.payload["profileId"] = ANA
    apply(engine, event)
    assert client.get("/api/analytics/projection").json()["assumptions"]["salaries"] == 0
    assert as_ana(client, "/api/analytics/projection")["assumptions"]["salaries"] == 1


def test_an_account_that_changes_profile_takes_its_history(
    client: TestClient, engine: Engine, two_people: None
):
    apply(engine, updated(2, "1000.00", profile=ANA, reason="profile_changed"))
    assert client.get("/api/analytics/accounts").json()["accounts"] == []
    assert client.get("/api/analytics/holdings").json()["holdings"] == []
    hers = as_ana(client, "/api/analytics/accounts")
    assert [a["name"] for a in hers["accounts"]] == ["Conta corrente", "Conta da Ana"]
    assert as_ana(client, "/api/analytics/net-worth")["total"] == "1400.10"
    assert len(as_ana(client, "/api/analytics/spending", month="2026-11")["expenses"]) == 2

    # O evento antigo, sem perfil, chegando de novo ou atrasado, não traz a conta de volta.
    apply(engine, updated(1, "1000.00", at="2026-11-10T12:00:00Z"))
    assert client.get("/api/analytics/accounts").json()["accounts"] == []


def test_without_the_header_it_is_the_main_profile(client: TestClient, two_people: None):
    explicit = client.get(
        "/api/analytics/accounts", headers={"X-Profile-Id": settings.DEFAULT_PROFILE}
    ).json()
    assert explicit == client.get("/api/analytics/accounts").json()
    resp = client.get("/api/analytics/accounts", headers={"X-Profile-Id": "ana"})
    assert resp.status_code == 422
    assert "X-Profile-Id" in resp.json()["error"]
    unknown = client.get("/api/analytics/accounts", headers={"X-Profile-Id": str(uuid7())})
    assert unknown.json()["accounts"] == []
    assert str(CHECKING) not in unknown.text
