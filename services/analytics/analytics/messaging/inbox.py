"""Inbox: cada mensagem tem efeito uma única vez por consumidor (requisito R1)."""

import asyncio
import contextlib
import logging
from collections.abc import Callable
from uuid import UUID

from sqlalchemy import Connection, Engine, text

_INSERT = text(
    "INSERT INTO inbox (message_id, consumer) VALUES (:message_id, :consumer) "
    "ON CONFLICT DO NOTHING"
)
_PURGE = text("DELETE FROM inbox WHERE processed_at < now() - make_interval(days => :days)")

log = logging.getLogger(__name__)

# Mesmo tempo que os streams guardam as mensagens: enquanto uma mensagem puder
# ser reentregue, a inbox ainda sabe que ela já foi processada.
RETENTION_DAYS = 7


def process(
    engine: Engine,
    consumer: str,
    message_id: UUID,
    fn: Callable[[Connection], None],
) -> bool:
    """Roda fn numa transação, no máximo uma vez por (message_id, consumer).

    Devolve False, sem rodar fn, se a mensagem já foi processada. Se fn lança
    exceção, a transação inteira é desfeita, inclusive o registro na inbox, e
    a mensagem pode ser processada numa nova entrega.
    """
    with engine.begin() as conn:
        inserted = conn.execute(_INSERT, {"message_id": message_id, "consumer": consumer})
        if inserted.rowcount == 0:
            return False
        fn(conn)
        return True


def purge(engine: Engine, days: int = RETENTION_DAYS) -> int:
    """Apaga os registros com mais de `days` dias e devolve quantos eram."""
    with engine.begin() as conn:
        return conn.execute(_PURGE, {"days": days}).rowcount


async def run_janitor(engine: Engine, stop: asyncio.Event, days: int = RETENTION_DAYS) -> None:
    """Limpa a inbox ao iniciar e depois de hora em hora, até `stop`."""
    while not stop.is_set():
        try:
            removed = await asyncio.to_thread(purge, engine, days)
            if removed:
                log.info("inbox: %s registros antigos removidos", removed)
        except Exception as exc:
            log.warning("inbox: limpeza falhou: %s", exc)
        with contextlib.suppress(TimeoutError):
            await asyncio.wait_for(stop.wait(), timeout=3600)
