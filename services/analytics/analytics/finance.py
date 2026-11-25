"""Contas de planejamento (ADR-029): a tabela de um financiamento, a amortização
extra e a projeção do patrimônio mês a mês.

Tudo em Decimal, sem ponto flutuante, e sem banco: as funções recebem os
números e devolvem os números, e por isso são testadas sozinhas
(tests/test_finance.py). Os endpoints em api.py leem o modelo de leitura e
chamam estas funções.

São estimativas, e dizem quais hipóteses usam: a TR e a inflação ficam em
zero, os encargos do financiamento ficam constantes e os investimentos ficam
com o valor de hoje.
"""

from dataclasses import dataclass, field
from datetime import date
from decimal import ROUND_HALF_UP, Decimal, localcontext

CENT = Decimal("0.01")
ZERO = Decimal(0)
HUNDRED = Decimal(100)

# Um financiamento não passa de 600 parcelas (50 anos); a projeção, de 30 anos.
MAX_INSTALLMENTS = 600
MAX_PROJECTION_MONTHS = 360

# O que o empregador deposita no FGTS: 8% do bruto.
FGTS_DEPOSIT = Decimal("0.08")
# O FGTS rende 3% ao ano mais a TR (a TR fica em zero na projeção).
FGTS_ANNUAL_PERCENT = Decimal(3)


def money(value: Decimal) -> Decimal:
    """Arredonda para centavos, como o banco faz (metade para cima)."""
    return value.quantize(CENT, rounding=ROUND_HALF_UP)


def monthly_rate(annual_percent: Decimal) -> Decimal:
    """A taxa mensal equivalente a uma taxa efetiva anual em porcento.

    (1 + a)^(1/12) - 1: 8,47% ao ano dá cerca de 0,679% ao mês.
    """
    if annual_percent == 0:
        return ZERO
    with localcontext() as ctx:
        ctx.prec = 34
        return (1 + annual_percent / HUNDRED) ** (Decimal(1) / Decimal(12)) - 1


def add_months(day: date, months: int) -> date:
    """O mesmo dia, months meses depois. Num mês mais curto, o último dia."""
    total = day.month - 1 + months
    year, month = day.year + total // 12, total % 12 + 1
    last = [31, 29 if _leap(year) else 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31][month - 1]
    return date(year, month, min(day.day, last))


def _leap(year: int) -> bool:
    return year % 4 == 0 and (year % 100 != 0 or year % 400 == 0)


def month_key(day: date) -> tuple[int, int]:
    return day.year, day.month


# ---------- Financiamento ----------


@dataclass(frozen=True)
class Loan:
    """O que a tabela precisa de um financiamento: o saldo devedor informado e
    as condições."""

    outstanding: Decimal
    remaining_months: int
    annual_rate: Decimal  # efetiva ao ano, em porcento
    system: str  # "sac" ou "price"
    monthly_fees: Decimal
    next_due: date


@dataclass(frozen=True)
class Prepayment:
    """Uma amortização extra, paga junto da parcela do mês `month`.

    mode "term" mantém a parcela e encurta o prazo; "installment" mantém o
    prazo e diminui a parcela.
    """

    amount: Decimal
    month: date  # o primeiro dia do mês
    mode: str


@dataclass
class Installment:
    number: int
    due: date
    payment: Decimal  # amortização + juros + encargos
    interest: Decimal
    amortization: Decimal
    fees: Decimal
    balance: Decimal  # saldo devedor depois da parcela (e da amortização extra)
    extra: Decimal = ZERO


@dataclass
class Schedule:
    installments: list[Installment] = field(default_factory=list)

    @property
    def total_interest(self) -> Decimal:
        return sum((i.interest for i in self.installments), ZERO)

    @property
    def total_paid(self) -> Decimal:
        return sum((i.payment + i.extra for i in self.installments), ZERO)

    @property
    def payoff(self) -> date | None:
        return self.installments[-1].due if self.installments else None


class LoanError(ValueError):
    """Condições com que a tabela não fecha (a parcela não paga nem os juros)."""


