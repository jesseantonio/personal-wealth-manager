#!/usr/bin/env bash
# Roda todos os cenários de falha, cada um a partir de um ambiente novo, e
# mostra o resultado de cada um. Sai com código 1 se algum falhar.
#
# Uso:
#   scripts/falhas/run-all.sh              todos os cenários
#   scripts/falhas/run-all.sh f1 f7        só os cenários cujo nome começa assim
#
# Os cenários rodam num projeto do compose separado ("pwm-falhas"), com
# volumes próprios e o Core em outra porta. É esse ambiente que é apagado e
# recriado antes de cada cenário: o sistema principal e os dados dele não
# são tocados, e pode ficar no ar durante a execução.
#
# FALHAS_CORE_PORT muda a porta do Core desse ambiente (padrão: 18081).
set -uo pipefail

export COMPOSE_PROJECT_NAME="pwm-falhas"
export CORE_PORT="${FALHAS_CORE_PORT:-18081}"
# Os cenários não precisam devolver o ambiente ao normal: ele é descartado.
export PWM_KEEP=1

source "$(dirname "$0")/../lib.sh"

# O ambiente é descartado ao sair, mesmo se o script for interrompido no meio.
trap 'docker compose down -v >/dev/null 2>&1' EXIT
trap 'exit 130' INT TERM

SCENARIOS="f1-compensacao f2-kill f3-duplicada f4-venenosa f5-corrida f6-broker f7-tardia f8-escala venda-corrida collector-parado reconstrucao-analytics"

selected=""
for scenario in $SCENARIOS; do
  if [ $# -eq 0 ]; then
    selected="$selected $scenario"
    continue
  fi
  for prefix in "$@"; do
    case "$scenario" in "$prefix"*) selected="$selected $scenario" ;; esac
  done
done
[ -n "$selected" ] || { echo "nenhum cenário com esse nome. Os cenários são: $SCENARIOS" >&2; exit 1; }

step "construindo as imagens"
if ! output="$(docker compose build 2>&1)"; then
  echo "$output" >&2
  exit 1
fi

results=""
failed=0
for scenario in $selected; do
  echo
  echo "################ $scenario"
  docker compose down -v >/dev/null 2>&1
  started="$SECONDS"
  if "scripts/falhas/$scenario.sh"; then
    outcome="OK   "
  else
    outcome="FALHA"
    failed=$((failed + 1))
  fi
  results="$results$outcome  $scenario ($((SECONDS - started)) s)"$'\n'
done

echo
echo "################ resultado"
printf '%s' "$results"
if [ "$failed" -eq 0 ]; then
  echo "== todos os cenários passaram"
else
  echo "== $failed cenário(s) falharam"
  exit 1
fi
