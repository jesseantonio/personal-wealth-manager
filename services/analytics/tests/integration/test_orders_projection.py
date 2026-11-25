"""A projeção das ordens (compra, venda e estorno), contra o Postgres real."""

from datetime import UTC, datetime
from decimal import Decimal
from uuid import UUID, uuid7

import pytest
from sqlalchemy import Engine, text

from analytics.messaging.envelope import Envelope
from analytics.projections import orders
from tests.integration.conftest import apply

pytestmark = pytest.mark.integration

# A mesma conta corrente dos testes das contas: o negócio é do perfil dela.
ACCOUNT = UUID("0193a1c4-0000-7000-8000-0000000000c1")


def envelope(msg_type: str, order_id: UUID, payload: dict) -> Envelope:
    return Envelope(
        message_id=uuid7(),
        correlation_id=str(order_id),
        type=msg_type,
        version=1,
        occurred_at=datetime.now(UTC),
        payload={"orderId": str(order_id), "accountId": str(ACCOUNT), "symbol": "BTC"} | payload,
        subject="evt." + msg_type,
    )


def executed(
    order_id: UUID,
    quantity: str,
    price: str,
    amount: str,
    fee: str,
    side: str = "buy",
    symbol: str = "BTC",
) -> Envelope:
    return envelope(
        "order.executed",
        order_id,
        {
            "symbol": symbol,
            "side": side,
            "quantity": quantity,
            "price": price,
            "amount": amount,
            "fee": fee,
            "exchangeOrderId": "ex-1",
            "executedAt": "2026-11-15T12:00:00Z",
        },
    )


def reversed_(order_id: UUID, quantity: str, result: str, side: str = "buy") -> Envelope:
    return envelope(
        "order.reversed",
        order_id,
        {
            "side": side,
            "quantity": quantity,
            "originalPrice": "100000.00",
            "reversalPrice": "99000.00",
            "result": result,
            "fee": "0.10",
            "exchangeOrderId": "ex-2",
            "reversedAt": "2026-11-15T12:01:00Z",
        },
    )


def holding(engine: Engine) -> tuple[Decimal, Decimal, Decimal | None]:
    with engine.connect() as conn:
        return tuple(
            conn.execute(
                text("SELECT quantity, invested, avg_cost FROM holding_view WHERE symbol = 'BTC'")
            ).one()
        )


def trades(engine: Engine) -> int:
    with engine.connect() as conn:
        return conn.execute(text("SELECT count(*) FROM trade_view")).scalar_one()


def test_buys_add_up_in_the_holding(engine: Engine):
    assert apply(engine, executed(uuid7(), "0.00100000", "100000.00", "100.00", "0.10"))
    assert apply(engine, executed(uuid7(), "0.00300000", "200000.00", "600.00", "0.60"))

    quantity, invested, avg_cost = holding(engine)
    assert quantity == Decimal("0.004")
    assert invested == Decimal("700.70")
    assert avg_cost == Decimal("175175")
    assert trades(engine) == 2


def test_same_message_twice_has_one_effect(engine: Engine):
    env = executed(uuid7(), "0.00100000", "100000.00", "100.00", "0.10")
    assert apply(engine, env)
    assert not apply(engine, env)

    assert holding(engine)[0] == Decimal("0.001")


def test_same_order_in_another_message_has_one_effect(engine: Engine):
    """Segunda proteção: mesmo com outro messageId, a ordem só conta uma vez."""
    order_id = uuid7()
    assert apply(engine, executed(order_id, "0.00100000", "100000.00", "100.00", "0.10"))
    assert apply(engine, executed(order_id, "0.00100000", "100000.00", "100.00", "0.10"))

    assert holding(engine)[0] == Decimal("0.001")
    assert trades(engine) == 1


def test_sell_takes_quantity_and_cost_out_in_proportion(engine: Engine):
    """Vender um quarto tira um quarto do investido. O custo médio não muda."""
    assert apply(engine, executed(uuid7(), "0.00400000", "100000.00", "400.00", "0.40"))
    assert apply(engine, executed(uuid7(), "0.00100000", "150000.00", "150.00", "0.15", "sell"))

    quantity, invested, avg_cost = holding(engine)
    assert quantity == Decimal("0.003")
    assert invested == Decimal("300.30")
    assert avg_cost == Decimal("100100")


def test_selling_everything_leaves_nothing_invested(engine: Engine):
    assert apply(engine, executed(uuid7(), "0.00300000", "100000.00", "300.00", "0.31"))
    assert apply(engine, executed(uuid7(), "0.00100000", "100000.00", "100.00", "0.10", "sell"))
    assert apply(engine, executed(uuid7(), "0.00200000", "100000.00", "200.00", "0.20", "sell"))

    quantity, invested, avg_cost = holding(engine)
    assert quantity == 0
    assert invested == 0, "sem sobra de arredondamento"
    assert avg_cost is None


def test_sell_before_the_buy_is_retried_later(engine: Engine):
    """O evento da venda chegou antes do da compra: erro, para tentar de novo."""
    sell = executed(uuid7(), "0.00100000", "100000.00", "100.00", "0.10", "sell")
    with pytest.raises(orders.OutOfOrderError):
        apply(engine, sell)
    assert trades(engine) == 0, "a transação foi desfeita"

    assert apply(engine, executed(uuid7(), "0.00100000", "100000.00", "100.00", "0.10"))
    assert apply(engine, sell)
    assert holding(engine)[0] == 0


def test_reversal_takes_a_late_buy_out_of_the_holding(engine: Engine):
    """F7: a compra atrasada entrou na carteira; o estorno a tira de lá."""
    kept, late = uuid7(), uuid7()
    assert apply(engine, executed(kept, "0.00100000", "100000.00", "100.00", "0.10"))
    assert apply(engine, executed(late, "0.00200000", "100000.00", "200.00", "0.20"))
    assert apply(engine, reversed_(late, "0.00200000", "-2.40"))

    quantity, invested, _ = holding(engine)
    assert quantity == Decimal("0.001")
    assert invested == Decimal("100.10")
    with engine.connect() as conn:
        result = conn.execute(
            text("SELECT reversal_result FROM trade_view WHERE order_id = :id"), {"id": late}
        ).scalar_one()
    assert result == Decimal("-2.40")


def test_reversal_puts_a_late_sell_back(engine: Engine):
    late = uuid7()
    assert apply(engine, executed(uuid7(), "0.00400000", "100000.00", "400.00", "0.40"))
    assert apply(engine, executed(late, "0.00100000", "100000.00", "100.00", "0.10", "sell"))
    assert apply(engine, reversed_(late, "0.00100000", "-0.30", "sell"))

    quantity, invested, _ = holding(engine)
    assert quantity == Decimal("0.004")
    assert invested == Decimal("400.40")


def test_reversal_twice_has_one_effect(engine: Engine):
    late = uuid7()
    assert apply(engine, executed(late, "0.00200000", "100000.00", "200.00", "0.20"))
    assert apply(engine, reversed_(late, "0.00200000", "-2.40"))
    assert apply(engine, reversed_(late, "0.00200000", "-2.40"))

    assert holding(engine)[0] == 0


def test_reversal_before_the_execution_is_retried_later(engine: Engine):
    late = uuid7()
    with pytest.raises(orders.OutOfOrderError):
        apply(engine, reversed_(late, "0.00200000", "-2.40"))

    assert apply(engine, executed(late, "0.00200000", "100000.00", "200.00", "0.20"))
    assert apply(engine, reversed_(late, "0.00200000", "-2.40"))
    assert holding(engine)[0] == 0
