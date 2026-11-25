#!/usr/bin/env bash
# Verifica tudo o que roda sem infraestrutura: tipos gerados, formatação,
# lint e testes unitários. Os testes de integração ficam em
# scripts/test-integration.sh.
# Uso: scripts/check.sh   (Git Bash no Windows, ou Linux/macOS)
set -euo pipefail

cd "$(dirname "$0")/.."
# No Git Bash, "pwd -W" dá o caminho no formato do Windows, que o Docker entende.
ROOT="$(pwd -W 2>/dev/null || pwd)"
export MSYS_NO_PATHCONV=1

GO_PKGS="github.com/jesseantonio/personal-wealth-manager/..."
GO_MODULES="contracts libs/go services/core services/collector services/trading services/notification services/exchange-sim services/assistant"
GOLANGCI_IMAGE="golangci/golangci-lint:v2.15.0"

echo "== analytics: ambiente Python"
VENV="services/analytics/.venv"
if [ ! -x "$VENV/bin/python" ] && [ ! -x "$VENV/Scripts/python.exe" ]; then
  python -m venv "$VENV"
fi
if [ -x "$VENV/bin/python" ]; then PY="$VENV/bin/python"; else PY="$VENV/Scripts/python.exe"; fi
"$PY" -m pip install --quiet --disable-pip-version-check -r services/analytics/requirements-dev.txt

echo "== contratos: tipos gerados em dia"
scripts/gen-contracts.sh --check

echo "== gofmt"
unformatted="$(gofmt -l contracts libs services)"
if [ -n "$unformatted" ]; then
  echo "Arquivos sem gofmt:"
  echo "$unformatted"
  exit 1
fi

# Com go.work, "./..." na raiz não funciona: usamos o caminho de import.
# A tag "integration" faz o vet cobrir também os testes de integração.
echo "== go vet"
go vet -tags=integration "$GO_PKGS"

echo "== go test"
go test "$GO_PKGS"

echo "== golangci-lint ($GOLANGCI_IMAGE)"
for module in $GO_MODULES; do
  echo "-- $module"
  docker run --rm -v "$ROOT":/src -w "/src/$module" -e GOWORK=off \
    "$GOLANGCI_IMAGE" golangci-lint run ./...
done

echo "== analytics: ruff e pytest"
(
  cd services/analytics
  PY="../../$PY"
  "$PY" -m ruff check .
  "$PY" -m ruff format --check .
  "$PY" -m pytest -q
)

echo "== web: tipos da API em dia, tsc, testes e build"
(
  cd web
  # O package-lock.json fixa a versão exata de cada pacote.
  [ -d node_modules ] || npm ci --no-audit --no-fund --silent
  # Os tipos de src/api são gerados a partir de contracts/http: se o contrato
  # mudou e os tipos não, a conferência falha aqui.
  tmp="$(mktemp -d -p . .gen-check.XXXXXX)"
  trap 'rm -rf "$tmp"' EXIT
  for api in core analytics assistant; do
    npx --no-install openapi-typescript "../contracts/http/$api.openapi.yaml" -o "$tmp/$api.d.ts" >/dev/null
    diff -q "$tmp/$api.d.ts" "src/api/$api.d.ts" >/dev/null ||
      { echo "Desatualizado: web/src/api/$api.d.ts. Rode: (cd web && npm run gen:api)"; exit 1; }
  done
  npm run --silent test
  # O build roda o tsc antes de compilar.
  npm run --silent build >/dev/null
)

echo "== tudo certo"
