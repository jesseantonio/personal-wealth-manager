#!/usr/bin/env bash
# Testes de integração: rodam contra o Postgres, o NATS e o MiniStack de
# verdade do compose.
#
# Uso:
#   scripts/test-integration.sh                 todos (Go e Python)
#   scripts/test-integration.sh go [args]       só Go; args vão para o go test
#   scripts/test-integration.sh python [args]   só Python; args vão para o pytest
#
# Exemplo: scripts/test-integration.sh go -run TestOutboxDrains -v
#
# O script sobe a infraestrutura com as portas publicadas em 127.0.0.1
# (docker-compose.test.yml). Alguns testes param e religam os contêineres do
# NATS e do Postgres, para provar que os serviços sobrevivem à queda deles.
set -euo pipefail

source "$(dirname "$0")/lib.sh"
admin_password="$(env_value POSTGRES_ADMIN_PASSWORD)"

pg_port="${PWM_TEST_PG_PORT:-15432}"
nats_port="${PWM_TEST_NATS_PORT:-14222}"
aws_port="${PWM_TEST_AWS_PORT:-14566}"

echo "== subindo a infraestrutura de teste"
docker compose -f docker-compose.yml -f docker-compose.test.yml up -d \
  postgres nats ministack infra-init infra-nats >/dev/null
docker compose -f docker-compose.yml -f docker-compose.test.yml wait infra-init infra-nats >/dev/null 2>&1 || true
for one_shot in infra-init infra-nats; do
  code="$(docker inspect -f '{{.State.ExitCode}}' "pwm-$one_shot-1")"
  if [ "$code" != "0" ]; then
    echo "$one_shot terminou com erro (código $code):" >&2
    docker compose logs "$one_shot" >&2
    exit 1
  fi
done

export PWM_TEST_PG_DSN="postgres://postgres:${admin_password}@127.0.0.1:${pg_port}/pwm?sslmode=disable"
export PWM_TEST_NATS_URL="nats://127.0.0.1:${nats_port}"
export PWM_TEST_AWS_ENDPOINT="http://127.0.0.1:${aws_port}"
export PWM_TEST_NATS_CONTAINER="pwm-nats-1"
export PWM_TEST_PG_CONTAINER="pwm-postgres-1"

target="${1:-all}"
[ "$#" -gt 0 ] && shift

run_go() {
  echo "== go test (integração)"
  # -p 1: um pacote por vez, porque alguns testes derrubam o NATS e o banco.
  go test -tags=integration -count=1 -p 1 "$@" \
    github.com/jesseantonio/personal-wealth-manager/libs/go/... \
    github.com/jesseantonio/personal-wealth-manager/services/...
}

run_python() {
  echo "== pytest (integração)"
  cd services/analytics
  if [ -x .venv/bin/python ]; then PY=.venv/bin/python; else PY=.venv/Scripts/python.exe; fi
  "$PY" -m pytest -q -m integration "$@"
  cd ../..
}

case "$target" in
  all)    run_go; run_python ;;
  go)     run_go "$@" ;;
  python) run_python "$@" ;;
  *)      echo "uso: test-integration.sh [all|go|python] [args]" >&2; exit 2 ;;
esac

echo "== testes de integração OK"
