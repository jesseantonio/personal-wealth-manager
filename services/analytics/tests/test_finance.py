"""As contas de planejamento, sem banco: tabela, amortização extra e projeção."""

from datetime import date
from decimal import Decimal as D

import pytest

from analytics import finance
from analytics.finance import Assumptions, Loan, Prepayment, Salary


def loan(system: str = "sac", **changes) -> Loan:
    base = {
        "outstanding": D("120000.00"),
        "remaining_months": 120,
        "annual_rate": D("12"),
        "system": system,
        "monthly_fees": D("50.00"),
        "next_due": date(2026, 12, 10),
    }
    return Loan(**(base | changes))


def test_monthly_rate_is_the_equivalent_of_the_annual_rate():
    rate = finance.monthly_rate(D("12"))
    assert abs((1 + rate) ** 12 - D("1.12")) < D("1e-20")
    assert finance.monthly_rate(D(0)) == 0


def test_add_months_keeps_the_day_or_takes_the_last_one():
    assert finance.add_months(date(2026, 1, 31), 1) == date(2026, 2, 28)
    assert finance.add_months(date(2027, 12, 10), 2) == date(2028, 2, 10)
    assert finance.add_months(date(2028, 1, 31), 1) == date(2028, 2, 29)


@pytest.mark.parametrize("system", ["sac", "price"])
def test_schedule_pays_exactly_the_outstanding_balance(system):
    rows = finance.schedule(loan(system)).installments
    assert len(rows) == 120
    assert sum(r.amortization for r in rows) == D("120000.00")
    assert rows[-1].balance == 0
    assert rows[0].due == date(2026, 12, 10)
    assert rows[1].due == date(2027, 1, 10)
    assert all(r.payment == r.amortization + r.interest + r.fees for r in rows)


def test_sac_has_constant_amortization_and_falling_payments():
    rows = finance.schedule(loan("sac")).installments
    assert rows[0].amortization == D("1000.00")
    assert rows[0].interest == D("1138.66"), "120.000 x 0,94888% ao mês = 1.138,655"
    assert rows[0].payment == D("2188.66")
    assert rows[1].payment < rows[0].payment


def test_price_has_constant_payments():
    rows = finance.schedule(loan("price", monthly_fees=D(0))).installments
    payments = {r.payment for r in rows[:-1]}
    assert len(payments) == 1, "a parcela é a mesma até a última"
    # PMT = PV * i / (1 - (1+i)^-n), conferida por fora.
    i = 1.12 ** (1 / 12) - 1
    expected = round(120000 * i / (1 - (1 + i) ** -120), 2)
    assert float(rows[0].payment) == pytest.approx(expected, abs=0.01)
    assert abs(rows[-1].payment - rows[0].payment) < D("1.00")


def test_zero_rate_and_paid_off_loans():
    rows = finance.schedule(loan("price", annual_rate=D(0), monthly_fees=D(0))).installments
    assert {r.payment for r in rows} == {D("1000.00")}
    assert finance.schedule(loan(outstanding=D(0), remaining_months=0)).installments == []


def test_a_payment_that_does_not_cover_interest_is_an_error():
    # 99% ao ano em 600 parcelas: a parcela Price, arredondada, fica igual aos
    # juros, e a dívida nunca diminuiria.
    with pytest.raises(finance.LoanError):
        finance.schedule(
            loan("price", annual_rate=D("99"), remaining_months=600, outstanding=D("1000000.00"))
        )


@pytest.mark.parametrize("system", ["sac", "price"])
def test_prepayment_shortening_the_term(system):
    base = loan(system)
    result = finance.simulate(base, Prepayment(D("20000.00"), date(2027, 6, 1), "term"))
    assert result.applied == D("20000.00")
    assert result.month == date(2027, 6, 10)
    assert result.months_saved > 0
    assert result.interest_saved > 0
    assert sum(r.amortization + r.extra for r in result.scenario.installments) == D("120000.00")
    # A parcela seguinte é a mesma de antes (SAC: mesma amortização; Price: mesma parcela).
    i = next(n for n, r in enumerate(result.scenario.installments) if r.extra > 0)
    before = result.baseline.installments[i + 1]
    after = result.scenario.installments[i + 1]
    if system == "sac":
        assert after.amortization == before.amortization
    else:
        assert after.payment - after.fees == before.payment - before.fees


@pytest.mark.parametrize("system", ["sac", "price"])
def test_prepayment_lowering_the_payment(system):
    prepayment = Prepayment(D("20000.00"), date(2027, 6, 1), "installment")
    result = finance.simulate(loan(system), prepayment)
    assert result.months_saved == 0
    assert result.interest_saved > 0
    i = next(n for n, r in enumerate(result.scenario.installments) if r.extra > 0)
    assert result.next_payment == result.scenario.installments[i + 1].payment
    assert result.next_payment < result.baseline.installments[i + 1].payment


