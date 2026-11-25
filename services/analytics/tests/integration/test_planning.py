"""Salários, financiamentos e a projeção, contra o Postgres real (ADR-029)."""

from datetime import UTC, date, datetime
from decimal import Decimal
from uuid import UUID, uuid7

import pytest
from fastapi.testclient import TestClient
from sqlalchemy import Engine, text

from analytics import finance, planning_api
from analytics.messaging.envelope import Envelope
from tests.integration.conftest import apply
from tests.integration.test_accounts_projection import CHECKING, updated

pytestmark = pytest.mark.integration

SALARY = UUID("0193a1c4-0000-7000-8000-0000000005a1")
LOAN = UUID("0193a1c4-0000-7000-8000-00000000010a")


def event(msg_type: str, payload: dict, correlation: UUID) -> Envelope:
    return Envelope(
        message_id=uuid7(),
        correlation_id=str(correlation),
        type=msg_type,
        version=1,
        occurred_at=datetime.now(UTC),
        payload=payload,
        subject="evt." + msg_type,
    )


def salary(version: int, net: str = "6240.50", active: bool = True) -> Envelope:
    return event(
        "salary.updated",
        {
            "salaryId": str(SALARY),
            "version": version,
            "name": "Empresa X",
            "gross": "8000.00",
            "net": net,
            "payDay": 5,
            "fgts": True,
            "active": active,
            "updatedAt": "2026-11-16T15:00:00Z",
        },
        SALARY,
    )


def loan(version: int, outstanding: str = "120000.00", next_due: str | None = None) -> Envelope:
    due = next_due or finance.add_months(date.today().replace(day=10), 1).isoformat()
    return event(
        "loan.updated",
        {
            "loanId": str(LOAN),
            "version": version,
            "name": "Apartamento",
            "lender": "Caixa",
            "system": "sac",
            "annualRate": "12",
            "monthlyFees": "50.00",
            "outstanding": outstanding,
            "remainingMonths": 120,
            "nextDueDate": due,
            "asOf": date.today().isoformat(),
            "updatedAt": "2026-11-16T15:00:00Z",
        },
        LOAN,
    )


def loan_account(loan_id: UUID = LOAN) -> Envelope:
    """A conta do financiamento: é por ela que o financiamento é de um perfil."""
    return updated(1, "0.00", account=loan_id, name="Apartamento", account_type="loan")


def test_salary_keeps_the_highest_version(engine: Engine):
    assert apply(engine, salary(2, net="7000.00"))
    assert apply(engine, salary(1, net="1.00")), "processada, mas sem efeito: versão antiga"
    with engine.connect() as conn:
        row = conn.execute(text("SELECT net, version, active FROM salary_view")).one()
    assert row == (Decimal("7000.00"), 2, True)

    assert apply(engine, salary(3, active=False))
    with engine.connect() as conn:
        assert conn.execute(text("SELECT active FROM salary_view")).scalar_one() is False


def test_loan_keeps_the_highest_version(engine: Engine):
    assert apply(engine, loan(2, outstanding="110000.00"))
    assert apply(engine, loan(1, outstanding="999.00"))
    with engine.connect() as conn:
        row = conn.execute(text("SELECT outstanding, version, system FROM loan_view")).one()
    assert row == (Decimal("110000.00"), 2, "sac")


def test_loans_endpoint_and_simulation(engine: Engine, client: TestClient):
    apply(engine, loan(1))
    apply(engine, loan_account())
    body = client.get("/api/analytics/loans").json()
    assert body["outstanding"] == "120000.00"
    item = body["loans"][0]
    assert item["next"]["amortization"] == "1000.00"
    assert item["next"]["interest"] == "1138.66"
    assert item["summary"]["installments"] == 120

    schedule = client.get(f"/api/analytics/loans/{LOAN}/schedule").json()
    assert len(schedule["installments"]) == 120
    assert schedule["installments"][-1]["balance"] == "0.00"

    month = finance.add_months(date.today(), 6).strftime("%Y-%m")
    shorter = client.get(
        f"/api/analytics/loans/{LOAN}/simulation",
        params={"amount": "20000.00", "month": month, "mode": "term"},
    ).json()
    assert shorter["applied"] == "20000.00"
    assert shorter["monthsSaved"] > 0
    assert Decimal(shorter["interestSaved"]) > 0

    cheaper = client.get(
        f"/api/analytics/loans/{LOAN}/simulation",
        params={"amount": "20000.00", "month": month, "mode": "installment"},
    ).json()
    assert cheaper["monthsSaved"] == 0
    assert Decimal(cheaper["paymentAfter"]) < Decimal(cheaper["paymentBefore"])

    assert client.get(f"/api/analytics/loans/{uuid7()}/schedule").status_code == 404
    assert client.get("/api/analytics/loans/abc/schedule").status_code == 422
    bad = client.get(
        f"/api/analytics/loans/{LOAN}/simulation",
        params={"amount": "0", "month": month},
    )
    assert bad.status_code == 422
    assert "error" in bad.json()


