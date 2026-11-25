#!/usr/bin/env bash
# F4 · Mensagem venenosa
#
# Provoca: um comando com payload que não valida no schema entra na fila do
#          Trading Engine.
# Espera:  ele é tentado 5 vezes e copiado para o stream DLQ, com o motivo nos
#          cabeçalhos. Enquanto isso, a fila não para: uma ordem válida feita
#          logo depois é executada normalmente.
#
# A espera entre as tentativas é reduzida para o cenário caber em segundos.
# O padrão é 1 s, 5 s, 15 s e 30 s; o número de tentativas é o mesmo.
set -euo pipefail
source "$(dirname "$0")/../lib.sh"
restore_on_exit
SCENARIO=F4

step "F4: sistema normal, com a espera entre tentativas reduzida"
compose_up RETRY_BACKOFF_MS=1000,2000,3000,4000
reset_demo
dlq_before="$(stream_messages DLQ)"
executions_before="$(sql "SELECT count(*) FROM trading.execution")"
started="$(now_utc)"

step "comando venenoso: o envelope é válido, o payload não"
poison_id="$(sql "SELECT uuidv7()")"
nats_pub cmd.order.execution.requested 1 <<EOF
{"messageId":"$poison_id","correlationId":"veneno-f4","type":"order.execution.requested","version":1,
 "occurredAt":"2026-11-16T12:00:00Z","payload":{"orderId":"isto-nao-e-um-uuid","side":"comprar"}}
EOF
ok "comando publicado: $poison_id"

step "ordem válida logo em seguida, com o veneno ainda sendo tentado"
place_order "100.00"
require_accepted
id="$ORDER_ID"
if wait_status "$id" executed 20; then
  ok "a ordem válida foi executada: a fila não parou"
else
  bad "a ordem válida não chegou a executed"
fi
if [ "$(service_logs "$started" trading | count_lines "mensagem movida para a DLQ")" = "0" ]; then
  ok "nesse momento o veneno ainda não tinha ido para a DLQ"
else
  echo "       (o veneno já tinha ido para a DLQ quando a ordem terminou)"
fi

step "esperando as 5 tentativas do veneno"
dlq_received() { [ "$(stream_messages DLQ)" = "$((dlq_before + 1))" ]; }
if wait_until 60 dlq_received; then
  ok "o stream DLQ recebeu exatamente uma mensagem"
else
  bad "o stream DLQ deveria ter uma mensagem a mais"
fi

step "conferência"
attempts="$(service_logs "$started" trading | count_lines "nova tentativa agendada")"
if [ "$attempts" = "4" ]; then
  ok "4 novas tentativas agendadas antes da desistência (5 tentativas no total)"
else
  bad "esperadas 4 novas tentativas agendadas, vistas $attempts"
fi
dead="$(nats_cli stream get DLQ --last-for dlq.order.execution.requested 2>/dev/null || true)"
if grep -q "Pwm-Dlq-Attempts: 5" <<<"$dead" && grep -q "$poison_id" <<<"$dead"; then
  ok "a cópia na DLQ é a do veneno, com 5 tentativas e o motivo:"
  echo "       $(grep "Pwm-Dlq-Reason" <<<"$dead" | cut -c1-150)"
else
  bad "a mensagem em dlq.order.execution.requested não é a esperada"
fi
check "o veneno não deixou rastro no banco do Trading Engine" "
  SELECT (SELECT count(*) FROM trading.inbox WHERE message_id = '$poison_id') = 0
     AND (SELECT count(*) FROM trading.execution) = $executions_before + 1"
check_spent "$id"

finish
