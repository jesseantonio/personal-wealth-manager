"""Projeção das ordens: negócios (trade_view) e carteira (holding_view).

Cada negócio guarda quanto mexeu no valor investido (invested_delta). É o que
permite desfazer o negócio depois, se a execução for estornada, sem recalcular
nada.

Os valores vão para o banco como texto e viram numeric lá, sem passar por
ponto flutuante. Tudo roda na transação da inbox: a mesma mensagem entregue
de novo nem chega aqui.
"""

import logging

from sqlalchemy import Connection, text

from analytics import settings
from analytics.contracts.order_executed_v1 import OrderExecutedV1, Side
from analytics.contracts.order_reversed_v1 import OrderReversedV1
from analytics.messaging.envelope import Envelope

log = logging.getLogger(__name__)


class OutOfOrderError(Exception):
    """O evento chegou antes de outro do qual depende.

    O NATS não garante a ordem entre consumidores. O erro devolve a mensagem,
    e na nova tentativa o evento que faltava já chegou.
    """


_TRADE_COLUMNS = """
    INSERT INTO trade_view (order_id, account_id, symbol, side, quantity, price, amount, fee,
                            executed_at, executed_on, invested_delta)
"""

# O dia do negócio e o do estorno, no fuso do usuário: é por eles que o
# histórico diário do patrimônio soma o que estava investido em cada dia.
_EXECUTED_ON = settings.local_day("executed_at")
_REVERSED_ON = settings.local_day("reversed_at")

# Compra: o valor investido sobe o que saiu do saldo, o valor executado mais a taxa.
_INSERT_BUY = text(
    _TRADE_COLUMNS
    + f"""
    VALUES (:order_id, :account_id, :symbol, 'buy', CAST(:quantity AS numeric),
            CAST(:price AS numeric), CAST(:amount AS numeric), CAST(:fee AS numeric),
            :executed_at, {_EXECUTED_ON}, CAST(:amount AS numeric) + CAST(:fee AS numeric))
    ON CONFLICT (order_id) DO NOTHING
    """
)

# Venda: o valor investido desce na proporção da quantidade vendida (o custo
# médio não muda). Vender tudo zera o investido, sem sobra de arredondamento.
# Sem a quantidade na carteira, nada é inserido.
_INSERT_SELL = text(
    _TRADE_COLUMNS
    + f"""
    SELECT :order_id, :account_id, :symbol, 'sell', CAST(:quantity AS numeric),
           CAST(:price AS numeric), CAST(:amount AS numeric), CAST(:fee AS numeric),
           :executed_at, {_EXECUTED_ON},
           -CASE WHEN h.quantity = CAST(:quantity AS numeric) THEN h.invested
                 ELSE round(h.invested * CAST(:quantity AS numeric) / h.quantity, 2)
            END
      FROM holding_view h
     WHERE h.account_id = :account_id AND h.symbol = :symbol
       AND h.quantity >= CAST(:quantity AS numeric)
    ON CONFLICT (order_id) DO NOTHING
    """
)

_TRADE_EXISTS = text("SELECT EXISTS (SELECT 1 FROM trade_view WHERE order_id = :order_id)")

# Aplica o negócio na carteira. O custo médio não aparece aqui: é uma coluna
# calculada pelo banco (invested / quantity).
_APPLY_TO_HOLDING = text(
    """
    INSERT INTO holding_view AS h (account_id, symbol, quantity, invested)
    SELECT t.account_id, t.symbol,
           CASE t.side WHEN 'buy' THEN t.quantity ELSE -t.quantity END, t.invested_delta
      FROM trade_view t
     WHERE t.order_id = :order_id
    ON CONFLICT (account_id, symbol) DO UPDATE
       SET quantity   = h.quantity + EXCLUDED.quantity,
           invested   = h.invested + EXCLUDED.invested,
           updated_at = now()
    """
)

_MARK_REVERSED = text(
    f"""
    UPDATE trade_view
       SET reversed_at = :reversed_at, reversed_on = {_REVERSED_ON},
           reversal_result = CAST(:result AS numeric)
     WHERE order_id = :order_id AND reversed_at IS NULL
    """
)

# Desfaz o negócio na carteira: o contrário de _APPLY_TO_HOLDING.
_UNDO_IN_HOLDING = text(
    """
    UPDATE holding_view h
       SET quantity   = h.quantity - CASE t.side WHEN 'buy' THEN t.quantity ELSE -t.quantity END,
           invested   = h.invested - t.invested_delta,
           updated_at = now()
      FROM trade_view t
     WHERE t.order_id = :order_id
       AND h.account_id = t.account_id AND h.symbol = t.symbol
    """
)


def on_order_executed(conn: Connection, envelope: Envelope) -> None:
    """Registra o negócio e aplica a compra ou a venda na carteira."""
    order = OrderExecutedV1.model_validate(envelope.payload)
    extra = envelope.log_extra() | {"orderId": str(order.order_id)}
    params = {
        "order_id": order.order_id,
        "account_id": order.account_id,
        "symbol": order.symbol,
        "quantity": order.quantity,
        "price": order.price,
        "amount": order.amount,
        "fee": order.fee,
        "executed_at": order.executed_at,
        "tz": settings.REPORT_TIMEZONE,
    }

    insert = _INSERT_BUY if order.side is Side.buy else _INSERT_SELL
    if conn.execute(insert, params).rowcount == 0:
        if conn.execute(_TRADE_EXISTS, params).scalar_one():
            log.warning("negócio já registrado; evento repetido ignorado", extra=extra)
            return
        # Só acontece na venda: a compra que criou a posição ainda não chegou.
        raise OutOfOrderError(
            f"venda de {order.quantity} {order.symbol} sem essa quantidade na carteira"
        )
    conn.execute(_APPLY_TO_HOLDING, params)
    log.info(
        "carteira atualizada: %s de %s %s",
        "compra" if order.side is Side.buy else "venda",
        order.quantity,
        order.symbol,
        extra=extra,
    )


def on_order_reversed(conn: Connection, envelope: Envelope) -> None:
    """Desfaz na carteira um negócio que foi estornado na corretora.

    Acontece quando a execução chega depois que o Core já compensou a ordem
    (cenário F7). O order.executed atrasado entrou na carteira; o estorno o
    tira de lá, e a carteira volta a bater com a posição do Core.
    """
    reversal = OrderReversedV1.model_validate(envelope.payload)
    extra = envelope.log_extra() | {"orderId": str(reversal.order_id)}
    params = {
        "order_id": reversal.order_id,
        "reversed_at": reversal.reversed_at,
        "result": reversal.result,
        "tz": settings.REPORT_TIMEZONE,
    }

    if conn.execute(_MARK_REVERSED, params).rowcount == 0:
        if conn.execute(_TRADE_EXISTS, params).scalar_one():
            log.warning("negócio já estornado; evento repetido ignorado", extra=extra)
            return
        raise OutOfOrderError(f"estorno da ordem {reversal.order_id} antes da execução")
    conn.execute(_UNDO_IN_HOLDING, params)
    log.info(
        "carteira atualizada: estorno de %s %s (resultado R$ %s)",
        reversal.quantity,
        reversal.symbol,
        reversal.result,
        extra=extra,
    )
