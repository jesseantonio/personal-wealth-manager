"""A estratégia DCA (ADR-037): comprar o mesmo valor de um ativo em datas fixas,
sem olhar o preço. Aqui está o backtest: o que teria acontecido se a compra
tivesse sido feita nos últimos anos, pelos fechamentos diários reais.

Tudo em Decimal e sem banco, como em finance.py: as funções recebem os
fechamentos e devolvem os números, e são testadas sozinhas
(tests/test_strategy.py). É um teste da estratégia, não uma recomendação.

Regras do backtest:
- a compra é feita no fechamento do dia marcado; num dia sem fechamento, no
  primeiro dia seguinte que tiver;
- a taxa da corretora (0,1%) sai do valor da compra, como na corretora
  simulada: R$ 500 compram R$ 499,50 do ativo;
- o resultado é pelo último fechamento do histórico.
"""

from dataclasses import dataclass, field
from datetime import date, timedelta
from decimal import ROUND_DOWN, ROUND_HALF_UP, Decimal, localcontext

from analytics.finance import add_months

CENT = Decimal("0.01")
ZERO = Decimal(0)
ONE = Decimal(1)
HUNDRED = Decimal(100)
QUANTITY = Decimal("0.00000001")

# A taxa da corretora simulada: 0,1% do valor.
FEE_RATE = Decimal("0.001")

FREQUENCIES = ("monthly", "weekly")


class BacktestError(ValueError):
    """Um backtest que não dá para fazer com o histórico que existe."""


@dataclass(frozen=True)
class Plan:
    """O plano testado: amount a cada mês (no dia day, de 1 a 28) ou a cada
    semana (no dia da semana day, de 1, segunda, a 7, domingo)."""

    amount: Decimal
    frequency: str = "monthly"
    day: int = 5
    fee_rate: Decimal = FEE_RATE


@dataclass(frozen=True)
class Purchase:
    day: date
    price: Decimal
    amount: Decimal
    fee: Decimal
    quantity: Decimal


@dataclass(frozen=True)
class Point:
    """O plano num dia de compra (e no último dia): quanto foi investido e quanto valia."""

    day: date
    invested: Decimal
    value: Decimal


@dataclass(frozen=True)
class Year:
    year: int
    invested: Decimal  # investido no ano
    value: Decimal  # quanto o plano valia no último fechamento do ano
    total_invested: Decimal  # investido até o fim do ano
    dca_return: Decimal  # rentabilidade do plano no ano, em porcento
    asset_change: Decimal  # variação do preço do ativo no ano, em porcento
    partial: bool  # o ano não está inteiro no histórico (o primeiro ou o atual)


@dataclass
class Result:
    start: date
    end: date
    last_price: Decimal
    purchases: list[Purchase] = field(default_factory=list)
    points: list[Point] = field(default_factory=list)
    years: list[Year] = field(default_factory=list)
    invested: Decimal = ZERO
    quantity: Decimal = ZERO
    value: Decimal = ZERO
    fees: Decimal = ZERO
    annualized: Decimal | None = None  # taxa interna de retorno ao ano, em porcento
    worst: Point | None = None  # o dia de maior perda, em relação ao investido
    lump_sum_value: Decimal = ZERO  # tudo investido na primeira compra

    @property
    def profit(self) -> Decimal:
        return self.value - self.invested

    @property
    def return_percent(self) -> Decimal:
        return percent(self.value, self.invested)

    @property
    def average_price(self) -> Decimal:
        return money((self.invested - self.fees) / self.quantity) if self.quantity else ZERO


def money(value: Decimal) -> Decimal:
    return value.quantize(CENT, rounding=ROUND_HALF_UP)


def percent(value: Decimal, base: Decimal) -> Decimal:
    """(value / base - 1) em porcento, com duas casas; zero sem base."""
    if base <= 0:
        return ZERO
    return money((value / base - ONE) * HUNDRED)


def schedule(plan: Plan, start: date, end: date) -> list[date]:
    """As datas marcadas pelo plano, de start a end (inclusive)."""
    if plan.frequency == "monthly":
        if not 1 <= plan.day <= 28:
            raise BacktestError("no plano mensal, o dia vai de 1 a 28")
        first = date(start.year, start.month, plan.day)
        if first < start:
            first = add_months(first, 1)
        days, n = [], 0
        while (day := add_months(first, n)) <= end:
            days.append(day)
            n += 1
        return days
    if plan.frequency == "weekly":
        if not 1 <= plan.day <= 7:
            raise BacktestError("no plano semanal, o dia vai de 1 (segunda) a 7 (domingo)")
        day = start + timedelta(days=(plan.day - 1 - start.weekday()) % 7)
        days = []
        while day <= end:
            days.append(day)
            day += timedelta(days=7)
        return days
    raise BacktestError("a frequência é monthly ou weekly")


def _close_on_or_after(closes: list[tuple[date, Decimal]], day: date, start: int) -> int | None:
    """O índice do primeiro fechamento em day ou depois, a partir de start."""
    for i in range(start, len(closes)):
        if closes[i][0] >= day:
            return i
    return None


