"""Tracing (ADR-016): o Analytics continua o trace que chega nos cabeçalhos
das mensagens (traceparent), como os serviços Go.

Os spans só são exportados com OTEL_EXPORTER_OTLP_ENDPOINT definida (o perfil
tracing do compose, com o Jaeger). Sem ela, o SDK e o exportador nem são
importados: o contexto é lido e o span é o "não gravado" da API, que custa
quase nada.
"""

import contextlib
import logging
import os
from collections.abc import Callable, Iterator

from opentelemetry import trace
from opentelemetry.propagate import extract
from opentelemetry.trace import SpanKind, Status, StatusCode

log = logging.getLogger(__name__)

# O mesmo nome de tracer dos serviços Go (libs/go/tracing).
TRACER = "github.com/jesseantonio/personal-wealth-manager"


def init(service: str = "analytics") -> Callable[[], None] | None:
    """Liga a exportação dos spans, se houver para onde mandar. Devolve a
    função de encerramento, que manda o que ainda está no lote."""
    if not os.environ.get("OTEL_EXPORTER_OTLP_ENDPOINT"):
        return None
    from opentelemetry.exporter.otlp.proto.http.trace_exporter import OTLPSpanExporter
    from opentelemetry.sdk.resources import Resource
    from opentelemetry.sdk.trace import TracerProvider
    from opentelemetry.sdk.trace.export import BatchSpanProcessor

    provider = TracerProvider(resource=Resource.create({"service.name": service}))
    # O exportador lê o endereço da mesma variável e acrescenta /v1/traces.
    provider.add_span_processor(BatchSpanProcessor(OTLPSpanExporter()))
    trace.set_tracer_provider(provider)
    log.info("tracing ligado: %s", os.environ["OTEL_EXPORTER_OTLP_ENDPOINT"])
    return provider.shutdown


@contextlib.contextmanager
def consuming(subject: str, headers: dict[str, str]) -> Iterator[None]:
    """O span do processamento de uma mensagem, filho do span de quem a
    publicou (pelo traceparent dos cabeçalhos)."""
    tracer = trace.get_tracer(TRACER)
    with tracer.start_as_current_span(
        "consume " + subject, context=extract(headers), kind=SpanKind.CONSUMER
    ) as span:
        span.set_attribute("messaging.destination.name", subject)
        try:
            yield
        except Exception as exc:
            span.set_status(Status(StatusCode.ERROR, str(exc)))
            raise
