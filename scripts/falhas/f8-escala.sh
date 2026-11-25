#!/usr/bin/env bash
# F8 · Escala horizontal
#
# Provoca: o Trading Engine sobe com 3 réplicas (--scale trading=3) e chegam
#          30 ordens ao mesmo tempo.
# Espera:  as réplicas são o mesmo consumidor do JetStream e dividem as
#          ordens entre si. Cada ordem é executada uma única vez.
set -euo pipefail
source "$(dirname "$0")/../lib.sh"
restore_on_exit
SCENARIO=F8

REPLICAS=3
ORDERS=30

step "F8: Trading Engine com $REPLICAS réplicas"
compose_up EXCHANGE_LATENCY_MS=500 -- --scale "trading=$REPLICAS"
replicas="$(docker compose ps --format '{{.Name}}' trading | sort)"
[ "$(wc -l <<<"$replicas")" = "$REPLICAS" ] || abort "esperadas $REPLICAS réplicas do Trading Engine"
ok "$REPLICAS réplicas no ar: $(tr '\n' ' ' <<<"$replicas")"
reset_demo
mark="$(sql "SELECT now()")"
started="$(now_utc)"

step "$ORDERS ordens de R$ 30.00 ao mesmo tempo"
responses="$(burst "$ORDERS" "$(buy_body 30.00)")"
if [ "$responses" = "$ORDERS 202" ]; then
  ok "as $ORDERS ordens foram aceitas (202)"
else
  bad "respostas inesperadas: $(tr '\n' ';' <<<"$responses")"
fi
wait_settled "$mark" 120 || bad "ainda há ordens reservadas"

step "conferência"
total=0
idle=0
for name in $replicas; do
  n="$(replica_logs "$started" "$name" | count_lines '"msg":"ordem executada na corretora"')"
  echo "       $name executou $n ordens"
  total=$((total + n))
  [ "$n" -gt 0 ] || idle=$((idle + 1))
done
if [ "$idle" = "0" ]; then
  ok "a carga foi dividida: todas as réplicas executaram ordens"
else
  bad "$idle réplica(s) não executaram nenhuma ordem"
fi
if [ "$total" = "$ORDERS" ]; then
  ok "as réplicas executaram, juntas, exatamente $ORDERS ordens"
else
  bad "as réplicas registraram $total execuções; esperadas $ORDERS"
fi
check "$ORDERS ordens executadas, uma execução para cada" "
  SELECT count(*) = $ORDERS AND count(DISTINCT e.order_id) = $ORDERS AND bool_and(o.status = 'executed')
    FROM core.orders o JOIN trading.execution e ON e.order_id = o.id
   WHERE o.created_at >= '$mark'"
check "saldo: nada reservado, e nenhum centavo a mais ou a menos" "
  SELECT b.reserved = 0 AND b.available + sum(o.executed_amount + o.fees) = $DEMO_BALANCE
    FROM core.orders o JOIN core.cash_balance b ON b.account_id = o.account_id
   WHERE o.created_at >= '$mark' AND o.status = 'executed'
   GROUP BY b.available, b.reserved"
check_wait "uma nota de corretagem no S3 para cada ordem" "
  SELECT count(*) = $ORDERS FROM trading.execution e JOIN core.orders o ON o.id = e.order_id
   WHERE o.created_at >= '$mark' AND e.note_uploaded_at IS NOT NULL" 60

finish
