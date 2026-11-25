"""Quedas de dependência: o Analytics segura as mensagens e volta sozinho."""

import asyncio
import os
import subprocess
from uuid import uuid4

import nats
import pytest
from sqlalchemy import Engine, text

from analytics.messaging import consumer as messaging

from .conftest import HINT
from .test_consumer import apply_effect, effects, eventually, run_consumer

pytestmark = pytest.mark.integration


def container(variable: str) -> str:
    name = os.environ.get(variable)
    if not name:
        pytest.skip(f"defina {variable} para rodar o teste de queda{HINT}")
    return name


def docker(*args: str) -> None:
    subprocess.run(["docker", *args], check=True, capture_output=True, timeout=60)


def effects_or_none(engine: Engine) -> int | None:
    """Como `effects`, mas devolve None enquanto o banco está fora."""
    try:
        return effects(engine)
    except Exception:
        return None


def dlq_count(nats_url: str, subject: str) -> int:
    async def main() -> int:
        nc = await nats.connect(nats_url)
        try:
            info = await nc.jetstream().stream_info("DLQ", subjects_filter=subject)
            return (info.state.subjects or {}).get(subject, 0)
        finally:
            await nc.close()

    return asyncio.run(main())


def test_transient_failure_holds_the_message_without_spending_attempts(
    engine, nats_url, test_message
):
    """Erro de infraestrutura: o handler é chamado de novo, sem gastar tentativas."""
    outages = 8  # mais que max_attempts: se gastasse tentativas, iria para a DLQ
    attempts = []

    def handler(delivery: messaging.Delivery) -> None:
        attempts.append(delivery.attempt)
        if len(attempts) <= outages:
            raise messaging.TransientError("banco fora do ar")

    async def scenario(nc: nats.NATS) -> None:
        await nc.jetstream().publish(test_message.subject, test_message.envelope(str(uuid4())))
        await eventually(lambda: len(attempts) == outages + 1)
        await asyncio.sleep(0.3)

    run_consumer(nats_url, test_message, test_message.consumer(), handler, scenario)

    assert attempts == [1] * (outages + 1)


def test_consumer_survives_broker_outage(engine, nats_url, test_message):
    """R6 e F6: o broker cai e volta; o consumidor continua, sem reinício."""
    name = container("PWM_TEST_NATS_CONTAINER")

    async def scenario(nc: nats.NATS) -> None:
        js = nc.jetstream()
        await js.publish(test_message.subject, test_message.envelope(str(uuid4())))
        await eventually(lambda: effects(engine) == 1)

        await asyncio.to_thread(docker, "stop", name)
        try:
            await asyncio.sleep(3)
        finally:
            await asyncio.to_thread(docker, "start", name)

        await eventually(lambda: nc.is_connected, timeout=30)
        for _ in range(60):  # o JetStream leva um instante para aceitar publicações
            try:
                await js.publish(test_message.subject, test_message.envelope(str(uuid4())))
                break
            except Exception:
                await asyncio.sleep(0.5)
        await eventually(lambda: effects(engine) == 2, timeout=30)

    handler = messaging.inbox_handler(engine, test_message.registry, apply_effect)
    run_consumer(nats_url, test_message, test_message.consumer(), handler, scenario)


def test_database_outage_holds_messages_instead_of_dead_lettering(engine, nats_url, test_message):
    """Com o banco fora, a mensagem espera. Ela não vai para a DLQ."""
    name = container("PWM_TEST_PG_CONTAINER")
    attempts = []
    inner = messaging.inbox_handler(engine, test_message.registry, apply_effect)

    def handler(delivery: messaging.Delivery) -> None:
        attempts.append(delivery.attempt)
        inner(delivery)

    async def scenario(nc: nats.NATS) -> None:
        await asyncio.to_thread(docker, "stop", name)
        try:
            await nc.jetstream().publish(test_message.subject, test_message.envelope(str(uuid4())))
            await asyncio.sleep(3)  # muito mais que as 5 tentativas levariam
        finally:
            await asyncio.to_thread(docker, "start", name)
        await eventually(lambda: effects_or_none(engine) == 1, timeout=60)

    # As esperas de teste são de 20 ms: 5 tentativas levariam 0,1 s.
    run_consumer(nats_url, test_message, test_message.consumer(), handler, scenario)

    assert len(attempts) > 1
    assert set(attempts) == {1}, "a mensagem não deveria ter voltado ao servidor"
    with engine.connect() as conn:
        conn.execute(text("SELECT 1"))
    assert dlq_count(nats_url, messaging.dlq_subject(test_message.subject)) == 0
