"""Projeção da estratégia DCA (ADR-037): o histórico diário de cada ativo e os
sinais dos planos.

O market.history.updated leva o histórico inteiro do ativo: fica o de último
dia (through) mais recente, e um evento mais velho, chegando depois, não
muda nada. O strategy.signal.raised e o strategy.signal.decided são fatos que
não mudam: cada um entra uma vez, numa tabela própria, e a leitura junta os
dois, chegue um antes do outro ou não.
"""

import logging

from sqlalchemy import Connection, text

from analytics.contracts.market_history_updated_v1 import MarketHistoryUpdatedV1
from analytics.contracts.strategy_signal_decided_v1 import StrategySignalDecidedV1
from analytics.contracts.strategy_signal_raised_v1 import StrategySignalRaisedV1
from analytics.messaging.envelope import Envelope

log = logging.getLogger(__name__)

# A mesma instrução decide e marca: só um histórico até um dia igual ou mais
# novo que o aplicado passa daqui.
_CLAIM = text(
    """
    INSERT INTO price_history_meta AS m (symbol, source, first_day, through)
    VALUES (:symbol, :source, CAST(:first_day AS date), CAST(:through AS date))
    ON CONFLICT (symbol) DO UPDATE
       SET source = EXCLUDED.source, first_day = EXCLUDED.first_day,
           through = EXCLUDED.through, applied_at = now()
     WHERE m.through <= EXCLUDED.through
    """
)

_REPLACE = text(
    """
    WITH incoming AS (
        SELECT CAST(d AS date) AS day, CAST(c AS numeric) AS close
          FROM unnest(CAST(:days AS text[]), CAST(:closes AS text[])) AS t(d, c)
    ),
    removed AS (
        DELETE FROM price_history_view h
         WHERE h.symbol = :symbol AND h.day NOT IN (SELECT day FROM incoming)
    )
    INSERT INTO price_history_view AS h (symbol, day, close)
    SELECT :symbol, day, close FROM incoming
    ON CONFLICT (symbol, day) DO UPDATE SET close = EXCLUDED.close
     WHERE h.close <> EXCLUDED.close
    """
)

_SIGNAL = text(
    """
    INSERT INTO signal_view
           (signal_id, plan_id, account_id, symbol, amount, due_on, mode, status, order_id,
            raised_at)
    VALUES (:signal_id, :plan_id, :account_id, :symbol, CAST(:amount AS numeric),
            CAST(:due_on AS date), :mode, :status, :order_id, :raised_at)
    ON CONFLICT (signal_id) DO NOTHING
    """
)


_DECISION = text(
    """
    INSERT INTO signal_decision_view (signal_id, status, order_id, decided_at)
    VALUES (:signal_id, :status, :order_id, :decided_at)
    ON CONFLICT (signal_id) DO NOTHING
    """
)


def on_history_updated(conn: Connection, envelope: Envelope) -> None:
    """Troca o histórico do ativo pelo do evento, se ele for o mais novo."""
    state = MarketHistoryUpdatedV1.model_validate(envelope.payload)
    extra = envelope.log_extra() | {"symbol": state.symbol}
    claimed = conn.execute(
        _CLAIM,
        {
            "symbol": state.symbol,
            "source": state.source,
            "first_day": state.closes[0].day,
            "through": state.through,
        },
    ).rowcount
    if not claimed:
        log.info("histórico: o de %s chegou depois de um mais novo", state.through, extra=extra)
        return
    conn.execute(
        _REPLACE,
        {
            "symbol": state.symbol,
            "days": [c.day for c in state.closes],
            "closes": [c.close for c in state.closes],
        },
    )
    log.info(
        "histórico de %s: %s dias, até %s (%s)",
        state.symbol,
        len(state.closes),
        state.through,
        state.source,
        extra=extra,
    )


def on_signal_raised(conn: Connection, envelope: Envelope) -> None:
    """Guarda o sinal do plano DCA."""
    s = StrategySignalRaisedV1.model_validate(envelope.payload)
    conn.execute(
        _SIGNAL,
        {
            "signal_id": s.signal_id,
            "plan_id": s.plan_id,
            "account_id": s.account_id,
            "symbol": s.symbol,
            "amount": s.amount,
            "due_on": s.due_on,
            "mode": s.mode.value,
            "status": s.status.value,
            "order_id": None,
            "raised_at": s.raised_at,
        },
    )
    log.info(
        "sinal DCA: %s de R$ %s em %s (%s)",
        s.symbol,
        s.amount,
        s.due_on,
        s.status.value,
        extra=envelope.log_extra(),
    )


def on_signal_decided(conn: Connection, envelope: Envelope) -> None:
    """Guarda a decisão da pessoa sobre o sinal: a compra aprovada (com a
    ordem) ou dispensada."""
    d = StrategySignalDecidedV1.model_validate(envelope.payload)
    conn.execute(
        _DECISION,
        {
            "signal_id": d.signal_id,
            "status": d.status.value,
            "order_id": d.order_id,
            "decided_at": d.decided_at,
        },
    )
    log.info(
        "sinal DCA decidido: %s de R$ %s, %s",
        d.symbol,
        d.amount,
        d.status.value,
        extra=envelope.log_extra() | {"orderId": str(d.order_id) if d.order_id else None},
    )
