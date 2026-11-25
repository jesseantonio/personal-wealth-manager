"""Consumidor do JetStream no padrão do projeto.

Mesmas regras de libs/go/natsx (ADR-020 e ADR-021):
  - a confirmação (ack) só acontece depois que o handler termina sem erro;
  - se o handler falha, a mensagem volta depois da espera de `backoff`;
  - na tentativa `max_attempts`, a mensagem é copiada para dlq.<tipo> e
    confirmada, e as demais seguem normalmente;
  - se o handler lança TransientError (o banco está fora do ar), a mensagem
    fica retida e o handler é chamado de novo, sem gastar tentativas;
  - o consumo sobrevive à queda do broker.
"""

import asyncio
import contextlib
import logging
from collections.abc import Callable
from dataclasses import dataclass

from nats.aio.client import Client
from nats.aio.msg import Msg
from nats.js.api import AckPolicy
from nats.js.api import ConsumerConfig as JsConsumerConfig
from sqlalchemy import Connection, Engine, text
from sqlalchemy.exc import DBAPIError, InterfaceError, OperationalError

from analytics import tracing
from analytics.messaging import inbox
from analytics.messaging.envelope import Envelope, Registry

log = logging.getLogger(__name__)

HEADER_MSG_ID = "Nats-Msg-Id"
HEADER_DLQ_REASON = "Pwm-Dlq-Reason"
HEADER_DLQ_STREAM = "Pwm-Dlq-Stream"
HEADER_DLQ_CONSUMER = "Pwm-Dlq-Consumer"
HEADER_DLQ_SUBJECT = "Pwm-Dlq-Subject"
HEADER_DLQ_SEQUENCE = "Pwm-Dlq-Sequence"
HEADER_DLQ_ATTEMPTS = "Pwm-Dlq-Attempts"

# Entregas além de max_attempts que ainda são processadas. Uma entrega pode se
# perder sem o handler ter falhado: o serviço foi desligado, o ack não chegou
# ou o processo morreu. Só depois dessa margem a mensagem vai para a DLQ sem
# ser processada.
REDELIVERY_MARGIN = 3


class TransientError(Exception):
    """Falha que não é culpa da mensagem: uma dependência está fora do ar."""


@dataclass(frozen=True)
class Delivery:
    subject: str
    data: bytes
    headers: dict[str, str]
    stream: str
    consumer: str
    sequence: int
    attempt: int


@dataclass(frozen=True)
class ConsumerConfig:
    stream: str
    name: str
    subject: str
    ack_wait: float = 30.0
    # Tempo máximo de uma chamada do handler. Depois dele, o prazo da mensagem
    # deixa de ser renovado, para ela não ficar presa a um handler travado.
    process_timeout: float = 60.0
    max_attempts: int = 5
    backoff: tuple[float, ...] = (1.0, 5.0, 15.0, 30.0)

    def delay(self, attempt: int) -> float:
        return self.backoff[max(min(attempt - 1, len(self.backoff) - 1), 0)]


Handler = Callable[[Delivery], None]


def dlq_subject(subject: str) -> str:
    """cmd.order.x e evt.order.x viram dlq.order.x."""
    _, _, rest = subject.partition(".")
    return "dlq." + (rest or subject)


