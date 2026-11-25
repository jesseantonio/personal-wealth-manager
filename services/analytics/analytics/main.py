"""Ponto de entrada HTTP do Analytics.

O servidor responde /health desde o primeiro instante. Banco, migrações, NATS
e consumidores sobem em segundo plano (analytics.runtime), e o /ready só fica
bom quando tudo está de pé.
"""

import contextlib
import logging
from collections.abc import AsyncIterator, Awaitable, Callable

from fastapi import FastAPI
from fastapi.responses import JSONResponse

from analytics import api, logging_config, tracing
from analytics.runtime import Runtime

logging_config.configure()
log = logging.getLogger(__name__)

# Dependências conferidas pelo /ready. Preenchido na partida.
ReadyCheck = Callable[[], Awaitable[None]]
READY_CHECKS: dict[str, ReadyCheck] = {}


@contextlib.asynccontextmanager
async def lifespan(app: FastAPI) -> AsyncIterator[None]:
    shutdown_tracing = tracing.init()
    runtime = Runtime()
    # Os endpoints de leitura usam o banco do runtime, quando ele estiver pronto.
    app.state.runtime = runtime
    READY_CHECKS.update(startup=runtime.check_startup, db=runtime.check_db, nats=runtime.check_nats)
    runtime.start()
    log.info("service started")
    try:
        yield
    finally:
        log.info("shutting down")
        READY_CHECKS.clear()
        await runtime.stop()
        if shutdown_tracing:
            shutdown_tracing()
        log.info("service stopped")


app = FastAPI(title="analytics", lifespan=lifespan)
api.install(app)


@app.get("/health")
async def health() -> dict[str, str]:
    return {"status": "ok"}


@app.get("/ready")
async def ready() -> JSONResponse:
    results: dict[str, str] = {}
    ok = True
    for name, check in READY_CHECKS.items():
        try:
            await check()
            results[name] = "ok"
        except Exception as exc:  # qualquer falha deixa o serviço "não pronto"
            results[name] = str(exc)
            ok = False
    body = {"status": "ready" if ok else "not_ready", "checks": results}
    return JSONResponse(body, status_code=200 if ok else 503)
