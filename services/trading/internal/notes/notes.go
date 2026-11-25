// Package notes guarda as notas de corretagem no S3.
//
// A nota não faz parte do caminho da ordem. O Trading Engine registra a
// execução e publica o order.executed sem esperar o S3; a nota é enviada por
// um consumidor desse mesmo evento. Com o S3 fora do ar, as ordens continuam
// sendo executadas e as notas sobem quando ele voltar.
package notes

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/inbox"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/natsx"
)

const uploadTimeout = 10 * time.Second

// Key é a chave da nota de corretagem da ordem no S3.
func Key(orderID string) string {
	return "notes/" + orderID + ".json"
}

// Note é o conteúdo da nota de corretagem. Valores são decimais em texto.
type Note struct {
	OrderID         string    `json:"orderId"`
	AccountID       string    `json:"accountId"`
	ExchangeOrderID string    `json:"exchangeOrderId"`
	Symbol          string    `json:"symbol"`
	Side            string    `json:"side"`
	Quantity        string    `json:"quantity"`
	Price           string    `json:"price"`
	Amount          string    `json:"amount"`
	Fee             string    `json:"fee"`
	ExecutedAt      time.Time `json:"executedAt"`
}

// Uploader envia as notas.
type Uploader struct {
	s3     *s3.Client
	bucket string
	log    *slog.Logger
}

// NewUploader cria o enviador. O cliente S3 usa as variáveis padrão da AWS
// (AWS_ENDPOINT_URL aponta para o MiniStack).
func NewUploader(ctx context.Context, bucket string, log *slog.Logger) (*Uploader, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("notes: AWS: %w", err)
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		// Endereço no formato http://host/bucket/chave, que funciona sem DNS por bucket.
		o.UsePathStyle = true
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
	})
	return &Uploader{s3: client, bucket: bucket, log: log}, nil
}

// Prepare envia a nota da ordem executada para o S3, fora da transação, e
// devolve a função que marca a execução.
//
// É um consumidor como os outros: a inbox garante uma marca por evento, e o
// trace da ordem inclui o S3. A diferença está na falha. O S3 é uma
// dependência do próprio serviço, então o erro é passageiro (natsx.Transient):
// a mensagem fica retida e o envio é repetido até o S3 voltar, sem gastar
// tentativas e sem ir para a DLQ. Enviar duas vezes não é problema, porque a
// chave é sempre a mesma.
func (u *Uploader) Prepare(ctx context.Context, msg inbox.Message) (inbox.HandlerFunc, error) {
	p, err := envelope.Decode[messages.OrderExecutedV1](msg.Envelope)
	if err != nil {
		return nil, err
	}
	key := Key(p.OrderID)
	body, err := json.MarshalIndent(Note{
		OrderID:         p.OrderID,
		AccountID:       p.AccountID,
		ExchangeOrderID: p.ExchangeOrderID,
		Symbol:          p.Symbol,
		Side:            string(p.Side),
		Quantity:        p.Quantity,
		Price:           p.Price,
		Amount:          p.Amount,
		Fee:             p.Fee,
		ExecutedAt:      p.ExecutedAt,
	}, "", "  ")
	if err != nil {
		return nil, err
	}

	putCtx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()
	if _, err := u.s3.PutObject(putCtx, &s3.PutObjectInput{
		Bucket:      &u.bucket,
		Key:         &key,
		Body:        bytes.NewReader(body),
		ContentType: aws.String("application/json"),
	}); err != nil {
		return nil, natsx.Transient(fmt.Errorf("enviando %s para o S3: %w", key, err))
	}

	return func(ctx context.Context, tx pgx.Tx, msg inbox.Message) error {
		if _, err := tx.Exec(ctx,
			`UPDATE execution SET note_uploaded_at = now() WHERE order_id = $1`, p.OrderID); err != nil {
			return err
		}
		u.log.With(msg.LogAttrs()...).Info("nota de corretagem enviada",
			"orderId", p.OrderID, "bucket", u.bucket, "key", key)
		return nil
	}, nil
}
