#!/usr/bin/env bash
# Reconstrução do modelo de leitura (CQRS)
#
# Provoca: depois de um pouco de movimento (contas, lançamentos, transferência,
#          saldo informado, compras, venda, cotações e taxas), o schema do
#          Analytics é apagado inteiro, junto com os consumidores dele no NATS.
# Espera:  ao subir de novo, o Analytics relê o stream EVT desde o início e
#          monta exatamente as mesmas visões, linha por linha. É a prova de
#          que o modelo de leitura depende só dos eventos: nenhum dado dele
#          vem de outro lugar.
#
# Não rode no sistema principal depois de dias de uso: o stream guarda os
# eventos por 7 dias, e o que já saiu dele não volta. O script confere isso
# antes de apagar qualquer coisa.
set -euo pipefail
source "$(dirname "$0")/../lib.sh"
restore_on_exit
SCENARIO="Reconstrução"

# dump_views: todas as visões, em texto e em ordem fixa. Só fica de fora a
# hora em que a carteira foi atualizada, que é a do processamento.
dump_views() {
  sql "
    SELECT 'account_view', account_id, name, institution, type, currency, profile_id, available, reserved, balance, version, updated_at
      FROM analytics.account_view ORDER BY account_id;
    SELECT 'account_balance_daily', account_id, day, balance, version
      FROM analytics.account_balance_daily ORDER BY account_id, day;
    SELECT 'account_balance_version', account_id, version, balance, reason, day
      FROM analytics.account_balance_version ORDER BY account_id, version;
    SELECT 'transaction_view', transaction_id, account_id, account_version, occurred_on
      FROM analytics.transaction_view ORDER BY transaction_id;
    SELECT 'trade_view', order_id, account_id, symbol, side, quantity, price, amount, fee, executed_at, executed_on,
           invested_delta, reversed_at, reversed_on, reversal_result
      FROM analytics.trade_view ORDER BY order_id;
    SELECT 'holding_view', account_id, symbol, quantity, invested, avg_cost
      FROM analytics.holding_view ORDER BY account_id, symbol;
    SELECT 'spending_monthly', month, kind, category, account_id, total, entries
      FROM analytics.spending_monthly ORDER BY month, kind, category, account_id;
    SELECT 'price_view', symbol, price, currency, source, quoted_at
      FROM analytics.price_view ORDER BY symbol;
    SELECT 'price_daily_view', symbol, day, close, quoted_at
      FROM analytics.price_daily_view ORDER BY symbol, day;
    SELECT 'price_hourly_view', symbol, hour, close, quoted_at
      FROM analytics.price_hourly_view ORDER BY symbol, hour;
    SELECT 'index_rate_view', index_name, month, rate, source, collected_at
      FROM analytics.index_rate_view ORDER BY index_name, month;
    SELECT 'net_worth_daily', day, cash, invested, market_value, market_value_usd, total
      FROM analytics.net_worth_daily ORDER BY day;
    SELECT 'price_history_meta', symbol, source, first_day, through
      FROM analytics.price_history_meta ORDER BY symbol;
    SELECT 'price_history_view', symbol, count(*), sum(close), min(day), max(day)
      FROM analytics.price_history_view GROUP BY symbol ORDER BY symbol;
    SELECT 'signal_view', signal_id, plan_id, account_id, symbol, amount, due_on, mode, status, order_id, raised_at
      FROM analytics.signal_view ORDER BY signal_id;
    SELECT 'signal_decision_view', signal_id, status, order_id, decided_at
      FROM analytics.signal_decision_view ORDER BY signal_id;"
}

step "Reconstrução: um pouco de movimento"
compose_up
reset_demo
dlq_before="$(stream_messages DLQ)"

