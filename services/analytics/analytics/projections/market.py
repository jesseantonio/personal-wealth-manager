"""Projeção do mercado: a cotação de cada ativo e as taxas dos índices.

Como o balance.updated, o market.price.updated leva o estado, e não a
diferença: fica a cotação de quotedAt mais recente. Uma cotação que chega
atrasada, ou duas vezes, não muda nada.
"""

import logging

from sqlalchemy import Connection, text

from analytics import settings
from analytics.contracts.market_price_updated_v1 import MarketPriceUpdatedV1
from analytics.contracts.market_rate_updated_v1 import MarketRateUpdatedV1
from analytics.messaging.envelope import Envelope

log = logging.getLogger(__name__)

_UPSERT_PRICE = text(
    """
    INSERT INTO price_view AS p (symbol, price, currency, source, quoted_at)
    VALUES (:symbol, CAST(:price AS numeric), :currency, :source, :quoted_at)
    ON CONFLICT (symbol) DO UPDATE
       SET price = EXCLUDED.price, currency = EXCLUDED.currency, source = EXCLUDED.source,
           quoted_at = EXCLUDED.quoted_at
     WHERE p.quoted_at < EXCLUDED.quoted_at
    """
)

# O fechamento do dia é a cotação mais recente entre as daquele dia.
_UPSERT_DAILY = text(
    f"""
    INSERT INTO price_daily_view AS d (symbol, day, close, quoted_at)
    VALUES (:symbol, {settings.local_day("quoted_at")}, CAST(:price AS numeric), :quoted_at)
    ON CONFLICT (symbol, day) DO UPDATE
       SET close = EXCLUDED.close, quoted_at = EXCLUDED.quoted_at
     WHERE d.quoted_at < EXCLUDED.quoted_at
    """
)

# O fechamento da hora, pela mesma regra (ADR-035). A hora cheia é truncada em
# UTC: num fuso de horas inteiras, é a mesma hora cheia do usuário.
_UPSERT_HOURLY = text(
    """
    INSERT INTO price_hourly_view AS h (symbol, hour, close, quoted_at)
    VALUES (:symbol, date_trunc('hour', CAST(:quoted_at AS timestamptz), 'UTC'),
            CAST(:price AS numeric), :quoted_at)
    ON CONFLICT (symbol, hour) DO UPDATE
       SET close = EXCLUDED.close, quoted_at = EXCLUDED.quoted_at
     WHERE h.quoted_at < EXCLUDED.quoted_at
    """
)

# Uma taxa informada de novo corrige o valor do mês, se a coleta for mais nova.
_UPSERT_RATE = text(
    """
    INSERT INTO index_rate_view AS r (index_name, month, rate, source, collected_at)
    VALUES (:index_name, CAST(:month AS date), CAST(:rate AS numeric), :source, :collected_at)
    ON CONFLICT (index_name, month) DO UPDATE
       SET rate = EXCLUDED.rate, source = EXCLUDED.source, collected_at = EXCLUDED.collected_at
     WHERE r.collected_at < EXCLUDED.collected_at
    """
)


def on_price_updated(conn: Connection, envelope: Envelope) -> None:
    """Guarda a cotação, se ela for mais recente que a já guardada."""
    quote = MarketPriceUpdatedV1.model_validate(envelope.payload)
    params = {
        "symbol": quote.symbol,
        "price": quote.price,
        "currency": quote.currency,
        "source": quote.source,
        "quoted_at": quote.quoted_at,
        "tz": settings.REPORT_TIMEZONE,
    }
    # O dia é conferido sempre: uma cotação atrasada ainda pode ser o
    # fechamento de um dia anterior.
    conn.execute(_UPSERT_DAILY, params)
    conn.execute(_UPSERT_HOURLY, params)
    if conn.execute(_UPSERT_PRICE, params).rowcount == 0:
        log.info(
            "cotação de %s chegou depois de uma mais nova; mantida a atual",
            quote.symbol,
            extra=envelope.log_extra(),
        )


def on_rate_updated(conn: Connection, envelope: Envelope) -> None:
    """Guarda a taxa do índice no mês."""
    rate = MarketRateUpdatedV1.model_validate(envelope.payload)
    applied = conn.execute(
        _UPSERT_RATE,
        {
            "index_name": rate.index.value,
            "month": rate.month + "-01",
            "rate": rate.rate,
            "source": rate.source.value,
            "collected_at": rate.collected_at,
        },
    ).rowcount
    if applied == 0:
        log.info(
            "taxa de %s de %s chegou depois de uma coleta mais nova; mantida a atual",
            rate.index.value,
            rate.month,
            extra=envelope.log_extra(),
        )
        return
    log.info(
        "taxa atualizada: %s de %s = %s%%",
        rate.index.value,
        rate.month,
        rate.rate,
        extra=envelope.log_extra(),
    )
