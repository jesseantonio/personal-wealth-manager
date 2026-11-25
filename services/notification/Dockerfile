# syntax=docker/dockerfile:1
# Contexto de build: raiz do repositório (docker compose cuida disso).

FROM golang:1.27.4 AS build
ENV CGO_ENABLED=0 GOWORK=off
WORKDIR /src
COPY contracts/ contracts/
COPY libs/go/ libs/go/
COPY services/notification/ services/notification/
WORKDIR /src/services/notification
RUN --mount=type=cache,target=/go/pkg/mod     --mount=type=cache,target=/root/.cache/go-build     go build -trimpath -ldflags="-s -w" -o /out/notification ./cmd/notification

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/notification /app/notification
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/app/notification"]
