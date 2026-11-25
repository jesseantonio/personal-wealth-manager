#!/usr/bin/env bash
# Remonta o modelo de leitura do Analytics a partir do stream EVT (CQRS).
#
# Serve depois de uma migração do Analytics que precisa de dados que o modelo
# antigo não guardava, como a 0009 (perfis, ADR-036): os gastos já somados
# não tinham a conta. O schema analytics é apagado, os consumidores do
# Analytics saem do stream, e o Analytics, ao subir, relê todos os eventos.
#
# Só roda se o stream ainda guarda todos os eventos (a retenção é de 7 dias):
# senão, para antes de apagar qualquer coisa.
#
#   scripts/remontar-analytics.sh
set -euo pipefail
source "$(dirname "$0")/lib.sh"
SCENARIO="Remontar o Analytics"

step "o Analytics está em dia antes de remontar?"
check_caught_up "o Analytics estava em dia com o Core" 60
[ "$failures" -eq 0 ] || abort "o Analytics não estava em dia; confira os logs antes de remontar"

step "o modelo de leitura é apagado, e o Analytics relê o stream EVT desde o início"
rebuild_analytics
check_caught_up "o Analytics alcançou o Core de novo" 120
check_market_caught_up "e tem as cotações e as taxas do Collector" 120

finish
