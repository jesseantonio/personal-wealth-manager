#!/usr/bin/env bash
# F5 · Corrida pelo recurso
#
# Provoca: 100 ordens de compra de R$ 100 ao mesmo tempo (k6), numa conta com
#          R$ 1.000.
# Espera:  exatamente 10 respostas 202 e 90 respostas 409. Logo depois da
#          rajada, o saldo disponível é 0 e os R$ 1.000 estão reservados. No
#          fim, 10 execuções, nada reservado e nenhum centavo a mais ou a menos.
#
# A corretora fica lenta (3 s) só para a reserva poder ser vista antes de as
# ordens serem executadas.
set -euo pipefail
source "$(dirname "$0")/../lib.sh"
restore_on_exit
SCENARIO=F5

K6_IMAGE="grafana/k6:2.4.0"

step "F5: conta com R$ $DEMO_BALANCE e corretora lenta"
compose_up EXCHANGE_LATENCY_MS=3000
reset_demo
mark="$(sql "SELECT now()")"

step "k6: 100 ordens de R$ 100 ao mesmo tempo"
# O k6 roda num contêiner na rede do compose e chama o Core pelo nome.
if summary="$(docker run --rm -i --network "${PROJECT}_default" \
      -e CORE_URL=http://core:8080 -e ACCOUNT_ID="$DEMO_ACCOUNT_ID" \
      "$K6_IMAGE" run --quiet --no-usage-report - <scripts/falhas/f5-corrida.js 2>&1)"; then
  ok "k6: exatamente 10 respostas 202 e 90 respostas 409"
else
  bad "k6: as respostas não foram 10 aceitas e 90 recusadas"
fi
grep -E "orders_.*: +[0-9]" <<<"$summary" | sed -E 's/^ +/       /; s/ +[0-9.]+\/s$//' || true

step "logo depois da rajada"
check "saldo: nada disponível, R$ $DEMO_BALANCE reservados" "
  SELECT available = 0 AND reserved = $DEMO_BALANCE FROM core.cash_balance WHERE account_id = '$DEMO_ACCOUNT_ID'"
check "ordens: 10 aceitas e 90 recusadas por falta de saldo" "
  SELECT count(*) FILTER (WHERE status <> 'rejected') = 10
     AND count(*) FILTER (WHERE status = 'rejected' AND failure_reason = 'insufficient_funds') = 90
    FROM core.orders WHERE created_at >= '$mark'"

step "esperando as 10 ordens serem executadas"
wait_settled "$mark" || bad "ainda há ordens reservadas"

step "conferência final"
check "as 10 ordens aceitas foram executadas" "
  SELECT count(*) = 10 FROM core.orders WHERE created_at >= '$mark' AND status = 'executed'"
check "10 execuções na corretora, uma por ordem" "
  SELECT count(*) = 10 AND count(DISTINCT e.order_id) = 10
    FROM trading.execution e JOIN core.orders o ON o.id = e.order_id WHERE o.created_at >= '$mark'"
check "nada ficou reservado e o saldo nunca ficou negativo" "
  SELECT reserved = 0 AND available >= 0 FROM core.cash_balance WHERE account_id = '$DEMO_ACCOUNT_ID'"
check "nenhum centavo a mais ou a menos: disponível + gasto nas 10 ordens = R$ $DEMO_BALANCE" "
  SELECT b.available + sum(o.executed_amount + o.fees) = $DEMO_BALANCE
    FROM core.orders o JOIN core.cash_balance b ON b.account_id = o.account_id
   WHERE o.created_at >= '$mark' AND o.status = 'executed'
   GROUP BY b.available"
echo "       sobra devolvida ao saldo (a compra executa um pouco abaixo de R$ 100): R$ $(sql "
  SELECT available FROM core.cash_balance WHERE account_id = '$DEMO_ACCOUNT_ID'")"

check_caught_up

finish
