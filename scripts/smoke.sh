#!/usr/bin/env bash
# Teste de fumaça do caminho feliz: uma ordem de compra atravessa todos os
# serviços, e o resultado é conferido nos bancos, no S3 e nos logs.
#
# Uso:
#   scripts/smoke.sh           sobe o sistema (corretora sem latência e sem falhas) e testa
#   scripts/smoke.sh --no-up   testa o sistema que já está no ar, como estiver configurado
#
# Sai com código 1 se qualquer conferência falhar.
set -euo pipefail
source "$(dirname "$0")/lib.sh"

AMOUNT="100.00"
MAX_MILLIS=1000
MAX_MEMORY_MIB=400

if [ "${1:-}" != "--no-up" ]; then
  echo "== subindo o sistema (corretora sem latência, sem falhas e com preços simulados)"
  if ! output="$(EXCHANGE_LATENCY_MS=0 EXCHANGE_LATENCY_JITTER_MS=0 EXCHANGE_FAILURE_RATE=0 EXCHANGE_PRICE_FEED=simulated \
                  docker compose up -d --build 2>&1)"; then
    echo "$output" >&2
    exit 1
  fi
fi

echo "== esperando o Core"
wait_core
scripts/seed.sh >/dev/null
if [ "$(sql "SELECT available >= 150 AND reserved = 0 FROM core.cash_balance WHERE account_id = '$DEMO_ACCOUNT_ID'")" != "t" ]; then
  scripts/seed.sh --reset >/dev/null
fi

# Uma primeira ordem, pequena, garante que todos os serviços já estão
# consumindo. Logo depois de subir, um serviço pode ainda estar iniciando, e o
# tempo medido seria o da partida, não o do fluxo.
echo "== ordem de aquecimento"
place_order "10.00"
[ "$ORDER_HTTP" = "202" ] || { echo "POST /api/orders respondeu $ORDER_HTTP; esperado 202" >&2; exit 1; }
wait_status "$ORDER_ID" executed 90
warmup="$ORDER_ID"
wait_sql "SELECT EXISTS (SELECT 1 FROM analytics.trade_view WHERE order_id = '$warmup')
             AND EXISTS (SELECT 1 FROM notification.sent_message WHERE correlation_id = '$warmup')" 60 ||
  { echo "o Analytics ou o Notification não processaram a ordem de aquecimento" >&2; exit 1; }

available_before="$(sql "SELECT available FROM core.cash_balance WHERE account_id = '$DEMO_ACCOUNT_ID'")"
position_before="$(sql "SELECT coalesce((SELECT p.quantity FROM core.position p JOIN core.asset a ON a.id = p.asset_id
                                          WHERE p.account_id = '$DEMO_ACCOUNT_ID' AND a.symbol = 'BTC'), 0)")"

echo "== ordem de compra de R$ $AMOUNT em BTC"
place_order "$AMOUNT"
id="$ORDER_ID"
if [ "$ORDER_HTTP" = "202" ] && [ -n "$id" ]; then
  ok "API assíncrona: POST /api/orders respondeu 202 com o orderId $id"
else
  bad "POST /api/orders respondeu $ORDER_HTTP; esperado 202"
  exit 1
fi

if wait_status "$id" executed 30; then
  ok "a ordem chegou a executed"
else
  bad "a ordem não chegou a executed"
  exit 1
fi

echo "== Core"
check "saldo: o que saiu do disponível é o valor executado mais a taxa, e nada ficou reservado" "
  SELECT $available_before - b.available = o.executed_amount + o.fees AND b.reserved = 0
    FROM core.orders o JOIN core.cash_balance b ON b.account_id = o.account_id
   WHERE o.id = '$id'"
check "posição: aumentou exatamente a quantidade executada" "
  SELECT p.quantity - $position_before = o.executed_quantity
    FROM core.orders o JOIN core.position p ON p.account_id = o.account_id AND p.asset_id = o.asset_id
   WHERE o.id = '$id'"
check "histórico: reserved e depois executed" "
  SELECT string_agg(to_status, ' > ' ORDER BY at, id) = 'reserved > executed'
    FROM core.order_status_history WHERE order_id = '$id'"
check "outbox do Core: nenhuma mensagem pendente" "
  SELECT count(*) = 0 FROM core.outbox WHERE published_at IS NULL"

echo "== Trading Engine"
check "uma única execução registrada, com os mesmos valores do Core" "
  SELECT count(*) = 1 AND bool_and(e.quantity = o.executed_quantity AND e.amount = o.executed_amount AND e.fee = o.fees)
    FROM trading.execution e JOIN core.orders o ON o.id = e.order_id
   WHERE e.order_id = '$id'"
