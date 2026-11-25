"""Lê segredos do Secrets Manager.

O boto3 ocupa dezenas de MB depois de importado, e o segredo só é lido na
partida. Por isso a leitura roda num subprocesso, que termina e devolve a
memória: `python -m analytics.aws_secrets <id>` escreve o segredo na saída.

O cliente usa as variáveis padrão da AWS: AWS_ENDPOINT_URL (o MiniStack,
localmente), AWS_REGION, AWS_ACCESS_KEY_ID e AWS_SECRET_ACCESS_KEY.
"""

import json
import subprocess
import sys
from typing import Any


def fetch(secret_id: str, timeout: float = 30.0) -> dict[str, Any]:
    """Devolve o segredo `secret_id`, que deve ser um objeto JSON."""
    result = subprocess.run(
        [sys.executable, "-m", "analytics.aws_secrets", secret_id],
        capture_output=True,
        text=True,
        timeout=timeout,
        check=False,
    )
    if result.returncode != 0:
        lines = result.stderr.strip().splitlines()
        raise RuntimeError(f"segredo {secret_id}: {lines[-1] if lines else 'falha na leitura'}")
    return json.loads(result.stdout)


def _read(secret_id: str) -> str:
    import boto3
    from botocore.config import Config

    client = boto3.client(
        "secretsmanager",
        config=Config(connect_timeout=3, read_timeout=5, retries={"max_attempts": 1}),
    )
    return client.get_secret_value(SecretId=secret_id)["SecretString"]


if __name__ == "__main__":
    sys.stdout.write(_read(sys.argv[1]))
