"""Testes de integração: rodam contra o Postgres e o NATS do compose.

Rode com scripts/test-integration.sh python. Cada teste ganha um schema
próprio no banco e um tipo de mensagem com assunto próprio.
"""

import json
import os
import secrets
import shutil
import string
from dataclasses import dataclass
from pathlib import Path

import nats
import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy import Engine, NullPool, create_engine, text

from analytics import api, db, projections
from analytics.messaging import inbox
from analytics.messaging.consumer import ConsumerConfig, dlq_subject
from analytics.messaging.envelope import Envelope, Registry, default_contracts_dir

HINT = " (rode com scripts/test-integration.sh python)"


def letters(n: int = 12) -> str:
    return "".join(secrets.choice(string.ascii_lowercase) for _ in range(n))


def _env(key: str) -> str:
    value = os.environ.get(key)
    if not value:
        pytest.fail(f"defina {key}{HINT}")
    return value


def apply(engine: Engine, env: Envelope) -> bool:
    """Aplica o evento pela projeção do tipo dele, com a inbox, como o consumidor faz.

    Devolve False se a mensagem já tinha sido processada.
    """
    handler = projections.HANDLERS[env.type]
    return inbox.process(
        engine,
        "analytics-" + env.type.replace(".", "-"),
        env.message_id,
        lambda conn: handler(conn, env),
    )


@pytest.fixture
def client(engine: Engine) -> TestClient:
    """Os endpoints de leitura, sobre o banco do teste."""
    app = FastAPI()
    api.install(app)
    app.dependency_overrides[api.engine] = lambda: engine
    return TestClient(app)


@pytest.fixture
def engine() -> Engine:
    """Engine num schema novo, com as migrações aplicadas e a tabela `effect`."""
    url = _env("PWM_TEST_PG_DSN").replace("postgres://", "postgresql+psycopg://", 1)
    schema = "t_" + letters()

    # Sem pool: um teste pode reiniciar o banco, e a conexão antiga não serviria.
    admin = create_engine(url, isolation_level="AUTOCOMMIT", poolclass=NullPool)
    with admin.connect() as conn:
        conn.execute(text(f'CREATE SCHEMA "{schema}"'))

    engine = db.open_engine(url, search_path=schema)
    db.migrate(engine)
    with engine.begin() as conn:
        conn.execute(
            text("CREATE TABLE effect (id bigserial PRIMARY KEY, message_id uuid NOT NULL)")
        )

    yield engine

    engine.dispose()
    with admin.connect() as conn:
        conn.execute(text(f'DROP SCHEMA "{schema}" CASCADE'))
    admin.dispose()


@dataclass(frozen=True)
class SampleMessage:
    registry: Registry
    type: str
    subject: str
    stream: str

    def envelope(self, message_id: str, payload: dict | None = None) -> bytes:
        return json.dumps(
            {
                "messageId": message_id,
                "correlationId": "corr-1",
                "type": self.type,
                "version": 1,
                "occurredAt": "2026-11-13T12:00:00Z",
                "payload": payload if payload is not None else {"n": 1},
            }
        ).encode()

    def consumer(self, **overrides) -> ConsumerConfig:
        defaults = {"ack_wait": 2.0, "backoff": (0.02,)}
        return ConsumerConfig(
            stream=self.stream,
            name="test-" + letters(),
            subject=self.subject,
            **{**defaults, **overrides},
        )


@pytest.fixture
def test_message(tmp_path: Path) -> SampleMessage:
    """Um tipo de evento só deste teste, cujo payload é {"n": <inteiro>}."""
    msg_type = "test." + letters()
    contracts = tmp_path / "contracts"
    (contracts / "messages").mkdir(parents=True)
    shutil.copy(default_contracts_dir() / "envelope.schema.json", contracts)
    (contracts / "messages" / f"{msg_type}.v1.schema.json").write_text(
        json.dumps(
            {
                "$schema": "https://json-schema.org/draft/2020-12/schema",
                "x-kind": "event",
                "type": "object",
                "additionalProperties": False,
                "required": ["n"],
                "properties": {"n": {"type": "integer"}},
            }
        ),
        "utf-8",
    )
    registry = Registry(contracts)
    return SampleMessage(registry, msg_type, registry.subject(msg_type), "EVT")


@pytest.fixture
def nats_url() -> str:
    return _env("PWM_TEST_NATS_URL")


async def cleanup(nc: nats.NATS, message: SampleMessage, cfg: ConsumerConfig) -> None:
    """Apaga o consumidor e as mensagens do teste."""
    js = nc.jetstream()
    try:
        await js.delete_consumer(message.stream, cfg.name)
    except Exception:
        pass
    for stream, subject in (
        (message.stream, message.subject),
        ("DLQ", dlq_subject(message.subject)),
    ):
        try:
            await js.purge_stream(stream, subject=subject)
        except Exception:
            pass
