# syntax=docker/dockerfile:1
# Contexto de build: raiz do repositório (docker compose cuida disso).
#
# Dois alvos (ADR-031 e ADR-032):
#   mcp        o servidor MCP sozinho, para o Claude Desktop e o Claude Code
#              (stdio, sem porta);
#   assistant  o chat do painel: o serviço em Go, o Claude Code (que roda a
#              cada mensagem, com a assinatura da pessoa) e o servidor MCP.

FROM golang:1.27.4 AS build
ENV CGO_ENABLED=0 GOWORK=off
WORKDIR /src
COPY contracts/ contracts/
COPY libs/go/ libs/go/
COPY services/assistant/ services/assistant/
WORKDIR /src/services/assistant
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags="-s -w" -o /out/mcp ./cmd/mcp && \
    go build -trimpath -ldflags="-s -w" -o /out/assistant ./cmd/assistant

FROM gcr.io/distroless/static-debian12:nonroot AS mcp
COPY --from=build /out/mcp /app/mcp
USER nonroot:nonroot
ENTRYPOINT ["/app/mcp"]

FROM node:26.13.1-bookworm-slim AS assistant
# poppler-utils: o Claude Code lê PDFs longos por faixas de páginas.
RUN apt-get update && \
    apt-get install -y --no-install-recommends poppler-utils ca-certificates && \
    rm -rf /var/lib/apt/lists/* && \
    npm install -g --no-fund --no-audit @anthropic-ai/claude-code@2.1.326 && \
    npm cache clean --force && \
    mkdir -p /data && chown node:node /data
COPY --from=build /out/mcp /app/mcp
COPY --from=build /out/assistant /app/assistant
USER node
EXPOSE 8080
ENTRYPOINT ["/app/assistant"]
