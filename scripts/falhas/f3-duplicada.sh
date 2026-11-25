#!/usr/bin/env bash
# F3 · Mensagem duplicada
#
# Provoca: as mensagens de uma ordem já executada são publicadas de novo, 5
#          vezes cada: o comando (order.execution.requested) e o evento
#          (order.executed, nas versões 1 e 2, ADR-038), com o mesmo messageId.
# Espera:  um único efeito. Há duas camadas de proteção, e o cenário passa
#          pelas duas:
#            1. o broker descarta a publicação repetida (cabeçalho Nats-Msg-Id);
#            2. sem o cabeçalho, o broker aceita as cópias, e é a inbox de cada
#               serviço que descarta (messageId já processado).
set -euo pipefail
source "$(dirname "$0")/../lib.sh"
restore_on_exit
SCENARIO=F3

step "F3: uma ordem executada normalmente"
compose_up
# O Collector fica parado neste cenário: as cotações dele entram no stream EVT
# a cada poucos segundos, e a conferência das cópias conta as mensagens do stream.
docker compose stop collector >/dev/null 2>&1
reset_demo
place_order "100.00"
require_accepted
id="$ORDER_ID"
wait_status "$id" executed 30 || abort "a ordem não chegou a executed"
wait_sql "SELECT EXISTS (SELECT 1 FROM analytics.trade_view WHERE order_id = '$id')
             AND EXISTS (SELECT 1 FROM notification.sent_message WHERE correlation_id = '$id')
             AND (SELECT note_uploaded_at IS NOT NULL FROM trading.execution WHERE order_id = '$id')
             AND (SELECT count(*) FROM core.outbox WHERE published_at IS NULL) = 0
             AND (SELECT count(*) FROM market.outbox WHERE published_at IS NULL) = 0" 30 ||
  abort "os serviços não terminaram de processar a ordem"
# Nada mais vai entrar nos streams por conta desta ordem: a contagem das
# cópias, logo abaixo, parte de um número parado.
ok "ordem executada: $id"

# As mensagens originais, como ficaram guardadas na outbox de quem publicou:
# o id e, depois do espaço, o envelope.
read -r command_id command <<<"$(sql "SELECT id || ' ' || envelope FROM core.outbox
   WHERE subject = 'cmd.order.execution.requested' AND envelope->>'correlationId' = '$id'")" || true
read -r event_id event <<<"$(sql "SELECT id || ' ' || envelope FROM trading.outbox
   WHERE subject = 'evt.order.executed' AND envelope->>'correlationId' = '$id'")" || true
# A v2 do mesmo evento, que o Notification lê (ADR-038).
read -r event2_id event2 <<<"$(sql "SELECT id || ' ' || envelope FROM trading.outbox
   WHERE subject = 'evt.order.executed.v2' AND envelope->>'correlationId' = '$id'")" || true
[ -n "${command:-}" ] && [ -n "${event:-}" ] && [ -n "${event2:-}" ] ||
  abort "as mensagens da ordem não estão nas outboxes"
balance_before="$(sql "SELECT available || ' / ' || reserved || ' / ' || version FROM core.cash_balance WHERE account_id = '$DEMO_ACCOUNT_ID'")"

started="$(now_utc)"
step "camada 1: 5 cópias de cada mensagem com o mesmo Nats-Msg-Id"
cmd_seq="$(stream_last_seq CMD)"; evt_seq="$(stream_last_seq EVT)"
nats_pub cmd.order.execution.requested 5 "$command_id" <<<"$command"
nats_pub evt.order.executed 5 "$event_id" <<<"$event"
nats_pub evt.order.executed.v2 5 "$event2_id" <<<"$event2"
if [ "$(stream_last_seq CMD)" = "$cmd_seq" ] && [ "$(stream_last_seq EVT)" = "$evt_seq" ]; then
  ok "o broker descartou as 15 publicações repetidas: nenhuma entrou nos streams"
else
  bad "o broker aceitou publicações com Nats-Msg-Id repetido"
fi

step "camada 2: 5 cópias de cada mensagem sem o cabeçalho (o broker aceita)"
nats_pub cmd.order.execution.requested 5 <<<"$command"
nats_pub evt.order.executed 5 <<<"$event"
nats_pub evt.order.executed.v2 5 <<<"$event2"
if [ "$(stream_last_seq EVT)" = "$((evt_seq + 10))" ]; then
  ok "as cópias entraram nos streams e foram entregues aos consumidores"
else
  bad "as cópias não entraram no stream EVT"
fi

# ignored <serviço>: quantas cópias a inbox do serviço ignorou. O Trading
# Engine recebe o comando; o Notification, a v2 do evento; os outros, a v1.
ignored() {
  local message_id="$event_id"
  [ "$1" = "trading" ] && message_id="$command_id"
  [ "$1" = "notification" ] && message_id="$event2_id"
  service_logs "$started" "$1" | count_lines "$message_id" "mensagem repetida ignorada"
}
all_ignored() {
  local svc
  for svc in trading core notification analytics; do
    [ "$(ignored "$svc")" -ge 5 ] || return 1
  done
}
# Espera cada consumidor ver as 5 cópias antes de conferir.
wait_until 30 all_ignored || true
for svc in trading core notification analytics; do
  n="$(ignored "$svc")"
  if [ "$n" -ge 5 ]; then
    ok "$svc: a inbox ignorou as cópias ($n linhas \"mensagem repetida ignorada\")"
  else
    bad "$svc: esperadas 5 cópias ignoradas pela inbox, vistas $n"
  fi
done

step "conferência: um único efeito"
check "uma única execução na corretora" "
  SELECT count(*) = 1 FROM trading.execution WHERE order_id = '$id'"
check "saldo e versão da conta iguais aos de antes das cópias" "
  SELECT available || ' / ' || reserved || ' / ' || version = '$balance_before'
    FROM core.cash_balance WHERE account_id = '$DEMO_ACCOUNT_ID'"
check_history "$id" "reserved > executed"
check "um único negócio no Analytics e um único aviso" "
  SELECT (SELECT count(*) FROM analytics.trade_view WHERE order_id = '$id') = 1
     AND (SELECT count(*) FROM notification.sent_message WHERE correlation_id = '$id') = 1"
check "um único order.executed publicado em cada versão (v1 e v2)" "
  SELECT (SELECT count(*) FROM trading.outbox
           WHERE subject = 'evt.order.executed' AND envelope->>'correlationId' = '$id') = 1
     AND (SELECT count(*) FROM trading.outbox
           WHERE subject = 'evt.order.executed.v2' AND envelope->>'correlationId' = '$id') = 1"

finish
