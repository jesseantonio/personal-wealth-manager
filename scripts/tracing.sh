#!/usr/bin/env bash
# Liga o tracing (ADR-016 e ADR-038) e prova que ele funciona: sobe o Jaeger,
# faz os serviços mandarem os spans para ele, faz uma ordem e confere, na API
# do Jaeger, que a ordem virou um único trace atravessando Core, NATS,
# Trading Engine, corretora simulada, Analytics e Notification.
#
#   scripts/tracing.sh             liga, confere e deixa ligado (tela em http://127.0.0.1:16686)
#   scripts/tracing.sh --desligar  os serviços param de mandar spans, e o Jaeger para
#
# A ordem é de R$ 10 na corretora de demonstração (scripts/seed.sh), no perfil
# Principal. Os dados de outros perfis não são tocados.
set -euo pipefail
source "$(dirname "$0")/lib.sh"
SCENARIO="Tracing"
JAEGER_URL="http://127.0.0.1:${JAEGER_PORT:-16686}"
ENDPOINT="http://jaeger:4318"

if [ "${1:-}" = "--desligar" ]; then
  step "desligando o tracing"
  # Sem a variável, os serviços voltam a só propagar o traceparent, sem exportar.
  OTEL_EXPORTER_OTLP_ENDPOINT= docker compose up -d >/dev/null 2>&1
  docker compose --profile tracing stop jaeger >/dev/null 2>&1
  wait_ready
  ok "serviços sem exportar spans, e o Jaeger parado"
  finish
fi

step "ligando o Jaeger e os serviços com OTEL_EXPORTER_OTLP_ENDPOINT=$ENDPOINT"
OTEL_EXPORTER_OTLP_ENDPOINT="$ENDPOINT" docker compose --profile tracing up -d >/dev/null 2>&1
wait_ready
# Redirecionamento do shell, e não "-o /dev/null": ver wait_core em lib.sh.
jaeger_up() { curl -fsS "$JAEGER_URL/api/v3/services" >/dev/null 2>&1; }
wait_until 30 jaeger_up ||
  abort "o Jaeger não respondeu em $JAEGER_URL"
ok "Jaeger no ar: $JAEGER_URL"
scripts/seed.sh >/dev/null

step "uma ordem de compra de R\$ 10 em BTC"
mark="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
place_order "10.00"
require_accepted
wait_status "$ORDER_ID" executed 60 || abort "a ordem $ORDER_ID não foi executada"
ok "ordem $ORDER_ID executada"

step "o trace da ordem no Jaeger"
# Os spans chegam em lote, alguns segundos depois. O trace da ordem é o que
# tem o span da execução na corretora: procura entre os do Trading Engine.
expected="core trading exchange-sim analytics notification"
found=""
for _ in $(seq 1 30); do
  # A API v3 do Jaeger devolve os spans no formato OTLP, agrupados por serviço.
  until="$(date -u -d '+1 minute' +%Y-%m-%dT%H:%M:%SZ)"
  found="$(curl -fsS -G "$JAEGER_URL/api/v3/traces"       --data-urlencode "query.service_name=trading"       --data-urlencode "query.start_time_min=$mark"       --data-urlencode "query.start_time_max=$until"       --data-urlencode "query.search_depth=20" 2>/dev/null |
    python -c '
import json, sys
traces = {}
for rs in json.load(sys.stdin).get("result", {}).get("resourceSpans", []):
    attrs = {a["key"]: a["value"].get("stringValue") for a in rs["resource"]["attributes"]}
    for scope in rs.get("scopeSpans", []):
        for span in scope.get("spans", []):
            t = traces.setdefault(span["traceId"], [set(), 0])
            t[0].add(attrs.get("service.name"))
            t[1] += 1
if traces:
    trace, (services, spans) = max(traces.items(), key=lambda kv: (len(kv[1][0]), kv[1][1]))
    print(trace, spans, " ".join(sorted(s for s in services if s)))
' 2>/dev/null || true)"
  missing=""
  for svc in $expected; do
    grep -qw -- "$svc" <<<"${found#* * }" || missing="$missing $svc"
  done
  [ -n "$found" ] && [ -z "$missing" ] && break
  sleep 1
done
if [ -n "$found" ] && [ -z "$missing" ]; then
  read -r trace spans services <<<"$found"
  ok "um único trace, com $spans spans, atravessando: ${found#* * }"
  echo "       $JAEGER_URL/trace/$trace"
else
  bad "o trace da ordem não passou por:${missing:- nenhum trace encontrado} (achado: ${found:-nada})"
fi

finish
