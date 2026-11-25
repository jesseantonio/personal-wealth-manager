# syntax=docker/dockerfile:1
# Contexto de build: raiz do repositório (docker compose cuida disso).

FROM golang:1.27.4 AS build
ENV CGO_ENABLED=0 GOWORK=off
WORKDIR /src
COPY contracts/ contracts/
COPY libs/go/ libs/go/
COPY services/trading/ services/trading/
WORKDIR /src/services/trading
RUN --mount=type=cache,target=/go/pkg/mod     --mount=type=cache,target=/root/.cache/go-build     go build -trimpath -ldflags="-s -w" -o /out/trading ./cmd/trading

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/trading /app/trading
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/app/trading"]
