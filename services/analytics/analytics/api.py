"""Endpoints de leitura: os resumos que as telas mostram (CQRS).

Tudo aqui lê só o schema do Analytics, montado pelos eventos. O front chega
por /api/analytics/* no Core, que repassa a requisição como veio.

Valores monetários e quantidades saem como texto decimal, já convertidos pelo
banco: nenhum passa por ponto flutuante.

Os resumos são do perfil do cabeçalho X-Profile-Id (ADR-036), que o Core
repassa como veio; sem ele, do perfil Principal. Cotações e taxas são de
todos.
"""

import logging
import uuid
from decimal import Decimal
from typing import Annotated, Any

from fastapi import APIRouter, Depends, FastAPI, Header, HTTPException, Query, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from sqlalchemy import Connection, Engine, text
from sqlalchemy.exc import InterfaceError, OperationalError
from starlette.exceptions import HTTPException as StarletteHTTPException

from analytics import settings

log = logging.getLogger(__name__)

router = APIRouter(prefix="/api/analytics")

# O símbolo da cotação do dólar entre as cotações: quantos reais vale um dólar.
USD = "USD"

# O máximo de dias que o histórico do patrimônio devolve de uma vez.
MAX_SERIES_DAYS = 400

# O máximo de horas que o histórico da carteira hora a hora devolve (30 dias).
MAX_SERIES_HOURS = 720


def engine(request: Request) -> Engine:
    """O banco do Analytics, ou 503 enquanto o serviço ainda está subindo."""
    runtime = getattr(request.app.state, "runtime", None)
    if runtime is None or not runtime.ready:
        raise HTTPException(503, "o Analytics ainda está iniciando")
    return runtime.engine


Database = Annotated[Engine, Depends(engine)]


def profile(
    x_profile_id: Annotated[
        str | None, Header(description="O perfil (a pessoa). Sem ele, o Principal.")
    ] = None,
) -> str:
    """O perfil da leitura: o do cabeçalho X-Profile-Id, ou o Principal."""
    if not x_profile_id:
        return settings.DEFAULT_PROFILE
    try:
        return str(uuid.UUID(x_profile_id))
    except ValueError as exc:
        raise HTTPException(422, "X-Profile-Id deve ser um UUID") from exc


Profile = Annotated[str, Depends(profile)]

# As contas do perfil :profile. Lançamentos, negócios e a carteira são do
# perfil pela conta.
MY_ACCOUNTS = "SELECT account_id FROM account_view WHERE profile_id = CAST(:profile AS uuid)"


def _rows(conn: Connection, query: str, params: dict[str, Any] | None = None) -> list[dict]:
    return [dict(row) for row in conn.execute(text(query), params or {}).mappings()]


def _money(value: Decimal) -> str:
    return f"{value:.2f}"


def _total(items: list[dict], key: str) -> str:
    """A soma de um campo decimal dos itens, em texto com duas casas."""
    return _money(sum((Decimal(item[key]) for item in items), Decimal(0)))


@router.get("/accounts")
def accounts(db: Database, profile: Profile) -> dict[str, Any]:
    """As contas, com o saldo e a versão já aplicada de cada uma.

    A versão é a mesma `accountVersion` que o Core devolve ao gravar: o resumo
    alcançou uma mudança quando mostra uma versão igual ou maior.
    """
    with db.connect() as conn:
        items = _rows(
            conn,
            """
            SELECT account_id::text AS "accountId", name, institution, type, currency,
                   available::text AS available, reserved::text AS reserved,
                   balance::text AS balance, version AS "accountVersion",
                   updated_at AS "updatedAt"
              FROM account_view
             WHERE profile_id = CAST(:profile AS uuid)
             ORDER BY name, account_id
            """,
            {"profile": profile},
        )
    return {"accounts": items, "total": _total(items, "balance")}