def _price_payment(balance: Decimal, rate: Decimal, months: int) -> Decimal:
    """A parcela fixa da tabela Price: amortização + juros, sem os encargos."""
    if rate == 0:
        return money(balance / months)
    with localcontext() as ctx:
        ctx.prec = 34
        return money(balance * rate / (1 - (1 + rate) ** -months))


def schedule(loan: Loan, prepayment: Prepayment | None = None) -> Schedule:
    """A tabela do financiamento, a partir do saldo devedor informado.

    SAC: a amortização é o saldo dividido pelas parcelas que faltam, e a
    parcela cai com os juros. Price: a parcela (sem os encargos) é fixa, e a
    amortização é o que sobra dela depois dos juros. A última parcela leva o
    resto do saldo, para os centavos de arredondamento não sobrarem.
    """
    result = Schedule()
    balance, left = loan.outstanding, loan.remaining_months
    if balance <= 0 or left <= 0:
        return result
    rate = monthly_rate(loan.annual_rate)
    sac = loan.system == "sac"
    # Pelo menos um centavo: um saldo pequeno com muitas parcelas ainda acaba.
    amortization = max(money(balance / left), CENT) if sac else ZERO
    payment = ZERO if sac else _price_payment(balance, rate, left)
    pending = prepayment

    number = 0
    while balance > 0 and left > 0 and number < MAX_INSTALLMENTS:
        number += 1
        due = add_months(loan.next_due, number - 1)
        interest = money(balance * rate)
        amort = amortization if sac else payment - interest
        if amort <= 0:
            raise LoanError("a parcela não paga nem os juros: confira a taxa e o prazo")
        if left == 1 or amort > balance:
            amort = balance
        balance -= amort
        left -= 1
        row = Installment(
            number=number,
            due=due,
            payment=amort + interest + loan.monthly_fees,
            interest=interest,
            amortization=amort,
            fees=loan.monthly_fees,
            balance=balance,
        )
        if pending and balance > 0 and month_key(due) >= month_key(pending.month):
            row.extra = min(pending.amount, balance)
            balance -= row.extra
            row.balance = balance
            if pending.mode == "installment" and left > 0 and balance > 0:
                # Mesmo prazo, parcela menor.
                if sac:
                    amortization = max(money(balance / left), CENT)
                else:
                    payment = _price_payment(balance, rate, left)
            pending = None
        result.installments.append(row)
    return result


@dataclass(frozen=True)
class Comparison:
    baseline: Schedule
    scenario: Schedule
    applied: Decimal  # quanto da amortização extra coube no saldo
    month: date | None  # o mês em que ela entrou

    @property
    def interest_saved(self) -> Decimal:
        return self.baseline.total_interest - self.scenario.total_interest

    @property
    def months_saved(self) -> int:
        return len(self.baseline.installments) - len(self.scenario.installments)

    @property
    def next_payment(self) -> Decimal | None:
        """A primeira parcela depois da amortização extra."""
        rows = self.scenario.installments
        for i, row in enumerate(rows):
            if row.extra > 0:
                return rows[i + 1].payment if i + 1 < len(rows) else None
        return None


def simulate(loan: Loan, prepayment: Prepayment) -> Comparison:
    """A tabela sem e com a amortização extra, para comparar."""
    scenario = schedule(loan, prepayment)
    extra = next((row for row in scenario.installments if row.extra > 0), None)
    return Comparison(
        baseline=schedule(loan),
        scenario=scenario,
        applied=extra.extra if extra else ZERO,
        month=extra.due if extra else None,
    )


def upcoming(schedule: Schedule, today: date) -> Schedule:
    """Só as parcelas que vencem de hoje em diante: as de um demonstrativo
    antigo, já vencidas, não são mais "a próxima" nem juros "que faltam"."""
    return Schedule([row for row in schedule.installments if row.due >= today])


# ---------- Projeção ----------


@dataclass(frozen=True)
class Salary:
    gross: Decimal
    net: Decimal
    fgts: bool
    vacation_month: int | None


