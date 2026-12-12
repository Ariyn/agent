package telemetry

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	otellog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const serviceName = "custom-harness"

type Provider struct {
	sampleBasisPoints uint64
	tracer            trace.Tracer
	logger            otellog.Logger
	metrics           *metrics
	redact            redactor
	shutdown          []func(context.Context) error
}

// New configures OTLP/HTTP export. An empty endpoint leaves remote telemetry off.
func New(ctx context.Context, endpoint, environment, samplePercent string, secrets ...string) (*Provider, error) {
	if endpoint == "" {
		return nil, nil
	}
	base, err := url.Parse(endpoint)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Hostname() == "" ||
		base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" {
		return nil, errors.New("OTLP endpoint must be an HTTP(S) base URL without credentials, query or fragment")
	}
	percent, err := strconv.ParseFloat(samplePercent, 64)
	if err != nil || math.IsNaN(percent) || percent < 0 || percent > 100 {
		return nil, errors.New("telemetry sample percent must be between 0 and 100")
	}
	provider := &Provider{sampleBasisPoints: uint64(math.Round(percent * 100)), redact: newRedactor(secrets)}
	res := resource.NewSchemaless(attribute.String("service.name", serviceName), attribute.String("deployment.environment.name", environment))
	endpoint = strings.TrimRight(base.String(), "/")
	const exportTimeout = 3 * time.Second
	traceExporter, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(endpoint+"/v1/traces"), otlptracehttp.WithTimeout(exportTimeout))
	if err != nil {
		return nil, fmt.Errorf("create OTLP trace exporter: %w", err)
	}
	traces := sdktrace.NewTracerProvider(sdktrace.WithResource(res), sdktrace.WithBatcher(traceExporter), sdktrace.WithSampler(sdktrace.ParentBased(jobSampler{})))
	provider.tracer = traces.Tracer(serviceName)
	provider.shutdown = append(provider.shutdown, traces.Shutdown)

	logExporter, err := otlploghttp.New(ctx, otlploghttp.WithEndpointURL(endpoint+"/v1/logs"), otlploghttp.WithTimeout(exportTimeout))
	if err != nil {
		return nil, errors.Join(fmt.Errorf("create OTLP log exporter: %w", err), provider.Close())
	}
	logs := sdklog.NewLoggerProvider(sdklog.WithResource(res), sdklog.WithProcessor(sdklog.NewBatchProcessor(logExporter)))
	provider.logger = logs.Logger(serviceName)
	provider.shutdown = append(provider.shutdown, logs.Shutdown)

	metricExporter, err := otlpmetrichttp.New(ctx, otlpmetrichttp.WithEndpointURL(endpoint+"/v1/metrics"), otlpmetrichttp.WithTimeout(exportTimeout))
	if err != nil {
		return nil, errors.Join(fmt.Errorf("create OTLP metric exporter: %w", err), provider.Close())
	}
	meters := sdkmetric.NewMeterProvider(sdkmetric.WithResource(res), sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExporter)))
	provider.shutdown = append(provider.shutdown, meters.Shutdown)
	provider.metrics, err = newMetrics(meters.Meter(serviceName))
	if err != nil {
		return nil, errors.Join(fmt.Errorf("register metrics: %w", err), provider.Close())
	}
	return provider, nil
}

// Close flushes all signals on a deadline independent of the completed job.
func (p *Provider) Close() error {
	if p == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	results := make(chan error, len(p.shutdown))
	for _, shutdown := range p.shutdown {
		go func() { results <- shutdown(ctx) }()
	}
	var failures []error
	for range p.shutdown {
		failures = append(failures, <-results)
	}
	return errors.Join(failures...)
}

type jobSampler struct{}

func (jobSampler) Description() string { return "JobID" }

func (jobSampler) ShouldSample(params sdktrace.SamplingParameters) sdktrace.SamplingResult {
	job := FromContext(params.ParentContext)
	if job != nil && job.sampled {
		return sdktrace.SamplingResult{Decision: sdktrace.RecordAndSample}
	}
	return sdktrace.SamplingResult{Decision: sdktrace.Drop}
}
