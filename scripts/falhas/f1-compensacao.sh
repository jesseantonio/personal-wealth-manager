#!/usr/bin/env bash
# F1 · Compensação
#
# Provoca: a corretora falha em todas as chamadas (EXCHANGE_FAILURE_RATE=1).
# Espera:  o Trading Engine tenta 5 vezes e desiste (order.failed); o Core
#          libera o saldo reservado (ordem compensated) e o usuário é avisado.
#
# A espera entre as tentativas é reduzida para o cenário caber em segundos.
# O padrão é 1 s, 5 s, 15 s e 30 s; o número de tentativas é o mesmo.
set -euo pipefail
source "$(dirname "$0")/../lib.sh"
restore_on_exit
SCENARIO=F1

step "F1: corretora falhando em todas as chamadas"
compose_up EXCHANGE_FAILURE_RATE=1 RETRY_BACKOFF_MS=300,600,1200,2400
reset_demo
dlq_before="$(stream_messages DLQ)"

step "ordem de compra de R$ 100.00"
place_order "100.00"
require_accepted
id="$ORDER_ID"
ok "ordem aceita (202), saldo reservado: $id"

wait_status "$id" compensated 60 || abort "a ordem não chegou a compensated"
ok "a ordem terminou em compensated"

step "conferência"
check "saldo liberado: R$ $DEMO_BALANCE disponíveis e nada reservado" "
  SELECT available = $DEMO_BALANCE AND reserved = 0 FROM core.cash_balance WHERE account_id = '$DEMO_ACCOUNT_ID'"
check_history "$id" "reserved > compensated"
check "o Trading Engine desistiu na 5ª tentativa (order.failed: exchange_unavailable)" "
  SELECT count(*) = 1 AND bool_and(envelope->'payload'->>'reason' = 'exchange_unavailable'
                                   AND envelope->'payload'->>'attempts' = '5')
    FROM trading.outbox
   WHERE subject = 'evt.order.failed' AND envelope->>'correlationId' = '$id'"
check "nenhuma execução registrada" "
  SELECT count(*) = 0 FROM trading.execution WHERE order_id = '$id'"
check "o Core publicou order.compensated (motivo: execution_failed)" "
  SELECT count(*) = 1 AND bool_and(published_at IS NOT NULL
                                   AND envelope->'payload'->>'reason' = 'execution_failed'
                                   AND envelope->'payload'->>'releasedAmount' = '100.00')
    FROM core.outbox
   WHERE subject = 'evt.order.compensated' AND envelope->>'correlationId' = '$id'"
check_wait "usuário avisado da falha e do cancelamento" "
  SELECT count(*) FILTER (WHERE type = 'order.failed') = 1
     AND count(*) FILTER (WHERE type = 'order.compensated') = 1
    FROM notification.sent_message WHERE correlation_id = '$id'"
show_notice "$id" order.compensated
check_caught_up "o saldo liberado chegou ao Analytics: mesma versão e mesmo saldo do Core"
check_dlq_unchanged "$dlq_before" "nada foi para a DLQ: desistir da ordem é um resultado, não uma mensagem morta"

finish
