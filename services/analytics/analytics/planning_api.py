"""Endpoints de planejamento (ADR-029): financiamentos, simulação de
amortização extra e a projeção do patrimônio.

Como os outros resumos, leem só o modelo de leitura do Analytics. As contas
ficam em finance.py; aqui só se lê o banco e se monta a resposta.
"""

from datetime import date, datetime
from decimal import Decimal
from typing import Annotated, Any
from zoneinfo import ZoneInfo

from fastapi import APIRouter, HTTPException, Path, Query
from sqlalchemy import Connection, text

from analytics import finance, settings
from analytics.api import MY_ACCOUNTS, Database, Profile, _money, _rows

router = APIRouter(prefix="/api/analytics")

MONEY = r"^[0-9]{1,15}(\.[0-9]{1,2})?$"

# A categoria das parcelas, quando lançadas ou importadas no extrato. Fica
# fora da média dos gastos: as parcelas já entram pela tabela do financiamento.
LOAN_CATEGORY = "financiamento"

# Quantos meses fechados entram na média dos gastos.
EXPENSE_MONTHS = 3


def _today() -> date:
    return datetime.now(ZoneInfo(settings.REPORT_TIMEZONE)).date()


def _month(day: date | None) -> str | None:
    return day.strftime("%Y-%m") if day else None


_LOANS = """
    SELECT loan_id::text AS "loanId", name, lender, system, trim_scale(annual_rate) AS annual_rate,
           monthly_fees, original_amount, outstanding, remaining_months, next_due_date, as_of,
           version
      FROM loan_view
"""


def _loan(row: dict) -> finance.Loan:
    return finance.Loan(
        outstanding=row["outstanding"],
        remaining_months=row["remaining_months"],
        annual_rate=row["annual_rate"],
        system=row["system"],
        monthly_fees=row["monthly_fees"],
        next_due=row["next_due_date"],
    )


def _schedule(loan: finance.Loan, prepayment: finance.Prepayment | None = None) -> finance.Schedule:
    try:
        return finance.schedule(loan, prepayment)
    except finance.LoanError as exc:
        raise HTTPException(422, str(exc)) from exc


def _installment(row: finance.Installment) -> dict[str, Any]:
    return {
        "number": row.number,
        "due": row.due.isoformat(),
        "payment": _money(row.payment),
        "interest": _money(row.interest),
        "amortization": _money(row.amortization),
        "fees": _money(row.fees),
        "extra": _money(row.extra),
        "balance": _money(row.balance),
    }


def _summary(schedule: finance.Schedule) -> dict[str, Any]:
    return {
        "installments": len(schedule.installments),
        "payoff": _month(schedule.payoff),
        "totalInterest": _money(schedule.total_interest),
        "totalPaid": _money(schedule.total_paid),
    }


def _describe(row: dict) -> dict[str, Any]:
    return {
        "loanId": row["loanId"],
        "name": row["name"],
        "lender": row["lender"],
        "system": row["system"],
        "annualRate": str(row["annual_rate"]),
        "monthlyFees": _money(row["monthly_fees"]),
        "originalAmount": _money(row["original_amount"]) if row["original_amount"] else None,
        "outstanding": _money(row["outstanding"]),
        "remainingMonths": row["remaining_months"],
        "nextDueDate": row["next_due_date"].isoformat(),
        "asOf": row["as_of"].isoformat(),
        "version": row["version"],
    }


def _find_loan(conn: Connection, loan_id: str) -> dict:
    rows = _rows(conn, _LOANS + " WHERE loan_id = CAST(:id AS uuid)", {"id": loan_id})
    if not rows:
        raise HTTPException(404, f"financiamento {loan_id} não encontrado")
    return rows[0]


UUID_PATTERN = "^[0-9a-fA-F]{8}-([0-9a-fA-F]{4}-){3}[0-9a-fA-F]{12}$"
LoanID = Annotated[str, Path(pattern=UUID_PATTERN)]


