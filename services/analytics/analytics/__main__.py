"""Sobe o servidor HTTP: `python -m analytics`.

O uvicorn roda sem configuração de log própria (log_config=None), então as
mensagens dele também saem pelo logger JSON do serviço.
"""

import os

import uvicorn

from analytics.main import app


def run() -> None:
    uvicorn.run(
        app,
        host="0.0.0.0",
        port=int(os.environ.get("PORT", "8080")),
        workers=1,
        log_config=None,
        access_log=False,
    )


if __name__ == "__main__":
    run()
