"""Partida e parada do Analytics: banco, migrações, NATS e consumidores.

As dependências sobem em segundo plano. Com o banco ou o Secrets Manager fora
do ar, o serviço continua vivo (/health), responde "não pronto" (/ready) e
tenta de novo até dar certo.
"""

import asyncio
import contextlib
import logging
import os
import signal
from collections.abc import Awaitable, Callable

from nats.aio.client import Client
from sqlalchemy import URL, Engine, text
from sqlalchemy.exc import DataError

from analytics import SERVICE, aws_secrets, db, projections, settings
from analytics.messaging import connection, consumer, inbox
from analytics.messaging.envelope import Registry

log = logging.getLogger(__name__)

SHUTDOWN_TIMEOUT = 10.0

# De quantas em quantas tentativas uma falha da partida volta ao log (cerca de
# um minuto). Um erro que não passa sozinho precisa continuar visível.
RETRY_LOG_EVERY = 12


class ConfigError(RuntimeError):
    """Configuração errada: tentar de novo não resolve."""


def _required(key: str) -> str:
    value = os.environ.get(key)
    if not value:
        raise RuntimeError(f"config: defina a variável {key}")
    return value


class Runtime:
    def __init__(self) -> None:
        # Configuração errada derruba o serviço na partida, com mensagem clara.
        self._db_secret_id = _required("DB_SECRET_ID")
        self._nats_url = _required("NATS_URL")
        self._registry = Registry()

        self.ready = False
        self.engine: Engine | None = None
        self.nc: Client | None = None
        self._stop = asyncio.Event()
        self._startup: asyncio.Task[None] | None = None
        self._tasks: list[asyncio.Task[None]] = []

    def start(self) -> None:
        self._startup = asyncio.create_task(self._start())
        self._startup.add_done_callback(self._startup_done)

    def _startup_done(self, task: asyncio.Task[None]) -> None:
        """Um erro que as novas tentativas não cobrem é de programação ou de
        configuração. O serviço registra o erro e encerra, em vez de ficar vivo
        e parado para sempre."""
        if task.cancelled() or task.exception() is None:
            return
        log.error("startup: erro sem conserto; encerrando o serviço", exc_info=task.exception())
        signal.raise_signal(signal.SIGTERM)

    async def _start(self) -> None:
        # Dois passos, como nos serviços Go: o segredo é lido uma vez, e só a
        # abertura do banco se repete enquanto ele estiver fora do ar.
        url = await self._retry(
            "ler as credenciais do banco", lambda: asyncio.to_thread(self._database_url)
        )
        self.engine = await self._retry(
            "abrir o banco", lambda: asyncio.to_thread(self._open_database, url)
        )
        self.nc = await self._retry(
            "conectar ao NATS", lambda: connection.connect(self._nats_url, SERVICE)
        )

        for msg_type, handler in projections.HANDLERS.items():
            self._consume(msg_type, handler)
        self._tasks.append(asyncio.create_task(inbox.run_janitor(self.engine, self._stop)))

        self.ready = True
        log.info("service ready")

    def _database_url(self) -> URL:
        """Lê o segredo e monta o endereço do banco.

        Um segredo ainda incompleto (sem um campo) é erro deste passo, e é
        tentado de novo. O schema vem do search_path do usuário do serviço.
        """
        secret = aws_secrets.fetch(self._db_secret_id)
        return URL.create(
            "postgresql+psycopg",
            username=secret["username"],
            password=secret["password"],
            host=secret["host"],
            port=int(secret["port"]),
            database=secret["dbname"],
        )

    @staticmethod
    def _open_database(url: URL) -> Engine:
        """Abre o engine, confere o fuso configurado e aplica as migrações."""
        engine = db.open_engine(url)
        try:
            # É o banco que converte instante em data: é ele que precisa
            # conhecer o fuso. Um nome errado para o serviço aqui, com mensagem
            # clara, em vez de mandar todo evento para a DLQ.
            try:
                with engine.connect() as conn:
                    conn.execute(
                        text("SELECT now() AT TIME ZONE :tz"), {"tz": settings.REPORT_TIMEZONE}
                    )
            except DataError as exc:
                raise ConfigError(
                    f"config: REPORT_TIMEZONE={settings.REPORT_TIMEZONE!r} não é um fuso conhecido"
                ) from exc
            db.migrate(engine)
        except Exception:
            engine.dispose()
            raise
        return engine

    def _consume(self, msg_type: str, fn: Callable) -> None:
        """Consome msg_type no padrão do projeto, com o consumidor "analytics-<tipo>"."""
        cfg = consumer.ConsumerConfig(
            stream=self._registry.stream(msg_type),
            name=f"{SERVICE}-{msg_type.replace('.', '-')}",
            subject=self._registry.subject(msg_type),
        )
        handler = consumer.inbox_handler(
            self.engine, self._registry, fn, quiet=msg_type in projections.QUIET
        )
        self._tasks.append(asyncio.create_task(consumer.consume(self.nc, cfg, handler, self._stop)))

    async def _retry[T](self, what: str, fn: Callable[[], Awaitable[T]]) -> T:
        """Chama fn até dar certo, com espera de 1 a 5 segundos."""
        delay, attempt = 1.0, 0
        while True:
            attempt += 1
            try:
                result = await fn()
            except ConfigError:
                raise
            except Exception as exc:
                if attempt == 1 or attempt % RETRY_LOG_EVERY == 0:
                    log.warning(
                        "startup: não foi possível %s (tentativa %s); tentando de novo: %r",
                        what,
                        attempt,
                        exc,
                    )
            else:
                if attempt > 1:
                    log.info("startup: deu certo %s, depois de %s tentativas", what, attempt)
                return result
            await asyncio.sleep(delay)
            delay = min(delay * 2, 5.0)

    async def stop(self) -> None:
        self._stop.set()
        if self._startup is not None and not self._startup.done():
            self._startup.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await self._startup
        if self._tasks:
            _, pending = await asyncio.wait(self._tasks, timeout=SHUTDOWN_TIMEOUT)
            for task in pending:
                task.cancel()
        if self.nc is not None:
            with contextlib.suppress(Exception):
                await self.nc.close()
        if self.engine is not None:
            self.engine.dispose()

    # Conferências do /ready.

    async def check_startup(self) -> None:
        if not self.ready:
            raise RuntimeError("iniciando")

    async def check_db(self) -> None:
        await self.check_startup()
        await asyncio.to_thread(self._ping_db)

    def _ping_db(self) -> None:
        with self.engine.connect() as conn:
            conn.execute(text("SELECT 1"))

    async def check_nats(self) -> None:
        await self.check_startup()
        if not self.nc.is_connected:
            raise ConnectionError("sem conexão com o NATS")
