#!/usr/bin/env bash
# Dados de demonstração: uma conta corrente e uma conta de corretora com
# R$ 1.000 de saldo, que chegam nela por transferência.
#
# Uso:
#   scripts/seed.sh           cria as contas, se ainda não existem
#   scripts/seed.sh --reset   também volta o saldo da corretora para R$ 1.000 (a posição fica como está)
#
# Precisa do sistema no ar (docker compose up -d). Tudo entra pela API do
# Core, como entraria pela tela: é assim que os outros serviços ficam sabendo,
# pelos eventos. Mexer direto no banco deixaria o Analytics diferente do Core.
set -euo pipefail
source "$(dirname "$0")/lib.sh"

if ! curl -fsS "$CORE_URL/health" >/dev/null 2>&1; then
  echo "O Core não responde em $CORE_URL. Suba o sistema: docker compose up -d" >&2
  exit 1
fi

# ensure_account <id> <nome> <instituição> <tipo> [saldo inicial]: cria a conta
# com esse id. Se ela já existe, nada muda (API_HTTP fica 200, em vez de 201).
ensure_account() {
  api_ok POST /api/accounts \
    "{\"accountId\":\"$1\",\"name\":\"$2\",\"institution\":\"$3\",\"type\":\"$4\",\"openingBalance\":\"${5:-0}\"}"
}

# A conta corrente é só a origem do dinheiro da corretora, e já nasce com saldo.
ensure_account "$DEMO_CHECKING_ID" "Conta corrente de demonstração" "Banco de demonstração" checking "$DEMO_CHECKING_BALANCE"

ensure_account "$DEMO_ACCOUNT_ID" "Corretora de demonstração" "Corretora simulada" brokerage
if [ "$API_HTTP" = "201" ]; then
  transfer "$DEMO_CHECKING_ID" "$DEMO_ACCOUNT_ID" "$DEMO_BALANCE" "aporte inicial"
fi

if [ "${1:-}" = "--reset" ]; then
  # Só o saldo volta, por uma transferência da diferença, para um lado ou para
  # o outro. A posição fica, porque os outros serviços já a conhecem.
  #
  # Com uma ordem em andamento (reserved > 0), nada muda: o saldo depois dela
  # não seria o esperado.
  state="$(sql "SELECT reserved = 0, $DEMO_BALANCE - available FROM core.cash_balance WHERE account_id = '$DEMO_ACCOUNT_ID'")"
  if [ "${state%%|*}" != "t" ]; then
    echo "Há ordens em andamento nesta conta. Espere elas terminarem e rode de novo." >&2
    exit 1
  fi
  missing="${state##*|}"
  case "$missing" in
    0.00) ;;
    -*) transfer "$DEMO_ACCOUNT_ID" "$DEMO_CHECKING_ID" "${missing#-}" "volta ao saldo de demonstração" ;;
    *)  transfer "$DEMO_CHECKING_ID" "$DEMO_ACCOUNT_ID" "$missing" "volta ao saldo de demonstração" ;;
  esac
fi

echo "conta $DEMO_ACCOUNT_ID: saldo disponível R$ $(sql "SELECT available FROM core.cash_balance WHERE account_id = '$DEMO_ACCOUNT_ID'")"
