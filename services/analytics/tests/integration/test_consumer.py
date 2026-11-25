import asyncio
from collections.abc import Awaitable, Callable
from uuid import uuid4

import nats
import pytest
from sqlalchemy import Connection, Engine, text

from analytics.messaging import consumer as messaging
from analytics.messaging.connection import connect
from analytics.messaging.envelope import Envelope

from .conftest import SampleMessage, cleanup

pytestmark = pytest.mark.integration


def effects(engine: Engine) -> int:
    with engine.connect() as conn:
        return conn.execute(text("SELECT count(*) FROM effect")).scalar_one()


def apply_effect(conn: Connection, envelope: Envelope) -> None:
    conn.execute(text("INSERT INTO effect (message_id) VALUES (:id)"), {"id": envelope.message_id})


async def eventually(check: Callable[[], bool], timeout: float = 10.0) -> None:
    deadline = asyncio.get_running_loop().time() + timeout
    while not check():
        if asyncio.get_running_loop().time() > deadline:
            raise AssertionError("a condição não foi atingida a tempo")
        await asyncio.sleep(0.02)


def run_consumer(
    nats_url: str,
    message: SampleMessage,
    cfg: messaging.ConsumerConfig,
    handler: messaging.Handler,
    scenario: Callable[[nats.NATS], Awaitable[None]],
) -> None:
    """Sobe o consumidor, roda o cenário e encerra tudo."""

    async def main() -> None:
        nc = await connect(nats_url, "analytics-test")
        stop = asyncio.Event()
        task = asyncio.create_task(messaging.consume(nc, cfg, handler, stop))
        try:
            await scenario(nc)
        finally:
            stop.set()
            await task
            await cleanup(nc, message, cfg)
            await nc.close()

    asyncio.run(main())


def test_same_message_delivered_five_times_has_one_effect(engine, nats_url, test_message):
    """F3: a inbox barra a repetição."""
    deliveries = []
    inner = messaging.inbox_handler(engine, test_message.registry, apply_effect)

    def handler(delivery: messaging.Delivery) -> None:
        try:
            inner(delivery)
        finally:
            deliveries.append(delivery.sequence)

    async def scenario(nc: nats.NATS) -> None:
        raw = test_message.envelope(str(uuid4()))
        for _ in range(5):
            await nc.jetstream().publish(test_message.subject, raw)
        await eventually(lambda: len(deliveries) == 5)

    run_consumer(nats_url, test_message, test_message.consumer(), handler, scenario)

    assert effects(engine) == 1


def test_failed_handler_is_rolled_back_and_redelivered(engine, nats_url, test_message):
    attempts = []

    def flaky(conn: Connection, envelope: Envelope) -> None:
        apply_effect(conn, envelope)
        attempts.append(1)
        if len(attempts) == 1:
            raise RuntimeError("falha na primeira tentativa, depois de gravar")

    async def scenario(nc: nats.NATS) -> None:
        await nc.jetstream().publish(test_message.subject, test_message.envelope(str(uuid4())))
        await eventually(lambda: effects(engine) == 1 and len(attempts) == 2)

    handler = messaging.inbox_handler(engine, test_message.registry, flaky)
    run_consumer(nats_url, test_message, test_message.consumer(), handler, scenario)

    assert len(attempts) == 2
    assert effects(engine) == 1


def test_invalid_payload_goes_to_dlq(engine, nats_url, test_message):
    """F4: payload fora do schema é tentado, vai para a DLQ, e o resto segue."""
    cfg = test_message.consumer()
    dead = []

    async def scenario(nc: nats.NATS) -> None:
        js = nc.jetstream()
        await js.publish(test_message.subject, test_message.envelope(str(uuid4()), {"n": "um"}))
        await js.publish(test_message.subject, test_message.envelope(str(uuid4())))

        dlq = await js.subscribe(messaging.dlq_subject(test_message.subject), stream="DLQ")
        dead.append(await dlq.next_msg(timeout=10))
        await eventually(lambda: effects(engine) == 1)

    handler = messaging.inbox_handler(engine, test_message.registry, apply_effect)
    run_consumer(nats_url, test_message, cfg, handler, scenario)

    headers = dead[0].headers
    assert headers[messaging.HEADER_DLQ_ATTEMPTS] == "5"
    assert headers[messaging.HEADER_DLQ_CONSUMER] == cfg.name
    assert "payload" in headers[messaging.HEADER_DLQ_REASON]
    assert effects(engine) == 1