@dataclass(frozen=True)
class Assumptions:
    """O ponto de partida e as hipóteses da projeção."""

    start: date  # o primeiro dia do primeiro mês projetado
    today: date  # o que venceu antes de hoje já foi pago
    months: int
    liquid: Decimal  # contas com extrato (o cartão entra negativo)
    fgts: Decimal
    pension: Decimal
    investments: Decimal  # a carteira a valor de mercado: fica com o valor de hoje
    salaries: list[Salary]
    loans: list[Loan]
    expenses: Decimal  # gastos por mês, fora as parcelas dos financiamentos
    cdi_monthly_percent: Decimal  # rendimento do dinheiro em conta, ao mês
    cdi_share: Decimal  # quanto do CDI o dinheiro em conta rende, em porcento


@dataclass(frozen=True)
class Month:
    month: date
    income: Decimal
    expenses: Decimal
    installments: Decimal
    fgts_deposit: Decimal
    liquid: Decimal
    fgts: Decimal
    investments: Decimal
    pension: Decimal
    debt: Decimal

    @property
    def net_worth(self) -> Decimal:
        return self.liquid + self.fgts + self.investments + self.pension - self.debt


def _income(salaries: list[Salary], month: int) -> tuple[Decimal, Decimal]:
    """O que entra no mês (líquido) e o que vai para o FGTS.

    Com carteira assinada, dezembro tem o 13º, e o mês das férias tem o terço.
    O FGTS é 8% de tudo isso, sobre o bruto.
    """
    income = deposit = ZERO
    for s in salaries:
        factor = Decimal(1)
        if s.fgts and month == 12:
            factor += 1  # 13º salário
        if s.fgts and s.vacation_month == month:
            factor += Decimal(1) / Decimal(3)  # terço de férias
        income += money(s.net * factor)
        if s.fgts:
            deposit += money(s.gross * factor * FGTS_DEPOSIT)
    return income, deposit


def project(a: Assumptions) -> list[Month]:
    """O patrimônio mês a mês, do mês `start` em diante.

    Cada mês: o dinheiro em conta rende o CDI (se for positivo), recebe os
    salários e paga os gastos e as parcelas; o FGTS recebe o depósito e rende
    3% ao ano; a dívida segue a tabela de cada financiamento. Nenhuma decisão
    é tomada pela pessoa: é o que acontece se tudo continuar como está.
    """
    cdi = a.cdi_monthly_percent / HUNDRED * a.cdi_share / HUNDRED
    fgts_rate = monthly_rate(FGTS_ANNUAL_PERCENT)

    # Parcelas e saldo devedor de cada mês, somando os financiamentos. As
    # parcelas que venceram antes de hoje (um demonstrativo antigo) contam como
    # pagas: a dívida começa depois delas. As que vencem de hoje até o início
    # da projeção ainda vão sair do dinheiro em conta: entram no primeiro mês.
    payments: dict[tuple[int, int], Decimal] = {}
    balances: list[list[tuple[tuple[int, int], Decimal]]] = []
    for loan in a.loans:
        rows = schedule(loan).installments
        start_balance = loan.outstanding
        timeline = []
        for row in rows:
            if row.due < a.today:
                start_balance = row.balance
                continue
            key = max(month_key(row.due), month_key(a.start))
            payments[key] = payments.get(key, ZERO) + row.payment
            timeline.append((key, row.balance))
        balances.append([((0, 0), start_balance), *timeline])

    liquid, fgts = a.liquid, a.fgts
    result = []
    for k in range(a.months):
        day = add_months(a.start, k)
        key = month_key(day)
        income, deposit = _income(a.salaries, day.month)
        installments = payments.get(key, ZERO)
        if liquid > 0 and cdi > 0:
            liquid += money(liquid * cdi)
        liquid += income - a.expenses - installments
        fgts += money(fgts * fgts_rate) + deposit
        debt = sum(
            (next(b for m, b in reversed(timeline) if m <= key) for timeline in balances), ZERO
        )
        result.append(
            Month(
                month=day,
                income=income,
                expenses=a.expenses,
                installments=installments,
                fgts_deposit=deposit,
                liquid=liquid,
                fgts=fgts,
                investments=a.investments,
                pension=a.pension,
                debt=debt,
            )
        )
    return result