if wait_sql "SELECT note_uploaded_at IS NOT NULL FROM trading.execution WHERE order_id = '$id'" 15 &&
   docker compose run --rm --no-deps --entrypoint aws infra-init \
     s3api head-object --bucket "$NOTES_BUCKET" --key "notes/$id.json" >/dev/null 2>&1; then
  ok "S3: nota de corretagem em s3://$NOTES_BUCKET/notes/$id.json"
else
  bad "S3: a nota notes/$id.json não foi encontrada"
fi

echo "== Analytics"
check_wait "negócio registrado no modelo de leitura" "
  SELECT EXISTS (SELECT 1 FROM analytics.trade_view WHERE order_id = '$id')"
check "carteira do Analytics bate com a posição do Core" "
  SELECT h.quantity = p.quantity
    FROM analytics.holding_view h
    JOIN core.asset a ON a.symbol = h.symbol
    JOIN core.position p ON p.account_id = h.account_id AND p.asset_id = a.id
   WHERE h.account_id = '$DEMO_ACCOUNT_ID' AND h.symbol = 'BTC'"

check_caught_up "contas do Analytics na mesma versão e com o mesmo saldo das do Core" 15
check_market_caught_up
api GET /api/analytics/holdings
if [ "$API_HTTP" = "200" ] && [ -n "$(json_field priceAt)" ] && [ -n "$(json_field marketValueUsd)" ]; then
  ok "BTC a valor de mercado: US$ $(json_field marketValueUsd) (R$ $(json_field marketValue)), com a cotação de $(json_field priceAt)"
else
  bad "GET /api/analytics/holdings respondeu $API_HTTP sem cotação ou sem o valor em dólar: $API_BODY"
fi
api GET /api/analytics/net-worth
if [ "$API_HTTP" = "200" ] && [ -n "$(json_field total)" ]; then
  ok "resumo pelo Core: GET /api/analytics/net-worth respondeu 200, patrimônio de R$ $(json_field total)"
else
  bad "GET /api/analytics/net-worth respondeu $API_HTTP: $API_BODY"
fi

echo "== Painel"
# Redirecionamento do shell, e não "-o /dev/null": ver wait_core em lib.sh.
panel="$(curl -sS "$CORE_URL/" 2>/dev/null || true)"
asset="$(grep -o 'assets/[^"]*\.js' <<<"$panel" | head -1 || true)"
if [ -n "$asset" ] && curl -fsS "$CORE_URL/$asset" >/dev/null 2>&1; then
  ok "o Core serve o painel em $CORE_URL (sem servidor de front): index.html e $asset"
else
  bad "o Core não serviu o painel compilado em $CORE_URL"
fi
if grep -q "$asset" <<<"$(curl -sS "$CORE_URL/ordens" 2>/dev/null || true)" && [ -n "$asset" ]; then
  ok "uma tela (/ordens) recebe o mesmo painel: quem escolhe a tela é o navegador"
else
  bad "/ordens não devolveu o painel"
fi

echo "== Notification"
if wait_sql "SELECT count(*) = 1 FROM notification.sent_message WHERE correlation_id = '$id'" 15; then
  ok "um aviso registrado: $(sql "SELECT body FROM notification.sent_message WHERE correlation_id = '$id'")"
else
  bad "esperado exatamente um aviso para a ordem"
fi

echo "== Logs: o mesmo correlationId em todos os serviços"
for svc in core trading notification analytics; do
  if docker compose logs --no-color --no-log-prefix --since 10m "$svc" 2>/dev/null |
       grep -Eq "\"correlationId\": ?\"$id\""; then
    ok "$svc"
  else
    bad "$svc: nenhuma linha de log com o correlationId $id"
  fi
done

echo "== Estratégia DCA (ADR-037)"
if wait_sql "SELECT count(*) > 0 FROM analytics.price_history_meta WHERE symbol = 'BTC'" 60; then
  ok "histórico diário de BTC no Analytics: $(sql "SELECT count(*) FROM analytics.price_history_view WHERE symbol = 'BTC'") dias, até $(sql "SELECT through FROM analytics.price_history_meta WHERE symbol = 'BTC'")"
else
  bad "o histórico diário de BTC não chegou ao Analytics (Collector → market.history.updated)"
fi
api GET "/api/analytics/strategy/backtest?symbol=BTC&amount=100.00&years=1"
if [ "$API_HTTP" = "200" ] && [ "$(json_field invested)" = "1200.00" ]; then
  ok "backtest de 1 ano: 12 compras de R\$ 100, valeria R\$ $(json_field value) ($(json_field returnPercent)%)"
else
  bad "GET /api/analytics/strategy/backtest respondeu $API_HTTP: $API_BODY"