@router.get("/holdings")
def holdings(db: Database, profile: Profile) -> dict[str, Any]:
    """A carteira: quanto há de cada ativo, quanto custou e quanto vale agora.

    O valor de mercado usa a última cotação recebida, e `priceAt` diz de
    quando ela é: com o Collector parado, o preço fica, e a data mostra que
    ele envelheceu. Um ativo que ainda não tem cotação vale o que custou.

    Preço e valor também saem em dólar, pela última cotação do dólar (`usd`).
    Sem ela, os campos em dólar vêm nulos.
    """
    with db.connect() as conn:
        items = _rows(
            conn,
            f"""
            SELECT account_id::text AS "accountId", symbol,
                   trim_scale(quantity)::text AS quantity, invested::text AS invested,
                   trim_scale(avg_cost)::text AS "avgCost",
                   trim_scale(price)::text AS price, price_at AS "priceAt",
                   market_value::text AS "marketValue", result::text AS result,
                   price_usd::text AS "priceUsd", market_value_usd::text AS "marketValueUsd",
                   updated_at AS "updatedAt"
              FROM holding_valued
             WHERE quantity > 0 AND account_id IN ({MY_ACCOUNTS})
             ORDER BY symbol, account_id
            """,
            {"profile": profile},
        )
        usd = _usd(conn)
    return {
        "holdings": items,
        "invested": _total(items, "invested"),
        "marketValue": _total(items, "marketValue"),
        "marketValueUsd": (
            _total(items, "marketValueUsd")
            if usd and all(item["marketValueUsd"] is not None for item in items)
            else None
        ),
        "usd": usd,
    }


@router.get("/holdings/history")
def holdings_history(
    db: Database,
    profile: Profile,
    hours: Annotated[
        int, Query(ge=1, le=MAX_SERIES_HOURS, description="Quantas horas, até a mais recente.")
    ] = 48,
) -> dict[str, Any]:
    """A carteira hora a hora, nas últimas `hours` horas do histórico (ADR-035).

    É o gráfico de uma carteira com menos de dois dias, que no histórico
    diário ainda é um ponto só. A hora sai no fuso do usuário.
    """
    with db.connect() as conn:
        series = _rows(
            conn,
            """
            WITH h AS (SELECT * FROM holding_hourly_for(CAST(:profile AS uuid)))
            SELECT to_char(hour AT TIME ZONE :tz, 'YYYY-MM-DD"T"HH24:MI') AS hour,
                   invested::text AS invested, market_value::text AS "marketValue",
                   market_value_usd::text AS "marketValueUsd"
              FROM h
             WHERE hour > (SELECT max(hour) FROM h) - make_interval(hours => :hours)
             ORDER BY hour
            """,
            {"tz": settings.REPORT_TIMEZONE, "hours": hours, "profile": profile},
        )
    return {"series": series}


def _usd(conn: Connection) -> dict[str, Any] | None:
    """A última cotação do dólar em reais, com a data dela, ou None se ainda não chegou."""
    rows = _rows(
        conn,
        f"""
        SELECT trim_scale(price)::text AS rate, quoted_at AS "quotedAt"
          FROM price_view
         WHERE symbol = '{USD}'
        """,
    )
    return rows[0] if rows else None


@router.get("/prices")
def prices(db: Database) -> dict[str, Any]:
    """A última cotação recebida de cada ativo, com a data dela.

    O preço é em reais, e `priceUsd` é o mesmo preço em dólar. A linha USD é a
    própria cotação do dólar: quantos reais vale um dólar.
    """
    with db.connect() as conn:
        items = _rows(
            conn,
            f"""
            SELECT p.symbol, trim_scale(p.price)::text AS price, p.currency, p.source,
                   p.quoted_at AS "quotedAt",
                   CASE WHEN p.symbol <> '{USD}'
                        THEN round(p.price / nullif(fx.price, 0), 2)::text END AS "priceUsd"
              FROM price_view p
              LEFT JOIN price_view fx ON fx.symbol = '{USD}'
             ORDER BY p.symbol
            """,
        )
    return {"prices": items}