api_ok POST /api/accounts '{"name":"FGTS","institution":"Caixa","type":"fgts"}'
fgts="$(json_field accountId)"
api_ok POST /api/accounts '{"name":"Cartão","institution":"Banco de demonstração","type":"credit_card","creditLimit":"2000.00"}'
card="$(json_field accountId)"
api_ok POST "/api/accounts/$fgts/snapshots" '{"balance":"18000.00","asOf":"2026-10-31"}'
api_ok POST "/api/accounts/$fgts/snapshots" "{\"balance\":\"18450.32\",\"asOf\":\"$(today)\"}"
entry "$DEMO_CHECKING_ID" income "5000.00" "salário"
entry "$DEMO_CHECKING_ID" expense "1500.00" "moradia"
entry "$card" expense "59.90" "mercado"
entry "$card" expense "120.10" "mercado"
entry "$card" expense "35.00" "transporte"
transfer "$DEMO_CHECKING_ID" "$card" "100.00" "pagamento da fatura"
ok "2 contas novas, 2 saldos informados, 5 lançamentos e 1 transferência"

place_order "200.00"
require_accepted
wait_status "$ORDER_ID" executed 30 || abort "a compra de BTC não foi executada"
place_order "150.00" ETH
require_accepted
wait_status "$ORDER_ID" executed 30 || abort "a compra de ETH não foi executada"
half="$(sql "SELECT trim_scale(trunc(p.quantity / 2, 8)) $(position_from BTC)")"
place_sell "$half"
require_accepted
wait_status "$ORDER_ID" executed 30 || abort "a venda de BTC não foi executada"
ok "2 compras e 1 venda executadas"

# Um plano DCA no modo compra, rodado agora e dispensado: o sinal e a decisão
# também são remontados (ADR-037).
api_ok POST /api/dca-plans "{\"accountId\":\"$DEMO_ACCOUNT_ID\",\"symbol\":\"BTC\",\"amount\":\"50.00\",\"frequency\":\"weekly\",\"day\":1,\"mode\":\"order\"}"
api_ok POST "/api/dca-plans/$(json_field planId)/run"
api_ok POST "/api/dca-signals/$(json_field signalId)/dismiss"
wait_sql "SELECT count(*) = 1 FROM analytics.signal_decision_view" 30 || abort "o sinal do plano DCA não chegou ao Analytics"
wait_sql "SELECT count(*) = 2 FROM analytics.price_history_meta" 60 || abort "o histórico diário não chegou ao Analytics"
ok "1 plano DCA com 1 compra proposta e dispensada, e o histórico diário de BTC e ETH"

# O Collector para aqui: com cotações novas chegando a cada poucos segundos, o
# "antes" e o "depois" nunca seriam do mesmo instante.
docker compose stop collector >/dev/null 2>&1
wait_sql "SELECT count(*) = 0 FROM market.outbox WHERE published_at IS NULL" 30 ||
  abort "o Collector parou com cotações ainda por publicar"
wait_until 30 analytics_caught_up && wait_until 30 market_caught_up ||
  abort "o Analytics não alcançou o Core e o Collector antes da reconstrução"
before="$(dump_views)"
events_before="$(sql "SELECT count(*) FROM analytics.inbox")"
ok "modelo de leitura em dia: $(grep -c . <<<"$before") linhas nas visões, montadas por $events_before eventos"

# O que saiu do stream não volta: sem todos os eventos, reconstruir perderia dados.
step "o modelo de leitura é apagado, e o Analytics relê o stream EVT desde o início"
rebuild_analytics
check_caught_up "o Analytics alcançou o Core de novo" 60
check_market_caught_up "e tem de novo as cotações e as taxas do Collector" 60

step "conferência"
after="$(dump_views)"
if [ "$before" = "$after" ]; then
  ok "as visões reconstruídas são idênticas às de antes: $(grep -c . <<<"$after") linhas"
else
  bad "as visões reconstruídas são diferentes das de antes:"
  diff <(echo "$before") <(echo "$after") | head -20 || true
fi
check "os mesmos $events_before eventos foram aplicados, cada um uma vez" "
  SELECT count(*) = $events_before FROM analytics.inbox"
check_dlq_unchanged "$dlq_before"

finish
