#!/usr/bin/env bash
# Confere a infraestrutura do compose em execução:
#   S3, segredos, usuários e permissões no Postgres, streams do NATS.
# Sai com código 1 se qualquer item falhar.
# Uso: docker compose up -d && scripts/verificar-infra.sh
set -euo pipefail

cd "$(dirname "$0")/.."
export MSYS_NO_PATHCONV=1

status=0
docker compose run --rm --no-deps infra-init verify || status=1
docker compose run --rm --no-deps infra-nats verify || status=1

if [ "$status" -eq 0 ]; then
  echo "== infraestrutura OK"
else
  echo "== infraestrutura com falhas"
fi
exit "$status"
