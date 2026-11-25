#!/usr/bin/env bash
# Venda · compensação e corrida pela quantidade
#
# É o F1 e o F5 do lado da venda, onde o recurso escasso é a quantidade do
# ativo, e não o saldo.
#
# Compensação: com a corretora falhando, uma venda é compensada e a quantidade
#              reservada volta para a posição.
# Corrida:     20 vendas ao mesmo tempo, cada uma de um décimo da posição.
#              Exatamente 10 respostas 202 e 10 respostas 409. A posição nunca
#              fica negativa e o saldo recebe o valor das 10 vendas, menos as
#              taxas.
set -euo pipefail
source "$(dirname "$0")/../lib.sh"
restore_on_exit
SCENARIO=Venda

SYMBOL="ETH"
# O FROM e o WHERE da posição da conta neste ativo.
from_position="$(position_from "$SYMBOL")"

step "Venda: uma posição em $SYMBOL para vender"
compose_up
reset_demo
place_order "500.00" "$SYMBOL"
require_accepted
wait_status "$ORDER_ID" executed 30 || abort "a compra não foi executada"
wait_sql "SELECT EXISTS (SELECT 1 FROM analytics.trade_view WHERE order_id = '$ORDER_ID')" 30 || true
position="$(sql "SELECT trim_scale(p.quantity) $from_position")"
ok "posição de $position $SYMBOL"

# ---------- Compensação ----------

step "compensação: corretora falhando em todas as chamadas"
compose_up EXCHANGE_FAILURE_RATE=1 RETRY_BACKOFF_MS=300,600,1200,2400
half="$(sql "SELECT trim_scale(trunc($position / 2, 8))")"
place_sell "$half" "$SYMBOL"
require_accepted
id="$ORDER_ID"
check "a venda de $half $SYMBOL reservou a quantidade na posição" "
  SELECT p.reserved_quantity = $half AND p.quantity = $position - $half $from_position"
if wait_status "$id" compensated 60; then
  ok "a venda terminou em compensated"
else
  bad "a venda não chegou a compensated"
fi
check "a quantidade reservada voltou para a posição" "
  SELECT p.quantity = $position AND p.reserved_quantity = 0 $from_position"
check "order.compensated informa a quantidade devolvida" "
  SELECT (envelope->'payload'->>'releasedQuantity')::numeric = $half
     AND envelope->'payload'->>'side' = 'sell'
    FROM core.outbox WHERE subject = 'evt.order.compensated' AND envelope->>'correlationId' = '$id'"
check_wait "usuário avisado" "
  SELECT count(*) = 1 FROM notification.sent_message
   WHERE correlation_id = '$id' AND type = 'order.compensated'" 30
show_notice "$id" order.compensated

# ---------- Corrida ----------

step "corrida: corretora lenta (3 s), para a reserva poder ser vista"
compose_up EXCHANGE_LATENCY_MS=3000
# Um décimo da posição, arredondado para baixo: cabem exatamente 10 vendas.
quantity="$(sql "SELECT trim_scale(trunc($position / 10, 8))")"
cash_before="$(sql "SELECT available FROM core.cash_balance WHERE account_id = '$DEMO_ACCOUNT_ID'")"
mark="$(sql "SELECT now()")"

step "20 vendas de $quantity $SYMBOL ao mesmo tempo"
responses="$(burst 20 "$(sell_body "$quantity" "$SYMBOL")")"
if [ "$(tr '\n' ';' <<<"$responses")" = "10 202;10 409;" ]; then
  ok "exatamente 10 respostas 202 e 10 respostas 409"
else
  bad "respostas inesperadas: $(tr '\n' ';' <<<"$responses")"
fi

step "logo depois da rajada"
# Numa máquina lenta, a rajada pode levar mais que os 3 s da corretora, e uma
# venda já ter sido executada quando a conferência chega. Por isso a conta é
# feita numa leitura só: o que ainda está reservado mais o que já foi vendido
# são exatamente as 10 vendas.
check "10 vendas tiraram a quantidade da posição, que não ficou negativa" "
  SELECT p.quantity = $position - 10 * $quantity AND p.quantity >= 0
     AND p.reserved_quantity + coalesce((SELECT sum(o.quantity) FROM core.orders o
                                          WHERE o.created_at >= '$mark' AND o.status = 'executed'), 0)
         = 10 * $quantity
    $from_position"
check "ordens: 10 aceitas e 10 recusadas por falta de quantidade" "
  SELECT count(*) FILTER (WHERE status <> 'rejected') = 10
     AND count(*) FILTER (WHERE status = 'rejected' AND failure_reason = 'insufficient_position') = 10
    FROM core.orders WHERE created_at >= '$mark'"

step "esperando as 10 vendas serem executadas"
wait_settled "$mark" || bad "ainda há vendas reservadas"

step "conferência"
check "10 vendas executadas na corretora, uma por ordem" "
  SELECT count(*) = 10 AND count(DISTINCT e.order_id) = 10 AND bool_and(e.side = 'sell' AND e.quantity = $quantity)
    FROM trading.execution e JOIN core.orders o ON o.id = e.order_id WHERE o.created_at >= '$mark'"
check "posição: saiu exatamente o que foi vendido, e nada ficou reservado" "
  SELECT p.quantity = $position - 10 * $quantity AND p.reserved_quantity = 0 $from_position"
check "saldo: entrou o valor das 10 vendas, menos as taxas" "
  SELECT b.available = $cash_before + sum(o.executed_amount - o.fees)
    FROM core.orders o JOIN core.cash_balance b ON b.account_id = o.account_id
   WHERE o.created_at >= '$mark' AND o.status = 'executed'
   GROUP BY b.available"
check_wait "a carteira do Analytics bate com a posição do Core" "
  SELECT h.quantity = (SELECT p.quantity $from_position) FROM analytics.holding_view h
   WHERE h.account_id = '$DEMO_ACCOUNT_ID' AND h.symbol = '$SYMBOL'" 30

check_caught_up

finish