def _irr(flows: list[tuple[date, Decimal]], end: date, value: Decimal) -> Decimal | None:
    """A taxa ao ano (em porcento) que leva as compras ao valor final: a taxa
    interna de retorno, por bisseção. None com menos de um ano de plano: a taxa
    anual de poucos meses é um número sem sentido (33% em dois meses viram
    milhares por cento ao ano)."""
    if not flows or (end - flows[0][0]).days < 365 or value <= 0:
        return None
    with localcontext() as ctx:
        ctx.prec = 28

        def gap(rate: Decimal) -> Decimal:
            total = ZERO
            for day, amount in flows:
                years = Decimal((end - day).days) / Decimal(365)
                total += amount * (ONE + rate) ** years
            return value - total

        low, high = Decimal("-0.99"), Decimal(100)
        if gap(low) < 0 or gap(high) > 0:
            return None
        for _ in range(80):
            mid = (low + high) / 2
            if gap(mid) > 0:
                low = mid
            else:
                high = mid
        return money(low * HUNDRED)


def backtest(closes: list[tuple[date, Decimal]], plan: Plan, start: date | None = None) -> Result:
    """O plano aplicado aos fechamentos (do mais antigo para o mais novo), a
    partir de start (sem ele, do primeiro fechamento)."""
    if plan.amount < CENT:
        raise BacktestError("o valor de cada compra precisa ser de pelo menos R$ 0,01")
    if not closes:
        raise BacktestError("ainda não há histórico de preços deste ativo")
    first_day, end = closes[0][0], closes[-1][0]
    start = max(start or first_day, first_day)
    if start > end:
        raise BacktestError("o período começa depois do último fechamento")

    result = Result(start=start, end=end, last_price=closes[-1][1])
    cursor = 0
    for target in schedule(plan, start, end):
        index = _close_on_or_after(closes, target, cursor)
        if index is None:
            break
        cursor = index + 1
        day, price = closes[index]
        fee = money(plan.amount * plan.fee_rate)
        quantity = ((plan.amount - fee) / price).quantize(QUANTITY, rounding=ROUND_DOWN)
        result.purchases.append(Purchase(day, price, plan.amount, fee, quantity))
    if not result.purchases:
        raise BacktestError("nenhuma compra cabe no período: escolha um período maior")

    # O valor do plano em cada dia de compra e no último dia.
    by_day = {p.day: p for p in result.purchases}
    invested = quantity = fees = ZERO
    for day, price in closes:
        if day < start:
            continue
        bought = by_day.get(day)
        if bought:
            invested += bought.amount
            quantity += bought.quantity
            fees += bought.fee
        if quantity == 0:
            continue
        point = Point(day, invested, money(quantity * price))
        if bought or day == end:
            result.points.append(point)
        loss = point.value / point.invested
        if result.worst is None or loss < result.worst.value / result.worst.invested:
            result.worst = point
    result.invested, result.quantity, result.fees = invested, quantity, fees
    result.value = money(quantity * result.last_price)

    flows = [(p.day, p.amount) for p in result.purchases]
    result.annualized = _irr(flows, end, result.value)
    first = result.purchases[0]
    lump_quantity = ((invested - money(invested * plan.fee_rate)) / first.price).quantize(
        QUANTITY, rounding=ROUND_DOWN
    )
    result.lump_sum_value = money(lump_quantity * result.last_price)
    result.years = _years(closes, result)
    return result


def _years(closes: list[tuple[date, Decimal]], result: Result) -> list[Year]:
    """A rentabilidade do plano e a variação do ativo em cada ano civil.

    A do plano no ano é pelo método de Dietz simplificado: o ganho do ano
    dividido pelo que valia no começo mais metade do que entrou no ano.
    """
    years: list[Year] = []
    value_before = ZERO
    total_invested = ZERO
    quantity = ZERO
    purchases = iter(result.purchases)
    pending = next(purchases, None)
    for year in range(result.start.year, result.end.year + 1):
        in_year = [(d, p) for d, p in closes if d.year == year and d >= result.start]
        if not in_year:
            continue
        invested_year = ZERO
        while pending is not None and pending.day.year == year:
            invested_year += pending.amount
            quantity += pending.quantity
            pending = next(purchases, None)
        total_invested += invested_year
        value_end = money(quantity * in_year[-1][1])
        gain = value_end - value_before - invested_year
        base = value_before + invested_year / 2
        years.append(
            Year(
                year=year,
                invested=invested_year,
                value=value_end,
                total_invested=total_invested,
                dca_return=money(gain / base * HUNDRED) if base > 0 else ZERO,
                asset_change=percent(
                    in_year[-1][1], _year_open(closes, year, result.start, in_year)
                ),
                partial=in_year[0][0] > date(year, 1, 1) or in_year[-1][0] < date(year, 12, 31),
            )
        )
        value_before = value_end
    return years


def _year_open(
    closes: list[tuple[date, Decimal]], year: int, start: date, in_year: list[tuple[date, Decimal]]
) -> Decimal:
    """O preço de partida do ano: o último fechamento do ano anterior, ou, no
    ano em que o período começa, o primeiro fechamento do período."""
    if year == start.year:
        return in_year[0][1]
    before = [p for d, p in closes if d.year == year - 1]
    return before[-1] if before else in_year[0][1]
