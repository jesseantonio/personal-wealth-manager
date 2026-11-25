#!/usr/bin/env bash
# infra-init: cria a infraestrutura e termina.
#   init   (padrão) S3 e segredos via Terraform, depois schemas e usuários no Postgres
#   verify          confere tudo e sai com código 1 se algo não bater
set -euo pipefail
cd /infra

: "${AWS_ENDPOINT_URL:?}" "${POSTGRES_ADMIN_PASSWORD:?}" "${NOTES_BUCKET:?}"
export PGHOST="${PGHOST:-postgres}" PGPORT="${PGPORT:-5432}" PGDATABASE="${PGDATABASE:-pwm}"

# Serviço => schema. Precisa bater com var.db_services do Terraform.
SERVICES="core:core collector:market analytics:analytics trading:trading notification:notification"

log() { printf '{"service":"infra-init","msg":"%s"}\n' "$*"; }

wait_for_ministack() {
  for _ in $(seq 1 60); do
    wget -qO- "$AWS_ENDPOINT_URL/_ministack/health" >/dev/null 2>&1 && return 0
    sleep 1
  done
  log "MiniStack não respondeu"; return 1
}

wait_for_postgres() {
  for _ in $(seq 1 60); do
    pg_isready -q -U postgres && return 0
    sleep 1
  done
  log "Postgres não respondeu"; return 1
}

init() {
  wait_for_ministack
  wait_for_postgres

  log "terraform apply"
  terraform -chdir=terraform apply -auto-approve -input=false -no-color \
    -var "aws_endpoint=$AWS_ENDPOINT_URL" -var "notes_bucket=$NOTES_BUCKET" >/dev/null

  log "regras gerais do banco"
  PGPASSWORD="$POSTGRES_ADMIN_PASSWORD" psql -U postgres -v ON_ERROR_STOP=1 -q \
    -v dbname="$PGDATABASE" -f postgres/base.sql

  terraform -chdir=terraform output -json db_users |
    jq -r 'to_entries[] | "\(.key) \(.value.schema) \(.value.password)"' |
    while read -r role schema password; do
      log "usuário $role no schema $schema"
      PGPASSWORD="$POSTGRES_ADMIN_PASSWORD" psql -U postgres -v ON_ERROR_STOP=1 -q \
        -v role="$role" -v schema="$schema" -v password="$password" -f postgres/service.sql >/dev/null
    done

  log "infraestrutura pronta"
}

verify() {
  local failed=0
  ok()  { echo "OK     $*"; }
  bad() { echo "FALHA  $*"; failed=1; }

  # S3
  echo "verificação $(date -u +%FT%TZ)" >/tmp/obj.txt
  if aws s3 cp /tmp/obj.txt "s3://$NOTES_BUCKET/_verify.txt" >/dev/null 2>&1 &&
     aws s3 cp "s3://$NOTES_BUCKET/_verify.txt" - 2>/dev/null | grep -q verificação; then
    ok "S3: bucket $NOTES_BUCKET grava e lê"
    aws s3 rm "s3://$NOTES_BUCKET/_verify.txt" >/dev/null 2>&1 || true
  else
    bad "S3: bucket $NOTES_BUCKET"
  fi

  # Segredos e permissões no banco
  local schemas=() pair
  for pair in $SERVICES; do schemas+=("${pair#*:}"); done

  local i=0 svc schema other secret user pass host port db out
  for pair in $SERVICES; do
    svc="${pair%%:*}"; schema="${pair#*:}"
    other="${schemas[$(( (i + 1) % ${#schemas[@]} ))]}"
    i=$((i + 1))

    if ! secret="$(aws secretsmanager get-secret-value --secret-id "pwm/db/$svc" \
        --query SecretString --output text 2>/dev/null)"; then
      bad "Secrets Manager: pwm/db/$svc não existe"; continue
    fi
    ok "Secrets Manager: pwm/db/$svc"
    user="$(jq -r .username <<<"$secret")"; pass="$(jq -r .password <<<"$secret")"
    host="$(jq -r .host <<<"$secret")"; port="$(jq -r .port <<<"$secret")"; db="$(jq -r .dbname <<<"$secret")"

    if PGPASSWORD="$pass" psql -h "$host" -p "$port" -U "$user" -d "$db" -v ON_ERROR_STOP=1 -qAt \
        -c "CREATE TABLE \"$schema\"._verify(x int); DROP TABLE \"$schema\"._verify;" >/dev/null 2>&1; then
      ok "Postgres: $user escreve no schema $schema"
    else
      bad "Postgres: $user não consegue escrever no schema $schema"
    fi

    out="$(PGPASSWORD="$pass" psql -h "$host" -p "$port" -U "$user" -d "$db" -qAt \
        -c "SELECT 1 FROM \"$other\".outbox LIMIT 1" 2>&1 || true)"
    if grep -q "permission denied for schema $other" <<<"$out"; then
      ok "Postgres: $user recebe 'permission denied' no schema $other"
    else
      bad "Postgres: $user deveria ser barrado no schema $other (veio: $out)"
    fi

    out="$(PGPASSWORD="$pass" psql -h "$host" -p "$port" -U "$user" -d "$db" -qAt \
        -c "CREATE TABLE public._verify(x int)" 2>&1 || true)"
    if grep -q "permission denied for schema public" <<<"$out"; then
      ok "Postgres: $user não usa o schema public"
    else
      bad "Postgres: $user conseguiu usar o schema public (veio: $out)"
    fi
  done

  return "$failed"
}

case "${1:-init}" in
  init)   init ;;
  verify) verify ;;
  *)      echo "uso: init.sh [init|verify]" >&2; exit 2 ;;
esac