@router.get("/loans")
def loans(db: Database, profile: Profile) -> dict[str, Any]:
    """Os financiamentos, com a próxima parcela, a data de quitação e os juros
    que ainda faltam pagar, pela tabela a partir do último saldo devedor."""
    today = _today()
    with db.connect() as conn:
        rows = _rows(
            conn,
            _LOANS + f" WHERE loan_id IN ({MY_ACCOUNTS}) ORDER BY name, loan_id",
            {"profile": profile},
        )
    items = []
    for row in rows:
        try:
            schedule = finance.upcoming(finance.schedule(_loan(row)), today)
        except finance.LoanError as exc:
            # Um financiamento com condições erradas não esconde os outros.
            items.append(_describe(row) | {"next": None, "summary": None, "error": str(exc)})
            continue
        items.append(
            _describe(row)
            | {
                "next": _installment(schedule.installments[0]) if schedule.installments else None,
                "summary": _summary(schedule),
            }
        )
    return {
        "loans": items,
        "outstanding": _money(sum((row["outstanding"] for row in rows), Decimal(0))),
    }


@router.get("/loans/{loan_id}/schedule")
def loan_schedule(db: Database, loan_id: LoanID) -> dict[str, Any]:
    """A tabela inteira do financiamento, a partir do último saldo devedor."""
    with db.connect() as conn:
        row = _find_loan(conn, loan_id)
    schedule = _schedule(_loan(row))
    return _describe(row) | {
        "installments": [_installment(i) for i in schedule.installments],
        "summary": _summary(schedule),
    }


@router.get("/loans/{loan_id}/simulation")
def loan_simulation(
    db: Database,
    loan_id: LoanID,
    amount: Annotated[str, Query(pattern=MONEY, description="Valor da amortização extra.")],
    month: Annotated[
        str, Query(pattern=r"^\d{4}-(0[1-9]|1[0-2])$", description="Mês do pagamento.")
    ],
    mode: Annotated[
        str,
        Query(
            pattern="^(term|installment)$",
            description="term: diminui o prazo; installment: diminui a parcela.",
        ),
    ] = "term",
) -> dict[str, Any]:
    """Compara a tabela sem e com uma amortização extra (com dinheiro ou com o
    FGTS): quanto de juros deixa de pagar e quantas parcelas a menos, ou a
    parcela nova."""
    value = Decimal(amount)
    if value <= 0:
        raise HTTPException(422, "amount: a amortização precisa ser maior que zero")
    with db.connect() as conn:
        row = _find_loan(conn, loan_id)
    loan = _loan(row)
    start = date.fromisoformat(month + "-01")
    try:
        result = finance.simulate(loan, finance.Prepayment(value, start, mode))
    except finance.LoanError as exc:
        raise HTTPException(422, str(exc)) from exc
    index = next((n for n, i in enumerate(result.scenario.installments) if i.extra > 0), None)
    before = (
        result.baseline.installments[index + 1]
        if index is not None and index + 1 < len(result.baseline.installments)
        else None
    )
    return {
        "loanId": loan_id,
        "mode": mode,
        "requested": _money(value),
        "applied": _money(result.applied),
        "appliedOn": result.month.isoformat() if result.month else None,
        "baseline": _summary(result.baseline),
        "scenario": _summary(result.scenario),
        "interestSaved": _money(result.interest_saved),
        "monthsSaved": result.months_saved,
        "paymentBefore": _money(before.payment) if before else None,
        "paymentAfter": _money(result.next_payment) if result.next_payment is not None else None,
    }


def _scalar(conn: Connection, query: str, params: dict[str, Any] | None = None) -> Any:
    return conn.execute(text(query), params or {}).scalar_one()


