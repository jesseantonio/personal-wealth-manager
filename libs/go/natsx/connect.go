// Package natsx é a camada do projeto sobre o NATS JetStream: conexão que
// reconecta sozinha e consumidores no padrão do projeto (novas tentativas com
// espera crescente e fila de mensagens mortas).
package natsx

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// Connect conecta ao NATS e nunca desiste: se o broker estiver fora, na
// subida ou depois, a conexão volta sozinha quando ele voltar (requisito R6).
//
// O buffer de reconexão fica desligado: publicar com o broker fora falha na
// hora, em vez de guardar a mensagem na memória. Quem guarda mensagens
// enquanto o broker está fora é a outbox.
func Connect(url, name string, log *slog.Logger) (*nats.Conn, jetstream.JetStream, error) {
	nc, err := nats.Connect(url,
		nats.Name(name),
		nats.MaxReconnects(-1),
		nats.RetryOnFailedConnect(true),
		nats.ReconnectWait(time.Second),
		nats.ReconnectJitter(200*time.Millisecond, time.Second),
		nats.ReconnectBufSize(-1),
		nats.PingInterval(10*time.Second),
		nats.MaxPingsOutstanding(3),
		nats.DisconnectErrHandler(func(c *nats.Conn, err error) {
			if c.IsClosed() {
				return // o próprio serviço fechou a conexão, ao parar
			}
			log.Warn("nats: conexão perdida; reconectando", "error", err)
		}),
		nats.ReconnectHandler(func(c *nats.Conn) {
			log.Info("nats: reconectado", "url", c.ConnectedUrl())
		}),
		nats.ConnectHandler(func(c *nats.Conn) {
			log.Info("nats: conectado", "url", c.ConnectedUrl())
		}),
	)
	if err != nil {
		return nil, nil, err
	}
	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, nil, err
	}
	return nc, js, nil
}

// Check devolve a verificação de prontidão para o /ready do serviço.
func Check(nc *nats.Conn) func(context.Context) error {
	return func(context.Context) error {
		if !nc.IsConnected() {
			return errors.New("sem conexão com o NATS")
		}
		return nil
	}
}
