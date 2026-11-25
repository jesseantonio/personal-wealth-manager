#!/usr/bin/env bash
# Funções comuns dos scripts que exercitam o sistema em execução (seed, smoke
# e os cenários de falha). Use com: source "$(dirname "$0")/lib.sh"
#
# Os scripts conferem o resultado direto nos bancos, com o usuário
# administrador do Postgres, dentro do contêiner. Nenhuma porta é publicada
# além da do Core.

cd "$(dirname "${BASH_SOURCE[0]}")/.."
export MSYS_NO_PATHCONV=1

if [ ! -f .env ]; then
  echo "Crie o .env antes: cp .env.example .env" >&2
  exit 1
fi

# Lê uma variável do .env (que pode ter BOM ou CRLF no Windows).
env_value() {
  { grep -E "^$1=" .env || true; } | head -1 | cut -d= -f2- | tr -d '\r'
}

PROJECT="${COMPOSE_PROJECT_NAME:-pwm}"
CORE_PORT="${CORE_PORT:-$(env_value CORE_PORT)}"
CORE_URL="http://127.0.0.1:${CORE_PORT:-18080}"
NOTES_BUCKET="${NOTES_BUCKET:-$(env_value NOTES_BUCKET)}"
NOTES_BUCKET="${NOTES_BUCKET:-pwm-notes}"

# Conta de corretora de demonstração, criada por scripts/seed.sh, e o saldo
# com que ela começa (e para o qual "seed.sh --reset" volta).
DEMO_ACCOUNT_ID="0193a1c4-0000-7000-8000-00000000000a"
DEMO_BALANCE="1000.00"
# Conta corrente de demonstração: é de onde vem, por transferência, o dinheiro
# da corretora, e para onde ele volta.
DEMO_CHECKING_ID="0193a1c4-0000-7000-8000-00000000000c"
DEMO_CHECKING_BALANCE="100000.00"

# Os serviços que precisam estar prontos para uma ordem atravessar o sistema.
SERVICES="core collector trading notification exchange-sim analytics"

# ---------- Resultado ----------

failures=0
ok()   { echo "OK     $*"; }
bad()  { echo "FALHA  $*"; failures=$((failures + 1)); }
step() { echo "== $*"; }

# finish: imprime o resultado do cenário e sai com 0 ou 1. O nome vem de
# SCENARIO, que cada script define uma vez no começo.
finish() {
  local name="${1:-${SCENARIO:-$(basename "$0" .sh)}}"
  echo
  if [ "$failures" -eq 0 ]; then
    echo "== $name: OK"
    exit 0
  fi
  echo "== $name: $failures conferência(s) falharam"
  exit 1
}

# abort "<o que deu errado>": registra a falha e encerra o cenário. Para
# quando não faz sentido continuar (a ordem nem foi aceita, por exemplo).
abort() {
  bad "$1"
  finish
}

# ---------- Banco ----------

# sql "<consulta>": roda no banco pwm e devolve o resultado sem formatação.
# Usa "docker exec" direto no contêiner, bem mais rápido que "docker compose
# exec" quando o script faz dezenas de consultas.
sql() {
  docker exec -i "$PROJECT-postgres-1" psql -U postgres -d pwm -qAt -v ON_ERROR_STOP=1 -c "$1"
}

# sql_true "<consulta>": dá certo se a consulta devolve t.
sql_true() {
  [ "$(sql "$1" 2>/dev/null || true)" = "t" ]
}

# check "<descrição>" "<consulta que devolve t ou f>"
check() {
  local result
  result="$(sql "$2" 2>&1 || true)"
  if [ "$result" = "t" ]; then ok "$1"; else bad "$1 (resultado: ${result:-vazio})"; fi
}

# wait_until <segundos> <comando...>: repete o comando até ele dar certo.
# Devolve 1 se o tempo acabar antes.
wait_until() {
  local deadline=$((SECONDS + $1))
  shift
  while :; do
    "$@" && return 0
    [ "$SECONDS" -ge "$deadline" ] && return 1
    sleep 0.3
  done
}

# wait_sql "<consulta que devolve t ou f>" [segundos]: espera a consulta dar t.
wait_sql() {
  wait_until "${2:-15}" sql_true "$1"
}

# check_wait "<descrição>" "<consulta que devolve t ou f>" [segundos]
# Como check, mas espera a consulta dar t: serve para o que chega por evento.
check_wait() {
  if wait_sql "$2" "${3:-15}"; then ok "$1"; else bad "$1"; fi
}

