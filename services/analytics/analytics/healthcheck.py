"""Consulta o próprio serviço, de dentro do contêiner.

    python -m analytics.healthcheck         /health: o processo está vivo
    python -m analytics.healthcheck ready   /ready: banco e NATS conferidos

O primeiro é o healthcheck do Docker. O segundo é como os scripts sabem que o
serviço está pronto, sem publicar nenhuma porta. Sai com código 0 se a
resposta é 200, ou 1 caso contrário.
"""

import os
import sys
import urllib.request


def main() -> int:
    port = os.environ.get("PORT", "8080")
    path = "/ready" if sys.argv[1:] == ["ready"] else "/health"
    try:
        with urllib.request.urlopen(f"http://127.0.0.1:{port}{path}", timeout=3) as resp:
            return 0 if resp.status == 200 else 1
    except OSError:
        return 1


if __name__ == "__main__":
    sys.exit(main())