def test_prepayment_larger_than_the_debt_pays_it_off():
    result = finance.simulate(loan(), Prepayment(D("1000000.00"), date(2026, 12, 1), "term"))
    assert result.applied == D("119000.00"), "o saldo depois da primeira parcela"
    assert len(result.scenario.installments) == 1
    assert result.next_payment is None


def assumptions(**changes) -> Assumptions:
    base = {
        "start": date(2026, 12, 1),
        "today": date(2026, 11, 16),
        "months": 13,
        "liquid": D("1000.00"),
        "fgts": D("10000.00"),
        "pension": D("500.00"),
        "investments": D("2000.00"),
        "salaries": [Salary(gross=D("6000.00"), net=D("5000.00"), fgts=True, vacation_month=3)],
        "loans": [],
        "expenses": D("3000.00"),
        "cdi_monthly_percent": D(0),
        "cdi_share": D(100),
    }
    return Assumptions(**(base | changes))


def test_projection_with_salary_13th_and_vacation():
    months = finance.project(assumptions())
    dec, jan, mar = months[0], months[1], months[3]
    assert dec.month == date(2026, 12, 1)
    assert dec.income == D("10000.00"), "dezembro tem o 13º"
    assert dec.fgts_deposit == D("960.00")
    assert jan.income == D("5000.00")
    assert jan.fgts_deposit == D("480.00")
    assert mar.income == D("6666.67"), "o terço de férias"
    assert mar.fgts_deposit == D("640.00")
    assert dec.liquid == D("1000.00") + D("10000.00") - D("3000.00")
    assert jan.liquid == dec.liquid + D("2000.00")
    assert dec.fgts > D("10960.00"), "o FGTS rende"
    assert dec.net_worth == dec.liquid + dec.fgts + D("2000.00") + D("500.00")


def test_projection_pays_the_installments_and_the_debt_falls():
    debt = loan("sac", next_due=date(2026, 12, 10))
    months = finance.project(assumptions(loans=[debt], salaries=[], expenses=D(0)))
    first = finance.schedule(debt).installments[0]
    assert months[0].installments == first.payment
    assert months[0].debt == first.balance
    assert months[0].liquid == D("1000.00") - first.payment
    assert months[1].debt < months[0].debt


def test_projection_starts_after_installments_already_due():
    # O demonstrativo é de meses atrás: as parcelas vencidas contam como pagas.
    debt = loan("sac", next_due=date(2026, 9, 10))
    months = finance.project(assumptions(loans=[debt], salaries=[], expenses=D(0)))
    rows = finance.schedule(debt).installments
    assert months[0].installments == rows[3].payment, "dezembro é a quarta parcela"
    assert months[0].debt == rows[3].balance


def test_cash_earns_cdi_only_when_positive():
    months = finance.project(
        assumptions(salaries=[], expenses=D(0), cdi_monthly_percent=D("1"), cdi_share=D(100))
    )
    assert months[0].liquid == D("1010.00")
    negative = finance.project(
        assumptions(liquid=D("-1000.00"), salaries=[], expenses=D(0), cdi_monthly_percent=D("1"))
    )
    assert negative[0].liquid == D("-1000.00")


def test_projection_pays_this_month_installment_from_the_cash():
    # Hoje é 16/11 e a parcela vence em 25/11: a dívida cai e o dinheiro também,
    # no primeiro mês da projeção.
    debt = loan("sac", next_due=date(2026, 11, 25))
    months = finance.project(assumptions(loans=[debt], salaries=[], expenses=D(0)))
    rows = finance.schedule(debt).installments
    assert months[0].installments == rows[0].payment + rows[1].payment, "novembro e dezembro"
    assert months[0].debt == rows[1].balance
    assert months[0].liquid == D("1000.00") - rows[0].payment - rows[1].payment


def test_vacation_third_only_with_carteira_assinada():
    salary = Salary(gross=D("6000.00"), net=D("5000.00"), fgts=False, vacation_month=12)
    months = finance.project(assumptions(salaries=[salary]))
    assert months[0].income == D("5000.00"), "sem 13º e sem terço"
    assert months[0].fgts_deposit == 0


def test_a_tiny_sac_balance_still_ends():
    rows = finance.schedule(loan("sac", outstanding=D("1.00"), remaining_months=600)).installments
    assert len(rows) == 100
    assert rows[-1].balance == 0


def test_upcoming_skips_installments_already_due():
    full = finance.schedule(loan("sac", next_due=date(2026, 9, 10)))
    later = finance.upcoming(full, date(2026, 11, 16))
    assert later.installments[0].due == date(2026, 12, 10)
    assert later.total_interest < full.total_interest
