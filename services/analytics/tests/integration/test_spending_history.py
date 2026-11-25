"""O histórico de receitas e gastos por mês, contra o Postgres real."""

from datetime import date

import pytest
from fastapi.testclient import TestClient
from sqlalchemy import Engine, text

from analytics import finance
from tests.integration.conftest import apply
from tests.integration.test_accounts_projection import CHECKING, updated

pytestmark = pytest.mark.integration


def test_history_fills_empty_months(engine: Engine, client: TestClient):
    apply(engine, updated(1, "0.00"))
    this_month = date.today().replace(day=1)
    with engine.begin() as conn:
        for back, kind, category, total in [
            (0, "expense", "mercado", "300.00"),
            (0, "expense", "transporte", "50.50"),
            (0, "income", "salário", "6000.00"),
            (2, "expense", "mercado", "120.00"),
        ]:
            conn.execute(
                text(
                    "INSERT INTO spending_monthly"
                    " (month, kind, category, account_id, total, entries)"
                    " VALUES (:m, :k, :c, :a, CAST(:t AS numeric), 1)"
                ),
                {
                    "m": finance.add_months(this_month, -back),
                    "k": kind,
                    "c": category,
                    "a": CHECKING,
                    "t": total,
                },
            )
    body = client.get("/api/analytics/spending/history", params={"months": 3}).json()
    months = body["months"]
    assert [m["month"] for m in months] == [
        finance.add_months(this_month, -n).strftime("%Y-%m") for n in (2, 1, 0)
    ]
    assert months[0] == {"month": months[0]["month"], "income": "0.00", "expenses": "120.00"}
    assert months[1]["expenses"] == "0.00", "um mês vazio aparece com zero"
    assert months[2]["income"] == "6000.00"
    assert months[2]["expenses"] == "350.50"
    assert client.get("/api/analytics/spending/history", params={"months": 25}).status_code == 422