def test_projection_from_the_read_model(engine: Engine, client: TestClient):
    apply(engine, updated(1, "5000.00"))
    apply(engine, salary(1))
    apply(engine, loan(1))
    apply(engine, loan_account())
    body = client.get("/api/analytics/projection", params={"months": 24, "expenses": "3000"}).json()

    assert body["now"]["liquid"] == "5000.00"
    assert body["now"]["debt"] == "120000.00"
    assert body["now"]["netWorth"] == "-115000.00"
    assert body["assumptions"]["expensesSource"] == "informed"
    assert body["assumptions"]["monthlyIncome"] == "6240.50"
    assert body["assumptions"]["monthlyFgtsDeposit"] == "640.00"
    assert len(body["months"]) == 24

    first = body["months"][0]
    assert first["month"] == body["start"]
    assert first["debt"] == "119000.00", "a primeira parcela amortiza 1.000"
    assert first["installments"] == "2188.66"
    # Sem CDI no modelo de leitura, o dinheiro em conta não rende.
    income = Decimal(first["income"])
    assert Decimal(first["liquid"]) == Decimal("5000.00") + income - 3000 - Decimal("2188.66")


def test_projection_averages_the_last_closed_months_without_installments(
    engine: Engine, client: TestClient
):
    apply(engine, updated(1, "0.00"))
    this_month = date.today().replace(day=1)
    with engine.begin() as conn:
        for back, category, total in [
            (1, "mercado", "1200.00"),
            (2, "mercado", "800.00"),
            (1, "financiamento", "2000.00"),  # já entra pela tabela do financiamento
            (0, "mercado", "9999.00"),  # o mês corrente ainda não fechou
        ]:
            conn.execute(
                text(
                    "INSERT INTO spending_monthly"
                    " (month, kind, category, account_id, total, entries)"
                    " VALUES (:m, 'expense', :c, :a, CAST(:t AS numeric), 1)"
                ),
                {
                    "m": finance.add_months(this_month, -back),
                    "c": category,
                    "a": CHECKING,
                    "t": total,
                },
            )
    body = client.get("/api/analytics/projection", params={"months": 1}).json()
    assert body["assumptions"]["expensesSource"] == "average"
    assert body["assumptions"]["expensesMonths"] == 2
    assert body["assumptions"]["expenses"] == "1000.00"


def test_projection_without_data(client: TestClient):
    body = client.get("/api/analytics/projection").json()
    assert body["assumptions"]["expensesSource"] == "none"
    assert len(body["months"]) == 120
    assert body["months"][-1]["netWorth"] == "0.00"
    assert client.get("/api/analytics/projection", params={"months": 361}).status_code == 422


def test_loan_category_constant_matches_the_core_import_rule():
    # O Core importa as parcelas na categoria "financiamento" (ofx.go).
    assert planning_api.LOAN_CATEGORY == "financiamento"


def test_a_loan_whose_table_does_not_close_does_not_hide_the_others(
    engine: Engine, client: TestClient
):
    apply(engine, loan(1))
    apply(engine, loan_account())
    broken_id = uuid7()
    payload = loan(1).payload | {
        "loanId": str(broken_id),
        "name": "Absurdo",
        "system": "price",
        "annualRate": "99",
        "remainingMonths": 600,
        "outstanding": "1000000.00",
    }
    apply(engine, event("loan.updated", payload, broken_id))
    apply(engine, loan_account(broken_id))
    body = client.get("/api/analytics/loans").json()
    by_name = {item["name"]: item for item in body["loans"]}
    assert by_name["Absurdo"]["summary"] is None
    assert "juros" in by_name["Absurdo"]["error"]
    assert by_name["Apartamento"]["summary"]["installments"] == 120
