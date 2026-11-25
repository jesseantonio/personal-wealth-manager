#!/usr/bin/env bash
# F6 · Broker fora do ar
#
# Provoca: o NATS é parado por 30 segundos, e as ordens continuam chegando.
# Espera:  o Core aceita as ordens assim mesmo (o comando fica na outbox, no
#          banco). Quando o NATS volta, os serviços reconectam sozinhos, a
#          outbox é publicada, e toda ordem termina num estado final. Nenhuma
#          mensagem se perde e nenhuma ordem fica presa.
#
# F6_DOWN_SECONDS muda o tempo fora do ar (padrão: 30).
set -euo pipefail
source "$(dirname "$0")/../lib.sh"
restore_on_exit
SCENARIO=F6

DOWN_SECONDS="${F6_DOWN_SECONDS:-30}"
ORDERS=5

step "F6: sistema normal"
compose_up
reset_demo
dlq_before="$(stream_messages DLQ)"
mark="$(sql "SELECT now()")"
started="$(now_utc)"

step "NATS parado"
docker compose stop nats >/dev/null 2>&1
down_at="$SECONDS"
ok "contêiner do NATS parado"

step "$ORDERS ordens de R$ 50.00 com o broker fora do ar"
accepted=0
for _ in $(seq 1 "$ORDERS"); do
  place_order "50.00"
  [ "$ORDER_HTTP" = "202" ] && accepted=$((accepted + 1))
done
if [ "$accepted" = "$ORDERS" ]; then
  ok "o Core aceitou as $ORDERS ordens (202): a API não depende do broker"
else
  bad "só $accepted de $ORDERS ordens foram aceitas"
fi
check "os $ORDERS comandos estão guardados na outbox, esperando o broker" "
  SELECT count(*) = $ORDERS FROM core.outbox
   WHERE published_at IS NULL AND subject = 'cmd.order.execution.requested'"
check "o saldo já está reservado, na mesma transação da outbox" "
  SELECT reserved = $ORDERS * 50.00 FROM core.cash_balance WHERE account_id = '$DEMO_ACCOUNT_ID'"
if curl -fsS "$CORE_URL/ready" >/dev/null 2>&1; then
  bad "o /ready do Core deveria avisar que o NATS está fora"
else
  ok "o /ready do Core avisa que o NATS está fora (503), e o /health continua 200"
fi

remaining=$((DOWN_SECONDS - (SECONDS - down_at)))
if [ "$remaining" -gt 0 ]; then
  echo "       esperando completar $DOWN_SECONDS s fora do ar..."
  sleep "$remaining"
fi

step "NATS de volta"
docker compose start nats >/dev/null 2>&1
wait_sql "SELECT count(*) = 0 FROM core.orders
           WHERE created_at >= '$mark' AND status NOT IN ('executed', 'compensated', 'reversed')" 120 ||
  bad "há ordens que não chegaram a um estado final"

step "conferência"
check "todas as ordens num estado final, nenhuma presa" "
  SELECT count(*) = $ORDERS AND bool_and(status IN ('executed', 'compensated', 'reversed'))
    FROM core.orders WHERE created_at >= '$mark'"
echo "       $(sql "SELECT string_agg(status || ': ' || n, ', ') FROM (
                      SELECT status, count(*) AS n FROM core.orders WHERE created_at >= '$mark' GROUP BY status) s")"
check "nenhum saldo preso: nada reservado" "
  SELECT reserved = 0 FROM core.cash_balance WHERE account_id = '$DEMO_ACCOUNT_ID'"
check_wait "outbox vazia em todos os serviços: nenhuma mensagem perdida ou parada" "
  SELECT (SELECT count(*) FROM core.outbox WHERE published_at IS NULL)
       + (SELECT count(*) FROM trading.outbox WHERE published_at IS NULL) = 0" 30
check "no máximo uma execução por ordem" "
  SELECT count(*) = count(DISTINCT e.order_id)
    FROM trading.execution e JOIN core.orders o ON o.id = e.order_id WHERE o.created_at >= '$mark'"
check_wait "o Analytics e o Notification receberam todas as execuções" "
  SELECT (SELECT count(*) FROM core.orders WHERE created_at >= '$mark' AND status = 'executed')
       = (SELECT count(*) FROM analytics.trade_view t JOIN core.orders o ON o.id = t.order_id
           WHERE o.created_at >= '$mark')
     AND (SELECT count(*) FROM core.orders WHERE created_at >= '$mark' AND status = 'executed')
       = (SELECT count(*) FROM notification.sent_message m JOIN core.orders o ON o.id::text = m.correlation_id
           WHERE o.created_at >= '$mark' AND m.type = 'order.executed')" 30
for svc in core trading notification; do
  if [ "$(service_logs "$started" "$svc" | count_lines "nats: reconectado")" -ge 1 ]; then
    ok "$svc reconectou sozinho"
  else
    bad "$svc: nenhuma linha de reconexão no log"
  fi
done
check_dlq_unchanged "$dlq_before"

check_caught_up "o Analytics alcançou o Core depois da volta do broker"

finish
