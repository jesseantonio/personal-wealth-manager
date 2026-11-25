"""Conexão com o NATS que nunca desiste (requisito R6)."""

import logging

import nats
from nats.aio.client import Client

log = logging.getLogger(__name__)


async def connect(url: str, name: str) -> Client:
    """Conecta ao NATS e reconecta sozinho, sem limite de tentativas.

    O padrão da biblioteca é desistir depois de 60 tentativas (cerca de dois
    minutos) e fechar a conexão de vez. Aqui a conexão volta quando o broker
    voltar, não importa quanto tempo ele fique fora.
    """

    async def on_disconnect() -> None:
        log.warning("nats: conexão perdida; reconectando")

    async def on_reconnect() -> None:
        log.info("nats: reconectado")

    async def on_error(exc: Exception) -> None:
        log.debug("nats: erro passageiro: %s", exc)

    return await nats.connect(
        url,
        name=name,
        max_reconnect_attempts=-1,
        reconnect_time_wait=1,
        ping_interval=10,
        max_outstanding_pings=3,
        disconnected_cb=on_disconnect,
        reconnected_cb=on_reconnect,
        error_cb=on_error,
    )
