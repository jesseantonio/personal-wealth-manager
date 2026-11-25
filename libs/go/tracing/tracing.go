// Package tracing inicializa o OpenTelemetry e leva o contexto de trace
// (traceparent) pelos cabeçalhos das mensagens.
package tracing

import (
	"context"
	"net/http"
	"os"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
)

const tracerName = "github.com/jesseantonio/personal-wealth-manager"

var propagator = propagation.TraceContext{}

// Init configura o tracing do serviço e devolve a função de encerramento.
//
// Os spans só são exportados se OTEL_EXPORTER_OTLP_ENDPOINT estiver definida.
// Sem ela, o contexto de trace continua sendo criado e propagado nas
// mensagens, o que custa quase nada e deixa o Jaeger opcional.
func Init(ctx context.Context, service string) (func(context.Context) error, error) {
	res, err := resource.New(ctx, resource.WithAttributes(semconv.ServiceName(service)))
	if err != nil {
		return nil, err
	}
	opts := []sdktrace.TracerProviderOption{sdktrace.WithResource(res)}

	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" {
		exporter, err := otlptracehttp.New(ctx)
		if err != nil {
			return nil, err
		}
		opts = append(opts, sdktrace.WithBatcher(exporter))
	}

	provider := sdktrace.NewTracerProvider(opts...)
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagator)
	return provider.Shutdown, nil
}

// Tracer devolve o tracer do projeto.
func Tracer() trace.Tracer {
	return otel.Tracer(tracerName)
}

// Inject grava o contexto de trace de ctx em headers (chave "traceparent").
func Inject(ctx context.Context, headers map[string]string) {
	propagator.Inject(ctx, propagation.MapCarrier(headers))
}

// Extract devolve ctx com o contexto de trace lido de headers, se houver.
func Extract(ctx context.Context, headers map[string]string) context.Context {
	return propagator.Extract(ctx, propagation.MapCarrier(headers))
}

// InjectHTTP grava o contexto de trace de ctx nos cabeçalhos de uma
// requisição HTTP que vai sair.
func InjectHTTP(ctx context.Context, header http.Header) {
	propagator.Inject(ctx, propagation.HeaderCarrier(header))
}

// ExtractHTTP devolve ctx com o contexto de trace lido dos cabeçalhos de uma
// requisição HTTP que chegou, se houver.
func ExtractHTTP(ctx context.Context, header http.Header) context.Context {
	return propagator.Extract(ctx, propagation.HeaderCarrier(header))
}