def inbox_handler(
    engine: Engine,
    registry: Registry,
    fn: Callable[[Connection, Envelope], None],
    quiet: bool = False,
) -> Handler:
    """Adapta fn para `consume`: valida a mensagem e aplica o efeito pela inbox.

    Com `quiet`, a linha de cada mensagem processada sai em DEBUG: serve para
    um tipo que chega o tempo todo. A linha de uma falha não muda.

    Se a falha acontece com o banco fora do ar, ela vira TransientError: sem
    isso, uma queda do banco de um minuto mandaria mensagens boas para a DLQ.
    """

    def handle(delivery: Delivery) -> None:
        envelope = registry.parse(delivery.data)
        # Toda mensagem deixa uma linha com o correlationId, dê certo ou não.
        extra = envelope.log_extra()
        try:
            processed = inbox.process(
                engine, delivery.consumer, envelope.message_id, lambda conn: fn(conn, envelope)
            )
        except Exception as exc:
            # `consume` decide o que vem depois (nova tentativa, espera ou DLQ)
            # e registra isso. Esta linha liga a falha à ordem.
            log.warning(
                "inbox: o processamento falhou (%s, tentativa %s): %s",
                delivery.consumer,
                delivery.attempt,
                exc,
                extra=extra,
            )
            if _is_connection_error(exc) or _database_down(engine):
                raise TransientError(str(exc)) from exc
            raise
        outcome = "processada" if processed else "repetida ignorada"
        log.log(
            logging.DEBUG if quiet else logging.INFO,
            "inbox: mensagem %s (%s)",
            outcome,
            delivery.consumer,
            extra=extra,
        )

    return handle


def _is_connection_error(exc: Exception) -> bool:
    """Erro de conexão com o banco, e não da consulta ou dos dados."""
    if isinstance(exc, DBAPIError) and exc.connection_invalidated:
        return True
    return isinstance(exc, (OperationalError, InterfaceError))


def _database_down(engine: Engine) -> bool:
    """Reserva: o erro não parece de conexão, mas o banco não responde."""
    try:
        with engine.connect() as conn:
            conn.execute(text("SELECT 1"))
        return False
    except Exception:
        return True


async def consume(nc: Client, cfg: ConsumerConfig, handler: Handler, stop: asyncio.Event) -> None:
    """Consome até `stop` ser acionado. O handler roda numa thread, um por vez."""
    js = nc.jetstream()
    waiting = False
    while not stop.is_set():
        sub = None
        try:
            sub = await js.pull_subscribe(
                cfg.subject,
                durable=cfg.name,
                stream=cfg.stream,
                config=JsConsumerConfig(
                    ack_policy=AckPolicy.EXPLICIT,
                    ack_wait=cfg.ack_wait,
                    # O limite de tentativas é aplicado aqui, que manda a mensagem
                    # para a DLQ. No servidor não há limite, para ela nunca ficar
                    # parada sem destino.
                    max_deliver=-1,
                ),
            )
            if waiting:
                log.info("nats: consumidor %s voltou a consumir", cfg.name)
                waiting = False
            while not stop.is_set():
                try:
                    msgs = await sub.fetch(1, timeout=1)
                except TimeoutError:
                    continue
                for msg in msgs:
                    await _handle(nc, cfg, handler, msg, stop)
        except Exception as exc:
            if stop.is_set():
                break
            if not waiting:
                waiting = True
                log.warning("nats: consumidor %s parado; tentando de novo: %s", cfg.name, exc)
            await asyncio.sleep(1)
        finally:
            if sub is not None:
                with contextlib.suppress(Exception):
                    await sub.unsubscribe()


async def _handle(
    nc: Client, cfg: ConsumerConfig, handler: Handler, msg: Msg, stop: asyncio.Event
) -> None:
    meta = msg.metadata
    delivery = Delivery(
        subject=msg.subject,
        data=msg.data,
        headers=dict(msg.headers or {}),
        stream=meta.stream,
        consumer=cfg.name,
        sequence=meta.sequence.stream,
        attempt=meta.num_delivered,
    )

    # Muitas entregas sem nenhuma chegar ao fim: algo mata o processo toda vez
    # que esta mensagem é processada. Processar de novo seria um ciclo sem fim.
    if delivery.attempt > cfg.max_attempts + REDELIVERY_MARGIN:
        reason = "entregas esgotadas sem que o processamento chegasse ao fim"
        await _dead_letter(nc, cfg, msg, delivery, reason)
        return

    try:
        # O trace de quem publicou continua aqui (ADR-016).
        with tracing.consuming(delivery.subject, delivery.headers):
            await _process(cfg, handler, msg, delivery, stop)
    except TransientError:
        # O serviço está parando com a dependência ainda fora: devolve a mensagem.
        with contextlib.suppress(Exception):
            await msg.nak()
    except Exception as exc:
        if delivery.attempt >= cfg.max_attempts:
            await _dead_letter(nc, cfg, msg, delivery, str(exc))
            return
        delay = cfg.delay(delivery.attempt)
        log.warning(
            "nats: o processamento falhou; nova tentativa em %ss (tentativa %s de %s): %s",
            delay,
            delivery.attempt,
            cfg.max_attempts,
            exc,
        )
        await msg.nak(delay=delay)
    else:
        await msg.ack()


