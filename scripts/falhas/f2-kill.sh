#!/usr/bin/env bash
# F2 · Serviço morre no meio
#
# Provoca: "docker kill" na réplica do Trading Engine que está com a ordem na
#          mão, esperando a resposta da corretora.
# Espera:  a mensagem não foi confirmada, então o NATS a entrega de novo à
#          outra réplica depois do prazo de confirmação (até 30 s). A corretora
#          devolve a mesma execução para o mesmo clientOrderId, e a ordem
#          termina executed, com o efeito aplicado uma única vez.
set -euo pipefail
source "$(dirname "$0")/../lib.sh"
restore_on_exit
SCENARIO=F2

step "F2: corretora lenta (4 s), para dar tempo de matar a réplica no meio"
compose_up EXCHANGE_LATENCY_MS=4000
reset_demo
replicas="$(docker compose ps --format '{{.Name}}' trading)"
started="$(now_utc)"

step "ordem de compra de R$ 100.00"
place_order "100.00"
require_accepted
id="$ORDER_ID"

# replica_with "<texto>": a réplica que registrou uma linha desta ordem com o texto.
replica_with() {
  local name
  for name in $replicas; do
    if [ "$(replica_logs "$started" "$name" | count_lines "$id" "$1")" -gt 0 ]; then
      echo "$name"
      return 0
    fi
  done
  return 1
}

# Quem pegou a ordem é a réplica que registrou a chamada à corretora.
victim=""
find_victim() { victim="$(replica_with "executando a ordem na corretora")"; }
wait_until 15 find_victim || abort "nenhuma réplica do Trading Engine pegou a ordem"

docker kill "$victim" >/dev/null
ok "réplica $victim morta com a ordem na mão, antes de confirmar a mensagem"
echo "       esperando a reentrega para a outra réplica (até 30 s)..."

wait_status "$id" executed 75 || abort "a ordem não chegou a executed"
ok "a ordem terminou em executed"

step "conferência"
survivor="$(replica_with "ordem executada na corretora" || true)"
if [ -n "$survivor" ] && [ "$survivor" != "$victim" ]; then
  ok "quem concluiu foi a outra réplica: $survivor"
else
  bad "não foi possível confirmar que outra réplica concluiu a ordem"
fi
redelivered="$(replica_logs "$started" "${survivor:-$victim}" |
  count_lines "$id" '"consumer":"trading-order-execution-requested"' '"attempt":[2-9]')"
if [ "$redelivered" -ge 1 ]; then
  ok "a mensagem foi reentregue (entrega número 2 ou maior)"
else
  bad "nenhuma linha de reentrega da ordem no log de ${survivor:-$victim}"
fi
check "uma única execução registrada" "
  SELECT count(*) = 1 FROM trading.execution WHERE order_id = '$id'"
check_spent "$id"
check_history "$id" "reserved > executed"
check_wait "um único negócio no Analytics e um único aviso de execução" "
  SELECT (SELECT count(*) FROM analytics.trade_view WHERE order_id = '$id') = 1
     AND (SELECT count(*) FROM notification.sent_message
           WHERE correlation_id = '$id' AND type = 'order.executed') = 1"

finish