@router.get("/projection")
def projection(
    db: Database,
    profile: Profile,
    months: Annotated[int, Query(ge=1, le=finance.MAX_PROJECTION_MONTHS)] = 120,
    expenses: Annotated[
        str | None,
        Query(pattern=MONEY, description="Gastos por mês. Sem ele, a média dos últimos meses."),
    ] = None,
    cdi_share: Annotated[
        int, Query(alias="cdiShare", ge=0, le=200, description="Quanto do CDI o dinheiro rende.")
    ] = 100,
) -> dict[str, Any]:
    """O patrimônio mês a mês, se tudo continuar como está: salários, gastos
    médios, parcelas dos financiamentos, FGTS e o dinheiro em conta rendendo o
    CDI. As hipóteses vão na resposta, junto com os números."""
    today = _today()
    this_month = today.replace(day=1)
    start = finance.add_months(this_month, 1)
    mine = {"profile": profile}
    with db.connect() as conn:
        balances = {
            row["type"]: row["total"]
            for row in _rows(
                conn,
                """
                SELECT type, sum(balance) AS total FROM account_view
                 WHERE profile_id = CAST(:profile AS uuid)
                 GROUP BY type
                """,
                mine,
            )
        }
        investments = _scalar(
            conn,
            f"""
            SELECT coalesce(sum(market_value), 0) FROM holding_valued
             WHERE quantity > 0 AND account_id IN ({MY_ACCOUNTS})
            """,
            mine,
        )
        salaries = _rows(
            conn,
            """
            SELECT gross, net, fgts, vacation_month FROM salary_view
             WHERE active AND profile_id = CAST(:profile AS uuid)
            """,
            mine,
        )
        loan_rows = _rows(
            conn, _LOANS + f" WHERE outstanding > 0 AND loan_id IN ({MY_ACCOUNTS})", mine
        )
        spent = conn.execute(
            text(
                f"""
                SELECT coalesce(sum(total), 0) AS total, count(DISTINCT month) AS months
                  FROM spending_monthly
                 WHERE kind = 'expense' AND lower(category) <> :loan
                   AND month >= :first AND month < :current
                   AND account_id IN ({MY_ACCOUNTS})
                """
            ),
            mine
            | {
                "loan": LOAN_CATEGORY,
                "first": finance.add_months(this_month, -EXPENSE_MONTHS),
                "current": this_month,
            },
        ).one()
        cdi = conn.execute(
            text(
                """
                SELECT rate, month FROM index_rate_view
                 WHERE index_name = 'cdi' ORDER BY month DESC LIMIT 1
                """
            )
        ).one_or_none()

    if expenses is not None:
        monthly_expenses, source = Decimal(expenses), "informed"
    elif spent.months:
        monthly_expenses, source = finance.money(spent.total / spent.months), "average"
    else:
        monthly_expenses, source = Decimal(0), "none"

    liquid = sum(
        (balances.get(t, Decimal(0)) for t in ("checking", "savings", "brokerage", "credit_card")),
        Decimal(0),
    )
    assumptions = finance.Assumptions(
        start=start,
        today=today,
        months=months,
        liquid=liquid,
        fgts=balances.get("fgts", Decimal(0)),
        pension=balances.get("pension", Decimal(0)),
        investments=investments,
        salaries=[
            finance.Salary(s["gross"], s["net"], s["fgts"], s["vacation_month"]) for s in salaries
        ],
        loans=[_loan(row) for row in loan_rows],
        expenses=monthly_expenses,
        cdi_monthly_percent=cdi.rate if cdi else Decimal(0),
        cdi_share=Decimal(cdi_share),
    )
    try:
        result = finance.project(assumptions)
    except finance.LoanError as exc:
        raise HTTPException(422, str(exc)) from exc

    clt = [s for s in salaries if s["fgts"]]
    debt_now = sum((row["outstanding"] for row in loan_rows), Decimal(0))
    now_total = liquid + assumptions.fgts + assumptions.pension + investments - debt_now
    return {
        "start": _month(start),
        "now": {
            "liquid": _money(liquid),
            "fgts": _money(assumptions.fgts),
            "pension": _money(assumptions.pension),
            "investments": _money(investments),
            "debt": _money(debt_now),
            "netWorth": _money(now_total),
        },
        "assumptions": {
            "monthlyIncome": _money(sum((s["net"] for s in salaries), Decimal(0))),
            "monthlyFgtsDeposit": _money(
                sum((finance.money(s["gross"] * finance.FGTS_DEPOSIT) for s in clt), Decimal(0))
            ),
            "expenses": _money(monthly_expenses),
            "expensesSource": source,
            "expensesMonths": spent.months,
            "cdiMonthly": str(cdi.rate.normalize()) if cdi else None,
            "cdiMonth": _month(cdi.month) if cdi else None,
            "cdiShare": cdi_share,
            "fgtsAnnual": str(finance.FGTS_ANNUAL_PERCENT),
            "salaries": len(salaries),
            "loans": len(loan_rows),
        },
        "months": [
            {
                "month": _month(m.month),
                "income": _money(m.income),
                "expenses": _money(m.expenses),
                "installments": _money(m.installments),
                "fgtsDeposit": _money(m.fgts_deposit),
                "liquid": _money(m.liquid),
                "fgts": _money(m.fgts),
                "investments": _money(m.investments),
                "pension": _money(m.pension),
                "debt": _money(m.debt),
                "netWorth": _money(m.net_worth),
            }
            for m in result
        ],
    }
