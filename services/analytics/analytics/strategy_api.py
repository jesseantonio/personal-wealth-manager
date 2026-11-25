"""Endpoints da estratégia DCA (ADR-037): o backtest pelo histórico diário e
os sinais dos planos, com o acerto de cada um.

Como os outros resumos, leem só o modelo de leitura. As contas do backtest
ficam em strategy.py; aqui só se lê o banco e se monta a resposta.
"""

from decimal import Decimal
from typing import Annotated, Any

from fastapi import APIRouter, HTTPException, Query

from analytics import strategy
from analytics.api import MY_ACCOUNTS, Database, Profile, _money, _rows
from analytics.finance import add_months

router = APIRouter(prefix="/api/analytics/strategy")

MONEY = r"^[0-9]{1,15}(\.[0-9]{1,2})?$"
SYMBOL = r"^[A-Z0-9]{2,12}$"
MAX_YEARS = 10


@router.get("/history")
def history(db: Database) -> dict[str, Any]:
    """Até que dia vai o histórico de cada ativo, e de onde ele veio."""
    with db.connect() as conn:
        items = _rows(
            conn,
            """
            SELECT m.symbol, m.source, m.first_day::text AS "firstDay", m.through::text AS through,
                   (SELECT count(*) FROM price_history_view h WHERE h.symbol = m.symbol) AS days
              FROM price_history_meta m
             ORDER BY m.symbol
            """,
        )
    return {"assets": items}


def _point(p: strategy.Point) -> dict[str, Any]:
    return {"day": p.day.isoformat(), "invested": _money(p.invested), "value": _money(p.value)}


@router.get("/backtest")
def backtest(
    db: Database,
    symbol: Annotated[str, Query(pattern=SYMBOL, description="O ativo, como BTC.")],
    amount: Annotated[str, Query(pattern=MONEY, description="O valor de cada compra, em reais.")],
    frequency: Annotated[str, Query(pattern="^(monthly|weekly)$")] = "monthly",
    day: Annotated[
        int, Query(ge=1, le=28, description="Dia do mês (1 a 28) ou da semana (1, segunda, a 7).")
    ] = 5,
    years: Annotated[
        int | None,
        Query(ge=1, le=MAX_YEARS, description="Quantos anos para trás. Sem ele, todo o histórico."),
    ] = None,
) -> dict[str, Any]:
    """O que teria acontecido comprando amount do ativo em cada data do plano,
    pelos fechamentos diários: o resumo, a curva do investido e do valor, e a
    rentabilidade de cada ano, ao lado da variação do ativo."""
    with db.connect() as conn:
        closes = [
            (row["day"], row["close"])
            for row in _rows(
                conn,
                "SELECT day, close FROM price_history_view WHERE symbol = :symbol ORDER BY day",
                {"symbol": symbol},
            )
        ]
        meta = _rows(
            conn, "SELECT source FROM price_history_meta WHERE symbol = :symbol", {"symbol": symbol}
        )
    if not closes:
        raise HTTPException(
            422, f"ainda não há histórico de {symbol}: o Collector busca uma vez por hora"
        )
    start = None
    if years is not None:
        last = closes[-1][0]
        start = add_months(last, -12 * years)
    try:
        result = strategy.backtest(
            closes, strategy.Plan(amount=Decimal(amount), frequency=frequency, day=day), start
        )
    except strategy.BacktestError as exc:
        raise HTTPException(422, str(exc)) from exc

    lump = result.lump_sum_value
    return {
        "symbol": symbol,
        "source": meta[0]["source"] if meta else None,
        "plan": {"amount": _money(Decimal(amount)), "frequency": frequency, "day": day},
        "start": result.start.isoformat(),
        "end": result.end.isoformat(),
        "purchases": len(result.purchases),
        "invested": _money(result.invested),
        "fees": _money(result.fees),
        "quantity": str(result.quantity.normalize()),
        "averagePrice": _money(result.average_price),
        "lastPrice": _money(result.last_price),
        "value": _money(result.value),
        "profit": _money(result.profit),
        "returnPercent": _money(result.return_percent),
        "annualizedPercent": _money(result.annualized) if result.annualized is not None else None,
        "worst": (
            _point(result.worst)
            | {"returnPercent": _money(strategy.percent(result.worst.value, result.worst.invested))}
            if result.worst
            else None
        ),
        "lumpSum": {
            "value": _money(lump),
            "returnPercent": _money(strategy.percent(lump, result.invested)),
        },
        "series": [_point(p) for p in result.points],
        "years": [
            {
                "year": y.year,
                "invested": _money(y.invested),
                "totalInvested": _money(y.total_invested),
                "value": _money(y.value),
                "dcaReturnPercent": _money(y.dca_return),
                "assetChangePercent": _money(y.asset_change),
                "partial": y.partial,
            }
            for y in result.years
        ],
    }


@router.get("/signals")
def signals(
    db: Database,
    profile: Profile,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> dict[str, Any]:
    """Os sinais dos planos DCA do perfil, do mais novo para o mais velho, com o
    acerto de cada um: o preço do sinal (o da execução, se virou ordem; senão,
    o da hora do sinal) contra o preço de agora. Um sinal de compra acertou se
    o ativo subiu desde então, tenha a compra sido aprovada ou não."""
    with db.connect() as conn:
        items = _rows(
            conn,
            f"""
            SELECT s.signal_id::text AS "signalId", s.plan_id::text AS "planId",
                   s.account_id::text AS "accountId", s.symbol, s.amount, s.due_on AS "dueOn",
                   s.mode, coalesce(d.status, s.status) AS status,
                   coalesce(d.order_id, s.order_id)::text AS "orderId",
                   s.raised_at AS "raisedAt", d.decided_at AS "decidedAt",
                   coalesce(
                       (SELECT t.price FROM trade_view t
                         WHERE t.order_id = coalesce(d.order_id, s.order_id)),
                       (SELECT h.close FROM price_hourly_view h
                         WHERE h.symbol = s.symbol AND h.hour <= s.raised_at
                         ORDER BY h.hour DESC LIMIT 1),
                       (SELECT d.close FROM price_history_view d
                         WHERE d.symbol = s.symbol AND d.day <= s.due_on
                         ORDER BY d.day DESC LIMIT 1)
                   ) AS signal_price,
                   p.price AS current_price
              FROM signal_view s
              LEFT JOIN signal_decision_view d ON d.signal_id = s.signal_id
              LEFT JOIN price_view p ON p.symbol = s.symbol
             WHERE s.account_id IN ({MY_ACCOUNTS})
             ORDER BY s.raised_at DESC, s.signal_id DESC
             LIMIT :limit
            """,
            {"profile": profile, "limit": limit},
        )
    measured = []
    for item in items:
        signal_price, current = item.pop("signal_price"), item.pop("current_price")
        item["amount"] = _money(item["amount"])
        item["dueOn"] = item["dueOn"].isoformat()
        item["signalPrice"] = _money(signal_price) if signal_price else None
        item["currentPrice"] = _money(current) if current else None
        if signal_price and current:
            change = strategy.percent(current, signal_price)
            item["returnPercent"], item["hit"] = _money(change), change > 0
            measured.append(change)
        else:
            item["returnPercent"], item["hit"] = None, None
    hits = sum(1 for change in measured if change > 0)
    return {
        "signals": items,
        "summary": {
            "signals": len(items),
            "measured": len(measured),
            "hits": hits,
            "hitRatePercent": _money(Decimal(hits) / len(measured) * 100) if measured else None,
            "averageReturnPercent": (
                _money(sum(measured, Decimal(0)) / len(measured)) if measured else None
            ),
        },
    }