@router.get("/rates")
def rates(
    db: Database,
    index: Annotated[str | None, Query(pattern="^(cdi|ipca)$", description="Só um índice.")] = None,
) -> dict[str, Any]:
    """As taxas mensais dos índices (CDI e IPCA), em porcento, da mais antiga para a mais nova."""
    with db.connect() as conn:
        items = _rows(
            conn,
            """
            SELECT index_name AS index, to_char(month, 'YYYY-MM') AS month,
                   trim_scale(rate)::text AS rate, source
              FROM index_rate_view
             WHERE CAST(:index AS text) IS NULL OR index_name = :index
             ORDER BY index_name, month
            """,
            {"index": index},
        )
    return {"rates": items}


@router.get("/net-worth")
def net_worth(
    db: Database,
    profile: Profile,
    start: Annotated[
        str | None,
        Query(
            alias="from", pattern=r"^\d{4}-\d{2}-\d{2}$", description="Primeiro dia do histórico."
        ),
    ] = None,
) -> dict[str, Any]:
    """O patrimônio agora e o histórico diário dele (só os dias em que algo mudou).

    O histórico segue a data de negócio de cada lançamento (ADR-034).

    O patrimônio é o saldo das contas mais a carteira a valor de mercado.
    `pricesAt` é a cotação mais antiga entre as usadas: é a idade do número.
    A carteira também sai em dólar (`marketValueUsd`), pela cotação em `usd`.
    """
    with db.connect() as conn:
        now = conn.execute(
            text(
                """
                WITH mine AS (SELECT * FROM account_view
                               WHERE profile_id = CAST(:profile AS uuid))
                SELECT (SELECT coalesce(sum(balance), 0) FROM mine) AS cash,
                       (SELECT coalesce(sum(balance), 0) FROM mine WHERE balance < 0) AS debts,
                       coalesce(sum(invested), 0) AS invested,
                       coalesce(sum(market_value), 0) AS market_value,
                       coalesce(sum(market_value_usd), 0) AS market_value_usd,
                       min(price_at) FILTER (WHERE quantity > 0) AS prices_at
                  FROM holding_valued
                 WHERE account_id IN (SELECT account_id FROM mine)
                """
            ),
            {"profile": profile},
        ).one()
        # Com `from`, o primeiro ponto é o próprio dia de início, com o valor
        # que vinha de antes: o período começa onde o patrimônio estava, e um
        # período com um só dia de movimento ainda tem uma linha.
        series = _rows(
            conn,
            """
            WITH net_worth_daily AS (SELECT * FROM net_worth_daily_for(CAST(:profile AS uuid)))
            SELECT day::text AS day, cash::text AS cash, invested::text AS invested,
                   market_value::text AS "marketValue",
                   market_value_usd::text AS "marketValueUsd", total::text AS total
              FROM (SELECT * FROM (SELECT * FROM net_worth_daily
                                    WHERE CAST(:start AS date) IS NULL
                                       OR day >= CAST(:start AS date)
                                   UNION ALL
                                   (SELECT CAST(:start AS date), cash, invested, market_value,
                                           market_value_usd, total
                                      FROM net_worth_daily
                                     WHERE day < CAST(:start AS date)
                                       AND NOT EXISTS (SELECT FROM net_worth_daily
                                                        WHERE day = CAST(:start AS date))
                                     ORDER BY day DESC
                                     LIMIT 1)) period
                     ORDER BY day DESC
                     LIMIT :limit) recent
             ORDER BY day
            """,
            {"start": start, "limit": MAX_SERIES_DAYS, "profile": profile},
        )
        usd = _usd(conn)
    return {
        "cash": _money(now.cash),
        "invested": _money(now.invested),
        "marketValue": _money(now.market_value),
        # Sem a cotação do dólar, não há valor em dólar.
        "marketValueUsd": _money(now.market_value_usd) if usd else None,
        "usd": usd,
        # Ativos menos dívidas é o patrimônio: a conta é feita aqui, uma vez só.
        "assets": _money(now.cash - now.debts + now.market_value),
        "debts": _money(now.debts),
        "total": _money(now.cash + now.market_value),
        "pricesAt": now.prices_at,
        "series": series,
    }