async def _process(
    cfg: ConsumerConfig, handler: Handler, msg: Msg, delivery: Delivery, stop: asyncio.Event
) -> None:
    """Chama o handler. Enquanto ele lançar TransientError, a mensagem fica
    retida: espera e chama de novo, sem devolver a mensagem ao servidor."""
    tries = 0
    while True:
        tries += 1
        # A renovação do prazo para em process_timeout: se o handler travar, a
        # mensagem vai para outra réplica.
        keep_alive = asyncio.create_task(
            _keep_alive(msg, cfg.ack_wait / 3, until=cfg.process_timeout)
        )
        try:
            await asyncio.to_thread(handler, delivery)
            if tries > 1:
                log.info("nats: dependência de volta; mensagem processada")
            return
        except TransientError as exc:
            if stop.is_set():
                raise
            delay = cfg.delay(tries)
            if tries == 1:
                log.warning(
                    "nats: dependência fora do ar; a mensagem fica retida até ela voltar: %s", exc
                )
        finally:
            keep_alive.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await keep_alive

        # Espera sem deixar o prazo da mensagem vencer.
        hold = asyncio.create_task(_keep_alive(msg, cfg.ack_wait / 3, until=delay + 1))
        try:
            with contextlib.suppress(TimeoutError):
                await asyncio.wait_for(stop.wait(), timeout=delay)
        finally:
            hold.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await hold


async def _keep_alive(msg: Msg, every: float, until: float) -> None:
    """Avisa o servidor, por até `until` segundos, que a mensagem está em processamento."""
    loop = asyncio.get_running_loop()
    deadline = loop.time() + until
    with contextlib.suppress(Exception):
        await msg.in_progress()
    while loop.time() + every < deadline:
        await asyncio.sleep(every)
        with contextlib.suppress(Exception):
            await msg.in_progress()


async def _dead_letter(
    nc: Client, cfg: ConsumerConfig, msg: Msg, delivery: Delivery, reason: str
) -> None:
    """Copia a mensagem para dlq.<tipo> e só então confirma a original."""
    headers = dict(delivery.headers)
    headers.update(
        {
            # Mesmo id em toda repetição desta cópia: o stream DLQ descarta duplicatas.
            HEADER_MSG_ID: f"dlq.{delivery.stream}.{delivery.consumer}.{delivery.sequence}",
            HEADER_DLQ_REASON: " ".join(reason.split())[:300],
            HEADER_DLQ_STREAM: delivery.stream,
            HEADER_DLQ_CONSUMER: delivery.consumer,
            HEADER_DLQ_SUBJECT: delivery.subject,
            HEADER_DLQ_SEQUENCE: str(delivery.sequence),
            HEADER_DLQ_ATTEMPTS: str(delivery.attempt),
        }
    )
    target = dlq_subject(delivery.subject)
    try:
        await nc.jetstream().publish(target, delivery.data, headers=headers, timeout=5)
    except Exception as exc:
        log.error("nats: não foi possível mandar para a DLQ; a mensagem volta depois: %s", exc)
        await msg.nak(delay=cfg.backoff[-1])
        return
    await msg.ack()
    log.error("nats: mensagem movida para a DLQ (%s): %s", target, reason)
