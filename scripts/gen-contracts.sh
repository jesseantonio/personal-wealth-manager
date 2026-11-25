#!/usr/bin/env bash
# Gera os tipos das mensagens a partir de contracts/messages/*.schema.json:
#   Go      -> contracts/messages/messages_gen.go
#   Python  -> services/analytics/analytics/contracts/<tipo>_v<versão>.py
#
# Uso:
#   scripts/gen-contracts.sh           gera os arquivos
#   scripts/gen-contracts.sh --check   falha se os arquivos gerados estiverem desatualizados
set -euo pipefail

cd "$(dirname "$0")/.."

GO_JSONSCHEMA="github.com/atombender/go-jsonschema@v0.24.1"
GO_OUT="contracts/messages/messages_gen.go"
PY_OUT="services/analytics/analytics/contracts"

VENV="services/analytics/.venv"
if [ -x "$VENV/bin/python" ]; then
  PY="$VENV/bin/python"
elif [ -x "$VENV/Scripts/python.exe" ]; then
  PY="$VENV/Scripts/python.exe"
else
  echo "Crie o ambiente do Analytics antes: scripts/check.sh cria o .venv." >&2
  exit 1
fi

generate() {
  local go_out="$1" py_out="$2"

  go run "$GO_JSONSCHEMA" --only-models --tags json -t --capitalization ID \
    -p messages -o "$go_out" contracts/messages/*.schema.json
  gofmt -w "$go_out"

  mkdir -p "$py_out"
  rm -f "$py_out"/*.py
  printf '"""Modelos gerados por scripts/gen-contracts.sh. Não edite à mão."""\n' >"$py_out/__init__.py"
  local schema name
  for schema in contracts/messages/*.schema.json; do
    name="$(basename "$schema" .schema.json | tr '.' '_')"
    "$PY" -W ignore::FutureWarning -m datamodel_code_generator \
      --input "$schema" --input-file-type jsonschema \
      --output "$py_out/$name.py" \
      --output-model-type pydantic_v2.BaseModel \
      --use-title-as-name --snake-case-field --allow-population-by-field-name \
      --field-constraints --use-standard-collections --use-union-operator \
      --disable-timestamp --custom-file-header '# Gerado por scripts/gen-contracts.sh. Não edite à mão.'
  done
}

if [ "${1:-}" = "--check" ]; then
  # Dentro do repositório e com caminho relativo: funciona igual no Git Bash e no Linux.
  tmp="$(mktemp -d -p . .gen-check.XXXXXX)"
  trap 'rm -rf "$tmp"' EXIT
  generate "$tmp/messages_gen.go" "$tmp/py"
  status=0
  diff -q "$tmp/messages_gen.go" "$GO_OUT" >/dev/null || { echo "Desatualizado: $GO_OUT"; status=1; }
  diff -rq "$tmp/py" "$PY_OUT" -x __pycache__ >/dev/null || { echo "Desatualizado: $PY_OUT"; status=1; }
  if [ "$status" -ne 0 ]; then
    echo "Rode scripts/gen-contracts.sh e inclua os arquivos gerados." >&2
  fi
  exit "$status"
fi

generate "$GO_OUT" "$PY_OUT"
echo "Tipos gerados em $GO_OUT e $PY_OUT"