# position_from <símbolo>: o FROM e o WHERE da posição da conta de demonstração
# num ativo, para montar consultas: "SELECT p.quantity $(position_from BTC)".
position_from() {
  echo "FROM core.position p JOIN core.asset a ON a.id = p.asset_id
        WHERE p.account_id = '$DEMO_ACCOUNT_ID' AND a.symbol = '$1'"
}

# wait_settled <marca> [segundos]: espera não haver mais ordem reservada entre
# as criadas a partir da marca (um "SELECT now()" guardado antes).
wait_settled() {
  wait_sql "SELECT count(*) = 0 FROM core.orders WHERE created_at >= '$1' AND status = 'reserved'" "${2:-90}"
}

# check_history <id> "<a > b > c>": o histórico de estados da ordem, na ordem.
check_history() {
  check "histórico: $2" "
    SELECT string_agg(to_status, ' > ' ORDER BY at, id) = '$2'
      FROM core.order_status_history WHERE order_id = '$1'"
}

# check_spent <id>: numa conta que começou com DEMO_BALANCE e só teve esta
# compra, saiu do saldo exatamente o que ela custou, e nada ficou reservado.
check_spent() {
  check "saldo baixado uma única vez, e nada ficou reservado" "
    SELECT $DEMO_BALANCE - b.available = o.executed_amount + o.fees AND b.reserved = 0
      FROM core.orders o JOIN core.cash_balance b ON b.account_id = o.account_id
     WHERE o.id = '$1'"
}

# show_notice <id> <tipo>: mostra o aviso que o usuário recebeu.
show_notice() {
  echo "       $(sql "SELECT body FROM notification.sent_message WHERE correlation_id = '$1' AND type = '$2'")"
}

# ---------- Sistema ----------

# compose_up [VAR=valor ...] [-- argumentos do "docker compose up"]
# Sobe o sistema com as variáveis dadas, que valem mais que as do .env, e
# espera todos os serviços ficarem prontos. Só os contêineres cuja
# configuração mudou são recriados.
#
# A corretora sobe sem latência, sem falhas e com preços simulados, a menos que
# o cenário diga outra coisa: cada cenário passa só o que ele provoca, e o
# resultado não depende da internet nem do mercado.
compose_up() {
  local vars=() output
  while [ $# -gt 0 ] && [ "$1" != "--" ]; do vars+=("$1"); shift; done
  [ "${1:-}" = "--" ] && shift
  if ! output="$(env EXCHANGE_FAILURE_RATE=0 EXCHANGE_LATENCY_MS=0 EXCHANGE_LATENCY_JITTER_MS=0 \
        EXCHANGE_PRICE_FEED=simulated \
        "${vars[@]}" docker compose up -d "$@" 2>&1)"; then
    echo "$output" >&2
    return 1
  fi
  wait_ready
}

# restore_on_exit: ao terminar, o script devolve o sistema à configuração do
# .env. Com PWM_KEEP=1 (usado pelo run-all.sh), deixa como está.
restore_on_exit() {
  trap '[ -n "${PWM_KEEP:-}" ] || docker compose up -d >/dev/null 2>&1 || true' EXIT
}

# wait_ready [segundos]: espera todos os serviços responderem /ready, isto é,
# com banco e NATS conferidos. A pergunta é feita de dentro de cada contêiner
# (subcomando "healthcheck ready"), porque só o Core publica porta.
wait_ready() {
  local deadline=$((SECONDS + ${1:-240})) containers pending name service
  while :; do
    pending=""
    containers="$(docker compose ps --format '{{.Name}} {{.Service}}' 2>/dev/null || true)"
    for service in $SERVICES; do
      # Antes da infraestrutura terminar de subir, o serviço ainda nem tem contêiner.
      grep -q " $service\$" <<<"$containers" || pending="$pending $service"
    done
    if [ -z "$pending" ]; then
      while read -r name service; do
        case " $SERVICES " in *" $service "*) ;; *) continue ;; esac
        if [ "$service" = "analytics" ]; then
          docker exec "$name" python -m analytics.healthcheck ready >/dev/null 2>&1 || pending="$pending $name"
        else
          docker exec "$name" "/app/$service" healthcheck ready >/dev/null 2>&1 || pending="$pending $name"
        fi
      done <<<"$containers"
    fi
    [ -z "$pending" ] && return 0
    if [ "$SECONDS" -ge "$deadline" ]; then
      echo "serviços que não ficaram prontos:$pending" >&2
      return 1
    fi
    sleep 1
  done
}

