package telemetry

import (
	"net/http"

	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

type TraceTransport struct{ http.RoundTripper }

func (transport TraceTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	job := FromContext(request.Context())
	if job != nil && job.provider != nil && trace.SpanContextFromContext(request.Context()).IsValid() {
		request = request.Clone(request.Context())
		propagation.TraceContext{}.Inject(request.Context(), propagation.HeaderCarrier(request.Header))
	}
	return transport.RoundTripper.RoundTrip(request)
}
