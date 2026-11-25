import json

import pytest

from analytics.contracts.order_executed_v1 import OrderExecutedV1, Side
from analytics.messaging.envelope import InvalidMessageError, Registry, UnknownTypeError

registry = Registry()

PAYLOAD = {
    "orderId": "0193a1c4-71aa-7c41-9f0a-3b5d2e8c1f77",
    "accountId": "0193a1c4-0000-7000-8000-000000000001",
    "symbol": "BTC",
    "side": "buy",
    "quantity": "0.00016331",
    "price": "612340.00",
    "amount": "100.00",
    "fee": "0.10",
    "exchangeOrderId": "ex-1",
    "executedAt": "2026-11-13T12:00:01Z",
}


def message(**overrides) -> bytes:
    doc = {
        "messageId": "0193a1c4-7e2b-7c41-9f0a-3b5d2e8c1f77",
        "correlationId": "0193a1c4-71aa-7c41-9f0a-3b5d2e8c1f77",
        "type": "order.executed",
        "version": 1,
        "occurredAt": "2026-11-13T12:00:01Z",
        "payload": PAYLOAD,
    }
    doc.update(overrides)
    return json.dumps(doc).encode()


def test_parse_valid_message():
    envelope = registry.parse(message())

    assert envelope.type == "order.executed"
    assert envelope.subject == "evt.order.executed"
    assert str(envelope.message_id) == "0193a1c4-7e2b-7c41-9f0a-3b5d2e8c1f77"
    assert envelope.occurred_at.tzinfo is not None

    payload = OrderExecutedV1.model_validate(envelope.payload)
    assert payload.side is Side.buy
    assert payload.amount == "100.00"


@pytest.mark.parametrize(
    "broken",
    [
        b"{not json",
        message(messageId="abc"),
        message(occurredAt="ontem"),
        message(extra=1),
        message(payload={**PAYLOAD, "amount": 100}),
        message(payload={**PAYLOAD, "side": "hold"}),
        message(payload={k: v for k, v in PAYLOAD.items() if k != "price"}),
    ],
)
def test_parse_rejects_invalid_messages(broken):
    with pytest.raises(InvalidMessageError):
        registry.parse(broken)


@pytest.mark.parametrize("overrides", [{"type": "order.teleported"}, {"version": 99}])
def test_parse_rejects_unknown_type_and_version(overrides):
    with pytest.raises(UnknownTypeError):
        registry.parse(message(**overrides))


def test_subjects_follow_the_kind():
    assert registry.subject("order.execution.requested") == "cmd.order.execution.requested"
    assert registry.subject("order.reversed") == "evt.order.reversed"
    with pytest.raises(UnknownTypeError):
        registry.subject("order.teleported")


def test_each_version_has_its_own_subject():
    """A v2 sai num assunto próprio (ADR-038), como em libs/go/envelope."""
    registry = Registry()
    assert registry.subject("order.executed") == "evt.order.executed"
    assert registry.subject("order.executed", 2) == "evt.order.executed.v2"
    with pytest.raises(UnknownTypeError):
        registry.subject("order.executed", 9)
