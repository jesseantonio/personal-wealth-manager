# syntax=docker/dockerfile:1
# Contexto de build: raiz do repositório (docker compose cuida disso).

# O front: o resultado são só arquivos estáticos, embutidos no binário abaixo.
FROM node:26.13.1-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM golang:1.27.4 AS build
ENV CGO_ENABLED=0 GOWORK=off
WORKDIR /src
COPY contracts/ contracts/
COPY libs/go/ libs/go/
COPY services/core/ services/core/
# O painel compilado entra no lugar da página de aviso, e o go:embed o leva
# para dentro do binário.
COPY --from=web /src/web/dist/ services/core/internal/webui/dist/
WORKDIR /src/services/core
RUN --mount=type=cache,target=/go/pkg/mod     --mount=type=cache,target=/root/.cache/go-build     go build -trimpath -ldflags="-s -w" -o /out/core ./cmd/core

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/core /app/core
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/app/core"]