# wait_core [segundos]: espera só o Core ficar pronto.
wait_core() {
  # Redirecionamento do shell, e não "-o /dev/null": com MSYS_NO_PATHCONV o
  # curl do Windows receberia esse caminho ao pé da letra.
  core_ready() { curl -fsS "$CORE_URL/ready" >/dev/null 2>&1; }
  if ! wait_until "${1:-120}" core_ready; then
    echo "o Core não ficou pronto em $CORE_URL/ready" >&2
    return 1
  fi
}

# reset_demo: a conta de demonstração com o saldo inicial e nada reservado.
reset_demo() {
  scripts/seed.sh --reset >/dev/null
}

# ---------- Logs ----------

# now_utc: a hora de agora, pelo relógio dos contêineres. Guarde antes de
# provocar a falha e passe para service_logs ou replica_logs, para ler só os
# logs do cenário.
now_utc() {
  docker exec "$PROJECT-postgres-1" date -u +%Y-%m-%dT%H:%M:%SZ
}

# service_logs <desde> <serviço>: os logs do serviço (todas as réplicas), sem
# prefixo. <desde> é uma hora de now_utc ou uma duração ("120s").
service_logs() {
  docker compose logs --no-color --no-log-prefix --since "$1" "$2" 2>/dev/null
}

# replica_logs <desde> <contêiner>: os logs de uma réplica só. Funciona também
# com um contêiner que já parou.
replica_logs() {
  docker logs --since "$1" "$2" 2>&1
}

# count_lines <texto>...: lê linhas da entrada e imprime quantas contêm todos
# os textos. Ex.: service_logs "$started" trading | count_lines "$id" "DLQ"
count_lines() {
  local lines text
  lines="$(cat)"
  for text in "$@"; do
    lines="$(grep -- "$text" <<<"$lines" || true)"
  done
  grep -c . <<<"$lines" || true
}

# ---------- API ----------

# api <método> <caminho> [corpo JSON]: chama a API do Core. Preenche API_HTTP
# (o status) e API_BODY (o corpo da resposta).
api() {
  local response
  if [ -n "${3:-}" ]; then
    # O corpo vai pela entrada, e não como argumento: no Windows, um argumento
    # com acento chega ao curl em outra codificação, e não em UTF-8.
    response="$(printf '%s' "$3" | curl -sS -w '\n%{http_code}' -X "$1" "$CORE_URL$2" \
      -H 'Content-Type: application/json' --data-binary @-)"
  else
    response="$(curl -sS -w '\n%{http_code}' -X "$1" "$CORE_URL$2")"
  fi
  API_HTTP="${response##*$'\n'}"
  API_BODY="${response%$'\n'*}"
}

# api_ok <método> <caminho> [corpo JSON]: como api, mas dá errado, com a
# resposta na tela, se o status não for 2xx.
api_ok() {
  api "$@"
  case "$API_HTTP" in
    2*) ;;
    *) echo "$1 $2 respondeu $API_HTTP: $API_BODY" >&2; return 1 ;;
  esac
}

# json_field <campo>: o valor de um campo de texto da última resposta.
json_field() {
  grep -o "\"$1\":\"[^\"]*\"" <<<"$API_BODY" | head -1 | cut -d'"' -f4 || true
}

# today: a data de hoje, para os lançamentos.
today() {
  date +%Y-%m-%d
}

# transfer <da conta> <para a conta> <valor> <descrição>
transfer() {
  api_ok POST /api/transfers \
    "{\"fromAccountId\":\"$1\",\"toAccountId\":\"$2\",\"amount\":\"$3\",\"description\":\"$4\",\"occurredOn\":\"$(today)\"}"
}

# entry <conta> <income|expense> <valor> <categoria>: lança uma receita ou um gasto.
entry() {
  api_ok POST "/api/accounts/$1/transactions" \
    "{\"kind\":\"$2\",\"amount\":\"$3\",\"category\":\"$4\",\"occurredOn\":\"$(today)\"}"
}

