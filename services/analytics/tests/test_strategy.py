"""O backtest da estratégia DCA (ADR-037), sem banco."""

from datetime import date, timedelta
from decimal import Decimal

import pytest

from analytics import strategy
from analytics.strategy import BacktestError, Plan


def daily(start: date, prices: list[str]) -> list[tuple[date, Decimal]]:
    return [(start + timedelta(days=i), Decimal(p)) for i, p in enumerate(prices)]


def flat(start: date, days: int, price: str) -> list[tuple[date, Decimal]]:
    return daily(start, [price] * days)


def test_monthly_schedule_starts_on_the_next_marked_day():
    plan = Plan(amount=Decimal(100), day=5)
    days = strategy.schedule(plan, date(2024, 1, 10), date(2024, 4, 5))
    assert days == [date(2024, 2, 5), date(2024, 3, 5), date(2024, 4, 5)]


def test_weekly_schedule_uses_the_weekday():
    plan = Plan(amount=Decimal(100), frequency="weekly", day=1)  # segunda
    days = strategy.schedule(plan, date(2024, 1, 3), date(2024, 1, 22))
    assert days == [date(2024, 1, 8), date(2024, 1, 15), date(2024, 1, 22)]


@pytest.mark.parametrize(
    "plan",
    [
        Plan(amount=Decimal(100), day=29),
        Plan(amount=Decimal(100), frequency="weekly", day=0),
        Plan(amount=Decimal(100), frequency="daily"),
    ],
)
def test_invalid_plans_are_refused(plan: Plan):
    with pytest.raises(BacktestError):
        strategy.schedule(plan, date(2024, 1, 1), date(2024, 12, 31))


def test_buys_the_same_amount_and_pays_the_fee():
    # O preço cai pela metade e volta: o DCA compra mais barato e ganha.
    closes = daily(date(2024, 1, 1), ["100"] * 31 + ["50"] * 29 + ["100"] * 31)
    result = strategy.backtest(closes, Plan(amount=Decimal(500), day=1))

    assert [p.day for p in result.purchases] == [
        date(2024, 1, 1),
        date(2024, 2, 1),
        date(2024, 3, 1),
    ]
    assert [p.price for p in result.purchases] == [Decimal(100), Decimal(50), Decimal(100)]
    first = result.purchases[0]
    assert (first.fee, first.quantity) == (Decimal("0.50"), Decimal("4.99500000"))
    assert result.invested == Decimal(1500)
    assert result.quantity == Decimal("19.98000000")
    assert result.value == Decimal("1998.00")
    assert result.profit == Decimal("498.00")
    assert result.return_percent == Decimal("33.20")
    assert result.average_price == Decimal("75.00")
    # Tudo na primeira compra, a R$ 100, termina valendo o mesmo que entrou, menos a taxa.
    assert result.lump_sum_value == Decimal("1498.50")
    assert result.annualized is None, "menos de um ano: sem taxa anual"


def test_a_day_without_close_buys_on_the_next_day():
    closes = [(date(2024, 1, 4), Decimal(10)), (date(2024, 1, 8), Decimal(20))]
    result = strategy.backtest(closes, Plan(amount=Decimal(100), day=5), start=date(2024, 1, 1))
    assert [(p.day, p.price) for p in result.purchases] == [(date(2024, 1, 8), Decimal(20))]


def test_points_follow_each_purchase_and_the_last_day():
    closes = flat(date(2024, 1, 1), 70, "10")
    result = strategy.backtest(closes, Plan(amount=Decimal(100), day=1))
    assert [p.day for p in result.points] == [
        date(2024, 1, 1),
        date(2024, 2, 1),
        date(2024, 3, 1),
        date(2024, 3, 10),
    ]
    assert result.points[-1].invested == Decimal(300)


def test_worst_moment_is_the_deepest_loss():
    closes = daily(date(2024, 1, 1), ["100", "100", "40", "100"])
    result = strategy.backtest(closes, Plan(amount=Decimal(100), day=1))
    assert result.worst is not None
    assert result.worst.day == date(2024, 1, 3)
    assert result.worst.value == Decimal("39.96")


def test_years_show_the_plan_and_the_asset():
    # 2023 inteiro a 100; 2024 a 200: o ativo dobra no ano.
    closes = flat(date(2023, 1, 1), 365, "100") + flat(date(2024, 1, 1), 366, "200")
    result = strategy.backtest(closes, Plan(amount=Decimal(100), day=1))
    y2023, y2024 = result.years
    assert (y2023.year, y2023.invested) == (2023, Decimal(1200))
    assert (y2023.asset_change, y2023.partial) == (Decimal("0.00"), False)
    assert y2023.dca_return == Decimal("-0.20"), "só a taxa"
    assert (y2024.year, y2024.asset_change) == (2024, Decimal("100.00"))
    assert y2024.total_invested == Decimal(2400)
    assert y2024.dca_return > Decimal(50)
    # Um ano a 100 e outro a 200, comprando todo mês: R$ 2.400 viram R$ 3.596,40, uns 44% ao ano.
    assert result.annualized is not None and result.annualized == Decimal("44.27")


def test_the_first_year_of_a_shorter_period_starts_at_the_period():
    closes = flat(date(2023, 1, 1), 180, "100") + flat(date(2023, 6, 30), 185, "150")
    result = strategy.backtest(closes, Plan(amount=Decimal(100), day=1), start=date(2023, 7, 1))
    first = result.years[0]
    assert first.asset_change == Decimal("0.00"), "do começo do período, e não do ano"
    assert first.partial


@pytest.mark.parametrize(
    ("closes", "plan", "start"),
    [
        ([], Plan(amount=Decimal(100)), None),
        (flat(date(2024, 1, 1), 10, "1"), Plan(amount=Decimal(0)), None),
        (flat(date(2024, 1, 1), 3, "1"), Plan(amount=Decimal(100), day=20), None),
        (flat(date(2024, 1, 1), 3, "1"), Plan(amount=Decimal(100)), date(2025, 1, 1)),
    ],
)
def test_impossible_backtests_are_refused(closes, plan, start):
    with pytest.raises(BacktestError):
        strategy.backtest(closes, plan, start)