fi
api_ok POST /api/dca-plans "{\"accountId\":\"$DEMO_ACCOUNT_ID\",\"symbol\":\"BTC\",\"amount\":\"10.00\",\"frequency\":\"monthly\",\"day\":5,\"mode\":\"order\"}"
plan="$(json_field planId)"
api_ok POST "/api/dca-plans/$plan/run"
signal="$(json_field signalId)"
if [ "$(json_field status)" = "pending" ] && [ "$(sql "SELECT count(*) FROM core.orders WHERE origin = 'alert' AND created_at > now() - interval '1 minute'")" = "0" ]; then
  ok "plano no modo compra: a compra espera a aprovação, e nenhuma ordem foi criada"
else
  bad "o sinal do plano deveria esperar a aprovação: $API_BODY"
fi
api_ok POST "/api/dca-signals/$signal/approve"
dca_order="$(json_field orderId)"
if [ "$(json_field status)" = "ordered" ] && wait_status "$dca_order" executed 30; then
  ok "aprovada: o sinal criou a ordem $dca_order, executada pela saga"
else
  bad "a compra aprovada não virou uma ordem executada: $API_BODY"
fi
api POST "/api/dca-signals/$signal/approve"
[ "$API_HTTP" = "409" ] && ok "aprovar de novo responde 409 e não compra de novo" || bad "aprovar de novo respondeu $API_HTTP"
check "a ordem do plano tem origem alert" "
  SELECT origin = 'alert' FROM core.orders WHERE id = '$dca_order'"
check_wait "o sinal e a decisão chegaram ao Analytics (strategy.signal.raised e decided)" "
  SELECT count(*) = 1 FROM analytics.signal_view s
    JOIN analytics.signal_decision_view d USING (signal_id)
   WHERE s.signal_id = '$signal' AND d.order_id = '$dca_order'"
if wait_sql "SELECT count(*) = 2 FROM notification.sent_message WHERE correlation_id = '$signal'" 15; then
  ok "avisos do plano: $(sql "SELECT string_agg(body, ' / ' ORDER BY sent_at) FROM notification.sent_message WHERE correlation_id = '$signal'")"
else
  bad "esperados dois avisos para o sinal do plano (a proposta e a aprovação)"
fi
api GET /api/analytics/strategy/signals
if [ "$API_HTTP" = "200" ] && grep -q "$signal" <<<"$API_BODY"; then
  ok "o alerta aparece com o acerto medido em /api/analytics/strategy/signals"
else
  bad "o sinal não apareceu em /api/analytics/strategy/signals: $API_BODY"
fi
api DELETE "/api/dca-plans/$plan"
[ "$API_HTTP" = "204" ] && ok "plano encerrado" || bad "DELETE /api/dca-plans respondeu $API_HTTP"

echo "== Tempo e memória"
millis="$(sql "SELECT round(extract(epoch FROM (h.at - o.created_at)) * 1000)
                 FROM core.orders o JOIN core.order_status_history h ON h.order_id = o.id AND h.to_status = 'executed'
                WHERE o.id = '$id'")"
if [ "${1:-}" = "--no-up" ]; then
  echo "       da criação a executed: ${millis} ms (com a latência configurada na corretora)"
elif [ "$millis" -lt "$MAX_MILLIS" ]; then
  ok "da criação a executed: ${millis} ms (meta: menos de ${MAX_MILLIS} ms)"
else
  bad "da criação a executed: ${millis} ms (meta: menos de ${MAX_MILLIS} ms)"
fi

# shellcheck disable=SC2046
total="$(docker stats --no-stream --format '{{.Name}} {{.MemUsage}}' $(docker compose ps -q) | sort | awk '
  { v = $2
    if (v ~ /GiB/) { sub(/GiB/, "", v); m = v * 1024 }
    else if (v ~ /MiB/) { sub(/MiB/, "", v); m = v + 0 }
    else if (v ~ /KiB/) { sub(/KiB/, "", v); m = v / 1024 }
    else m = 0
    total += m
    printf "       %-24s %6.1f MiB\n", $1, m > "/dev/stderr" }
  END { printf "%d", total }')"
if [ "$total" -lt "$MAX_MEMORY_MIB" ]; then
  ok "memória total: ${total} MiB (meta: menos de ${MAX_MEMORY_MIB} MiB)"
else
  bad "memória total: ${total} MiB (meta: menos de ${MAX_MEMORY_MIB} MiB)"
fi

echo
if [ "$failures" -eq 0 ]; then
  echo "== caminho feliz OK"
  if [ "${1:-}" != "--no-up" ]; then
    echo "   A corretora ficou sem latência e sem falhas. Para voltar ao .env: docker compose up -d"
  fi
else
  echo "== $failures conferência(s) falharam"
  exit 1
fi
