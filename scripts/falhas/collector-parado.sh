#!/usr/bin/env bash
# Collector parado
#
# Provoca: com cotações chegando e uma posição na carteira, o Collector é
#          parado, e depois religado.
# Espera:  - com ele rodando, o valor da carteira acompanha o preço da
#            corretora simulada;
#          - com ele parado, o resto do sistema continua: uma ordem nova é
#            executada, e os resumos seguem respondendo com a última cotação,
#            e com a data dela, que não anda mais;
#          - ao voltar, ele retoma de onde parou, sem publicar a mesma cotação
#            nem a mesma taxa duas vezes.
set -euo pipefail
source "$(dirname "$0")/../lib.sh"
restore_on_exit
SCENARIO="Collector"

# A cotação de BTC que o Analytics tem: "preço|hora".
analytics_quote() {
  sql "SELECT trim_scale(price) || '|' || quoted_at FROM analytics.price_view WHERE symbol = 'BTC'"
}

# quote_moved <cotação anterior>: dá certo quando o Analytics tem uma cotação
# de BTC diferente da anterior.
quote_moved() {
  local now
  now="$(analytics_quote 2>/dev/null || true)"
  [ -n "$now" ] && [ "$now" != "$1" ]
}

# A carteira vale, no Analytics, a posição do Core vezes o preço do Collector.
VALUE_MATCHES="
  SELECT round(pos.quantity * q.price, 2) = round(h.quantity * p.price, 2) AND p.quoted_at = q.quoted_at
    FROM core.position pos
    JOIN core.asset a ON a.id = pos.asset_id AND a.symbol = 'BTC'
    JOIN market.quote_latest q ON q.symbol = a.symbol
    JOIN analytics.holding_view h ON h.account_id = pos.account_id AND h.symbol = a.symbol
    JOIN analytics.price_view p ON p.symbol = a.symbol
   WHERE pos.account_id = '$DEMO_ACCOUNT_ID'"

# Sem cotação nem taxa publicada duas vezes.
NO_DUPLICATES="
  SELECT count(*) = count(DISTINCT (subject, envelope->'payload'->>'symbol', envelope->'payload'->>'quotedAt',
                                    envelope->'payload'->>'index', envelope->'payload'->>'month'))
    FROM market.outbox"

step "Collector: cotações a cada 2 s e uma posição na carteira"
compose_up PRICE_POLL_SECONDS=2
reset_demo
dlq_before="$(stream_messages DLQ)"
place_order "200.00"
require_accepted
wait_status "$ORDER_ID" executed 30 || abort "a compra não foi executada"
wait_until 30 quote_moved "" || abort "nenhuma cotação chegou ao Analytics"
check_market_caught_up "as cotações e as taxas (CDI e IPCA) chegaram ao Analytics"

step "com o Collector rodando, a carteira acompanha o preço"
first="$(analytics_quote)"
if wait_until 15 quote_moved "$first"; then
  ok "a cotação andou: de ${first%%|*} para $(analytics_quote | cut -d'|' -f1)"
else
  bad "a cotação não andou em 15 s"
fi
check_wait "valor da carteira no Analytics = posição do Core x preço do Collector" "$VALUE_MATCHES" 15
api GET /api/analytics/holdings
echo "       carteira pelo Core: R$ $(json_field marketValue) (BTC a R$ $(json_field price), cotação de $(json_field priceAt))"

step "Collector parado"
docker compose stop collector >/dev/null 2>&1
check_market_caught_up "o Analytics tem a última cotação que o Collector publicou"
frozen="$(analytics_quote)"
events_stopped="$(sql "SELECT count(*) FROM market.outbox")"
rates_published="$(sql "SELECT count(*) FROM market.outbox WHERE subject = 'evt.market.rate.updated'")"

place_order "100.00"
require_accepted
if wait_status "$ORDER_ID" executed 30; then
  ok "uma ordem nova foi executada: o Trading Engine fala com a corretora, e não com o Collector"
else
  bad "a ordem não foi executada com o Collector parado"
fi
check_caught_up "contas e carteira do Analytics em dia com o Core"
sleep 6
if [ "$(analytics_quote)" = "$frozen" ]; then
  ok "a cotação ficou parada em ${frozen%%|*}, de ${frozen##*|}"
else
  bad "a cotação mudou com o Collector parado"
fi
api GET /api/analytics/holdings
if [ "$API_HTTP" = "200" ] && [ -n "$(json_field priceAt)" ]; then
  ok "os resumos respondem com o último preço e a data dele: R$ $(json_field price) em $(json_field priceAt)"
else
  bad "GET /api/analytics/holdings respondeu $API_HTTP sem a data da cotação: $API_BODY"
fi
api GET /api/analytics/net-worth
if [ "$API_HTTP" = "200" ]; then
  ok "patrimônio pelo Core: R$ $(json_field total), com cotações de $(json_field pricesAt)"
else
  bad "GET /api/analytics/net-worth respondeu $API_HTTP"
fi

step "Collector de volta"
docker compose start collector >/dev/null 2>&1
if wait_until 30 quote_moved "$frozen"; then
  ok "as cotações voltaram a chegar: BTC a $(analytics_quote | cut -d'|' -f1)"
else
  bad "nenhuma cotação nova depois da volta do Collector"
fi
check_wait "a carteira voltou a acompanhar o preço" "$VALUE_MATCHES" 15

step "conferência"
check "nenhuma cotação e nenhuma taxa publicada duas vezes" "$NO_DUPLICATES"
check "reiniciar não publica as taxas de novo: continuam as $rates_published de antes" "
  SELECT count(*) = $rates_published AND count(*) > 0
    FROM market.outbox WHERE subject = 'evt.market.rate.updated'"
check "o Collector voltou a publicar depois da parada" "
  SELECT count(*) > $events_stopped FROM market.outbox"
check_wait "nada parado na outbox do Collector" "
  SELECT count(*) = 0 FROM market.outbox WHERE published_at IS NULL AND created_at < now() - interval '3 seconds'" 15
check_dlq_unchanged "$dlq_before"

finish
