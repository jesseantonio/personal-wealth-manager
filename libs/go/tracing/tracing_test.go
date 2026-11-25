package tracing_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/tracing"
)

func TestTraceContextTravelsThroughHeaders(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	shutdown, err := tracing.Init(t.Context(), "test")
	require.NoError(t, err)
	t.Cleanup(func() { _ = shutdown(t.Context()) })

	ctx, span := tracing.Tracer().Start(t.Context(), "produce")
	defer span.End()

	headers := map[string]string{}
	tracing.Inject(ctx, headers)
	require.Contains(t, headers, "traceparent", "sem exportador, o traceparent ainda precisa viajar")

	received := tracing.Extract(t.Context(), headers)
	assert.Equal(t,
		span.SpanContext().TraceID(),
		trace.SpanContextFromContext(received).TraceID(),
		"quem consome continua o mesmo trace")
}

func TestExtractWithoutHeadersKeepsContext(t *testing.T) {
	ctx := tracing.Extract(t.Context(), map[string]string{})
	assert.False(t, trace.SpanContextFromContext(ctx).IsValid())
}