# analytics_caught_up: dá certo quando o modelo de leitura do Analytics já
# aplicou tudo o que o Core gravou: cada conta na mesma versão e com o mesmo
# saldo, um negócio por ordem executada e todos os lançamentos somados.
analytics_caught_up() {
  sql_true "
    SELECT (SELECT count(*) FROM core.cash_balance b
             WHERE NOT EXISTS (SELECT 1 FROM analytics.account_view v
                                WHERE v.account_id = b.account_id AND v.version = b.version
                                  AND v.available = b.available AND v.reserved = b.reserved)) = 0
       AND (SELECT count(*) FROM core.orders WHERE executed_quantity IS NOT NULL)
         = (SELECT count(*) FROM analytics.trade_view)
       AND (SELECT count(*) FROM core.cash_transaction WHERE kind IN ('income', 'expense'))
         = (SELECT coalesce(sum(entries), 0) FROM analytics.spending_monthly)"
}

# market_caught_up: dá certo quando o Analytics tem a última cotação de cada
# ativo e as mesmas taxas que o Collector guardou. Com o Collector rodando, o
# alvo anda a cada coleta: use com espera.
market_caught_up() {
  sql_true "
    SELECT (SELECT count(*) FROM market.quote_latest q
             WHERE NOT EXISTS (SELECT 1 FROM analytics.price_view p
                                WHERE p.symbol = q.symbol AND p.quoted_at = q.quoted_at
                                  AND p.price = q.price)) = 0
       AND (SELECT count(*) FROM market.index_rate r
             WHERE NOT EXISTS (SELECT 1 FROM analytics.index_rate_view v
                                WHERE v.index_name = r.index_name AND v.month = r.month
                                  AND v.rate = r.rate)) = 0"
}

# check_caught_up [descrição] [segundos]: espera o Analytics alcançar o Core.
# É por onde se confere que toda mudança de saldo, inclusive a de uma
# compensação, chegou ao modelo de leitura pelo balance.updated.
check_caught_up() {
  if wait_until "${2:-30}" analytics_caught_up; then
    ok "${1:-o Analytics alcançou o Core: mesma versão e mesmo saldo em cada conta}"
  else
    bad "o Analytics não alcançou o Core (versão ou saldo de uma conta, negócios ou lançamentos)"
  fi
}

# rebuild_analytics: apaga o modelo de leitura do Analytics e o remonta
# relendo o stream EVT do início (CQRS). Para antes, sem mudar nada, se o
# stream já descartou eventos antigos: remontar perderia o que eles contavam.
rebuild_analytics() {
  if [ "$(stream_field EVT first_seq)" -gt 1 ]; then
    abort "o stream EVT já descartou eventos antigos; remontar o modelo de leitura perderia dados"
  fi
  docker compose stop analytics >/dev/null 2>&1
  sql "DROP SCHEMA analytics CASCADE;
       CREATE SCHEMA analytics AUTHORIZATION analytics;
       REVOKE ALL ON SCHEMA analytics FROM PUBLIC;" >/dev/null 2>&1
  check "schema analytics vazio: nenhuma tabela" "
    SELECT count(*) = 0 FROM pg_tables WHERE schemaname = 'analytics'"
  nats_sh '
    for consumer in $(nats consumer ls EVT --names | grep "^analytics-"); do
      nats consumer rm EVT "$consumer" -f
    done' >/dev/null 2>&1
  ok "consumidores do Analytics removidos do stream EVT"
  docker compose start analytics >/dev/null 2>&1
  SERVICES="analytics" wait_ready 120
}

# check_market_caught_up [descrição] [segundos]: espera o Analytics ter as
# cotações e as taxas do Collector.
check_market_caught_up() {
  if wait_until "${2:-30}" market_caught_up; then
    ok "${1:-o Analytics tem a última cotação e as taxas do Collector}"
  else
    bad "o Analytics não tem a última cotação ou as taxas do Collector"
  fi
}

# ---------- Ordens ----------

# buy_body <valor> [símbolo] e sell_body <quantidade> [símbolo]: o corpo de
# POST /api/orders para a conta de demonstração.
buy_body() {
  echo "{\"accountId\":\"$DEMO_ACCOUNT_ID\",\"symbol\":\"${2:-BTC}\",\"side\":\"buy\",\"amount\":\"$1\"}"
}
sell_body() {
  echo "{\"accountId\":\"$DEMO_ACCOUNT_ID\",\"symbol\":\"${2:-BTC}\",\"side\":\"sell\",\"quantity\":\"$1\"}"
}

# place_order <valor> [símbolo]: faz POST /api/orders de compra.
# Preenche ORDER_HTTP (status HTTP) e ORDER_ID.
place_order() {
  post_order "$(buy_body "$@")"
}