@router.get("/spending")
def spending(
    db: Database,
    profile: Profile,
    month: Annotated[
        str, Query(pattern=r"^\d{4}-(0[1-9]|1[0-2])$", description="O mês, como 2026-11.")
    ],
) -> dict[str, Any]:
    """Receitas e gastos do mês, por categoria, do maior para o menor."""
    with db.connect() as conn:
        items = _rows(
            conn,
            f"""
            SELECT kind, category, sum(total)::text AS total, sum(entries)::integer AS entries
              FROM spending_monthly
             WHERE month = CAST(:month AS date) AND account_id IN ({MY_ACCOUNTS})
             GROUP BY kind, category
             ORDER BY sum(total) DESC, category
            """,
            {"month": month + "-01", "profile": profile},
        )

    groups: dict[str, list[dict]] = {"expense": [], "income": []}
    for item in items:
        groups[item.pop("kind")].append(item)
    return {
        "month": month,
        "expenses": groups["expense"],
        "income": groups["income"],
        "totalExpenses": _total(groups["expense"], "total"),
        "totalIncome": _total(groups["income"], "total"),
    }


@router.get("/spending/history")
def spending_history(
    db: Database,
    profile: Profile,
    months: Annotated[int, Query(ge=1, le=24, description="Quantos meses, até o atual.")] = 6,
) -> dict[str, Any]:
    """Receitas e gastos de cada mês, do mais antigo ao atual, para o gráfico.

    Um mês sem lançamento aparece com zero: o gráfico não pula meses.
    """
    with db.connect() as conn:
        items = _rows(
            conn,
            f"""
            WITH bounds AS (
                SELECT date_trunc('month', (now() AT TIME ZONE :tz))::date AS current
            ),
            months AS (
                SELECT (b.current - make_interval(months => n))::date AS month
                  FROM bounds b, generate_series(0, :months - 1) AS n
            )
            SELECT to_char(m.month, 'YYYY-MM') AS month,
                   coalesce(sum(s.total) FILTER (WHERE s.kind = 'income'), 0)::numeric(20, 2)::text
                       AS income,
                   coalesce(sum(s.total) FILTER (WHERE s.kind = 'expense'), 0)::numeric(20, 2)::text
                       AS expenses
              FROM months m
              LEFT JOIN spending_monthly s
                     ON s.month = m.month AND s.account_id IN ({MY_ACCOUNTS})
             GROUP BY m.month
             ORDER BY m.month
            """,
            {"tz": settings.REPORT_TIMEZONE, "months": months, "profile": profile},
        )
    return {"months": items}


def install(app: FastAPI) -> None:
    """Registra as rotas de leitura e o formato de erro da API: {"error": "..."},
    o mesmo do Core."""
    # As rotas de planejamento usam o que este módulo define: entram aqui.
    from analytics import planning_api, strategy_api

    app.include_router(router)
    app.include_router(planning_api.router)
    app.include_router(strategy_api.router)

    @app.exception_handler(StarletteHTTPException)
    async def http_error(_: Request, exc: StarletteHTTPException) -> JSONResponse:
        return JSONResponse({"error": str(exc.detail)}, status_code=exc.status_code)

    @app.exception_handler(RequestValidationError)
    async def invalid_request(_: Request, exc: RequestValidationError) -> JSONResponse:
        first = exc.errors()[0]
        where = ".".join(str(part) for part in first["loc"][1:]) or "requisição"
        return JSONResponse({"error": f"{where}: {first['msg']}"}, status_code=422)

    @app.exception_handler(OperationalError)
    @app.exception_handler(InterfaceError)
    async def database_down(request: Request, exc: Exception) -> JSONResponse:
        """O banco caiu: é passageiro, e a resposta diz isso, em vez de um 500."""
        log.warning("leitura: o banco não respondeu em %s: %s", request.url.path, exc)
        return JSONResponse({"error": "o banco dos resumos não respondeu"}, status_code=503)
