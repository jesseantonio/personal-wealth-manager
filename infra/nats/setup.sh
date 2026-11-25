#!/bin/sh
# infra-nats: cria ou atualiza os streams do JetStream e termina.
#   setup   (padrão) cria ou atualiza CMD, EVT e DLQ a partir de streams/*.json
#   verify           confere se os streams existem com a retenção certa
# Os consumidores são criados pelos próprios serviços (fase 2).
set -eu

: "${NATS_URL:?}"
STREAMS_DIR="$(dirname "$0")/streams"

expected_retention() {
  case "$1" in
    CMD) echo workqueue ;;
    *)   echo limits ;;
  esac
}

setup() {
  for file in "$STREAMS_DIR"/*.json; do
    name="$(basename "$file" .json | tr '[:lower:]' '[:upper:]')"
    if nats --server "$NATS_URL" stream info "$name" >/dev/null 2>&1; then
      nats --server "$NATS_URL" stream edit "$name" --config "$file" --force >/dev/null
      echo "{\"service\":\"infra-nats\",\"msg\":\"stream $name atualizado\"}"
    else
      nats --server "$NATS_URL" stream add "$name" --config "$file" >/dev/null
      echo "{\"service\":\"infra-nats\",\"msg\":\"stream $name criado\"}"
    fi
  done
}

verify() {
  failed=0
  for file in "$STREAMS_DIR"/*.json; do
    name="$(basename "$file" .json | tr '[:lower:]' '[:upper:]')"
    want="$(expected_retention "$name")"
    if ! info="$(nats --server "$NATS_URL" stream info "$name" --json 2>/dev/null)"; then
      echo "FALHA  NATS: stream $name não existe"; failed=1; continue
    fi
    if echo "$info" | grep -q "\"retention\": *\"$want\""; then
      echo "OK     NATS: stream $name com retenção $want"
    else
      echo "FALHA  NATS: stream $name deveria ter retenção $want"; failed=1
    fi
  done
  return "$failed"
}

case "${1:-setup}" in
  setup)  setup ;;
  verify) verify ;;
  *)      echo "uso: setup.sh [setup|verify]" >&2; exit 2 ;;
esac