# place_sell <quantidade> [símbolo]: faz POST /api/orders de venda.
place_sell() {
  post_order "$(sell_body "$@")"
}

post_order() {
  api POST /api/orders "$1"
  ORDER_HTTP="$API_HTTP"
  ORDER_ID="$(json_field orderId)"
}

# require_accepted: encerra o cenário se a última ordem não foi aceita (202).
require_accepted() {
  [ "$ORDER_HTTP" = "202" ] && [ -n "$ORDER_ID" ] ||
    abort "POST /api/orders respondeu $ORDER_HTTP; esperado 202 com o id da ordem"
}

# burst <quantas> <corpo JSON>: dispara as requisições ao mesmo tempo e imprime
# quantas respostas houve de cada status HTTP ("10 202", "90 409").
burst() {
  local dir i
  dir="$(mktemp -d -p . .burst.XXXXXX)"
  for i in $(seq 1 "$1"); do
    # O status vai sozinho na última linha, com quebra no fim.
    curl -sS -w '\n%{http_code}\n' -X POST "$CORE_URL/api/orders" \
      -H 'Content-Type: application/json' -d "$2" 2>/dev/null | tail -n 1 >"$dir/$i" &
  done
  wait
  cat "$dir"/* | sort | uniq -c | awk '{ print $1, $2 }'
  rm -rf "$dir"
}

# order_status <id>: o status da ordem pela API.
order_status() {
  api GET "/api/orders/$1"
  json_field status
}

# has_status <id> <status>: dá certo se a ordem está nesse status.
has_status() {
  [ "$(order_status "$1" 2>/dev/null || true)" = "$2" ]
}

# wait_status <id> <status> [segundos]: espera a ordem chegar ao status.
wait_status() {
  wait_until "${3:-30}" has_status "$1" "$2" && return 0
  echo "a ordem $1 ficou em \"$(order_status "$1" 2>/dev/null || true)\"; esperado \"$2\"" >&2
  return 1
}

# ---------- NATS ----------

# nats_cli <argumentos>: a CLI do NATS, num contêiner na rede do compose.
nats_cli() {
  docker compose run --rm -T --no-deps --entrypoint nats infra-nats "$@"
}

# nats_sh '<script>' [argumentos]: roda o script de shell no contêiner da CLI
# do NATS, já apontada para o broker (NATS_URL). Serve para vários comandos
# numa subida só de contêiner. A entrada padrão chega ao script.
nats_sh() {
  docker compose run --rm -T --no-deps --entrypoint sh infra-nats -c "$1" sh "${@:2}"
}

# nats_pub <assunto> <vezes> [Nats-Msg-Id]: publica o corpo lido da entrada
# padrão. O corpo chega ao contêiner pela entrada, e não como argumento, para
# as aspas do JSON não se perderem no caminho.
nats_pub() {
  nats_sh '
    body="$(cat)"
    if [ -n "$3" ]; then
      nats pub "$1" "$body" --count "$2" -H "Nats-Msg-Id:$3"
    else
      nats pub "$1" "$body" --count "$2"
    fi' "$1" "$2" "${3:-}" >/dev/null 2>&1
}

# stream_field <stream> <campo>: um número do estado do stream ("messages",
# "last_seq"), lido da página de monitoramento do NATS de dentro do próprio
# contêiner. É uma chamada só, sem subir um contêiner da CLI a cada consulta.
stream_field() {
  docker exec "$PROJECT-nats-1" wget -qO- 'http://127.0.0.1:8222/jsz?streams=true' 2>/dev/null |
    tr -d ' \n' |
    awk -v stream="\"name\":\"$1\"," -v field="\"$2\":" '{
      at = index($0, stream); if (!at) exit 1
      rest = substr($0, at)
      at = index(rest, field); if (!at) exit 1
      print substr(rest, at + length(field)) + 0
    }'
}

# stream_messages <stream>: quantas mensagens o stream guarda agora.
stream_messages() {
  stream_field "$1" messages
}

# stream_last_seq <stream>: a sequência da última mensagem aceita pelo stream.
stream_last_seq() {
  stream_field "$1" last_seq
}

# check_dlq_unchanged <quantas havia> [descrição]: a DLQ não recebeu nada.
check_dlq_unchanged() {
  if [ "$(stream_messages DLQ)" = "$1" ]; then
    ok "${2:-nada foi para a DLQ}"
  else
    bad "a DLQ recebeu mensagens"
  fi
}
