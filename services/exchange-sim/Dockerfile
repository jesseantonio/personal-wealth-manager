# syntax=docker/dockerfile:1
# Contexto de build: raiz do repositório (docker compose cuida disso).

FROM golang:1.27.4 AS build
ENV CGO_ENABLED=0 GOWORK=off
WORKDIR /src
COPY contracts/ contracts/
COPY libs/go/ libs/go/
COPY services/exchange-sim/ services/exchange-sim/
WORKDIR /src/services/exchange-sim
RUN --mount=type=cache,target=/go/pkg/mod     --mount=type=cache,target=/root/.cache/go-build     go build -trimpath -ldflags="-s -w" -o /out/exchange-sim ./cmd/exchange-sim

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/exchange-sim /app/exchange-sim
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/app/exchange-sim"]
