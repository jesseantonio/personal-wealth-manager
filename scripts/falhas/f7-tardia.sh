#!/usr/bin/env bash
# F7 · Resposta tardia
#
# Provoca: a corretora leva 8 s para executar, e o prazo da ordem é de 5 s.
# Espera:  o prazo vence e o Core libera o saldo (compensated). A corretora
#          executa a compra assim mesmo. Quando o Trading Engine descobre a
#          execução, publica o order.executed atrasado; o Core não mexe no
#          saldo e pede o estorno; o Trading Engine vende a mesma quantidade
#          ao preço do momento, e a diferença fica registrada na ordem
#          (reversed). Nenhum saldo fica preso e nenhuma compra fica órfã.
#
# Leva cerca de meio minuto: o estorno também passa pela corretora lenta.
set -euo pipefail
source "$(dirname "$0")/../lib.sh"
restore_on_exit
SCENARIO=F7

# A quantidade de BTC na posição do Core (0 se a conta ainda não tem posição).
position_sql="coalesce((SELECT p.quantity $(position_from BTC)), 0)"

step "F7: corretora com 8 s de latência, prazo da ordem de 5 s"
compose_up EXCHANGE_LATENCY_MS=8000 EXCHANGE_HTTP_TIMEOUT_MS=3000 ORDER_TIMEOUT_SECONDS=5
reset_demo
position_before="$(sql "SELECT $position_sql")"

step "ordem de compra de R$ 100.00"
place_order "100.00"
require_accepted
id="$ORDER_ID"

wait_status "$id" compensated 20 || abort "a ordem não foi compensada pelo prazo"
ok "o prazo venceu: ordem compensated"
check "saldo liberado na compensação: R$ $DEMO_BALANCE disponíveis, nada reservado" "
  SELECT available = $DEMO_BALANCE AND reserved = 0 FROM core.cash_balance WHERE account_id = '$DEMO_ACCOUNT_ID'"

echo "       esperando a execução atrasada e o estorno..."
wait_status "$id" reversed 90 || abort "a ordem não chegou a reversed"
ok "a execução chegou atrasada e foi desfeita: ordem reversed"

step "conferência"
check_history "$id" "reserved > compensated > reversal_requested > reversed"
check "a compensação foi pelo prazo" "
  SELECT envelope->'payload'->>'reason' = 'timeout' FROM core.outbox
   WHERE subject = 'evt.order.compensated' AND envelope->>'correlationId' = '$id'"
check "a corretora executou a compra e o estorno, uma vez cada" "
  SELECT (SELECT count(*) FROM trading.execution WHERE order_id = '$id') = 1
     AND (SELECT count(*) FROM trading.reversal WHERE order_id = '$id' AND side = 'sell') = 1"
check "o estorno vendeu exatamente a quantidade comprada" "
  SELECT r.quantity = e.quantity FROM trading.execution e JOIN trading.reversal r USING (order_id)
   WHERE e.order_id = '$id'"
check "a diferença está registrada na ordem, igual à do Trading Engine" "
  SELECT o.reversal_result IS NOT NULL AND o.reversal_result = r.result
     AND r.result = (r.amount - r.fee) - (e.amount + e.fee)
    FROM core.orders o JOIN trading.reversal r ON r.order_id = o.id JOIN trading.execution e ON e.order_id = o.id
   WHERE o.id = '$id'"
echo "       resultado do estorno: R$ $(sql "SELECT reversal_result FROM core.orders WHERE id = '$id'") (as duas taxas, mais a variação do preço)"
check "saldo e posição do Core como antes da ordem" "
  SELECT b.available = $DEMO_BALANCE AND b.reserved = 0 AND $position_sql = $position_before
    FROM core.cash_balance b WHERE b.account_id = '$DEMO_ACCOUNT_ID'"
check_wait "Analytics: o negócio atrasado entrou e saiu da carteira, que bate com o Core" "
  SELECT (SELECT reversed_at IS NOT NULL FROM analytics.trade_view WHERE order_id = '$id')
     AND coalesce((SELECT quantity FROM analytics.holding_view
                    WHERE account_id = '$DEMO_ACCOUNT_ID' AND symbol = 'BTC'), 0) = $position_before" 30
check_wait "usuário avisado do cancelamento e do estorno" "
  SELECT count(*) FILTER (WHERE type = 'order.compensated') = 1
     AND count(*) FILTER (WHERE type = 'order.reversed') = 1
    FROM notification.sent_message WHERE correlation_id = '$id'" 30
show_notice "$id" order.reversed
check_caught_up "contas do Analytics iguais às do Core depois da compensação e do estorno"

finish
