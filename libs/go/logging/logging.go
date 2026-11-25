// Package logging cria o logger JSON padrão dos serviços.
//
// Toda linha leva os campos "service" e "instance" (o identificador do contêiner, que
// distingue as réplicas de um mesmo serviço). Os campos "correlationId",
// "messageId" e "orderId" são adicionados por quem loga, quando existirem.
package logging

import (
	"io"
	"log/slog"
	"os"
)

// New devolve um logger JSON que escreve na saída padrão.
func New(service string) *slog.Logger {
	return NewWithWriter(os.Stdout, service)
}

// NewWithWriter é como New, mas escreve no writer informado (útil em testes).
func NewWithWriter(w io.Writer, service string) *slog.Logger {
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})
	log := slog.New(h).With("service", service)
	if host, err := os.Hostname(); err == nil {
		log = log.With("instance", host)
	}
	return log
}
