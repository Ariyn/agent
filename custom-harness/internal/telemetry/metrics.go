package telemetry

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type metrics struct {
	jobDuration   metric.Float64Histogram
	stageDuration metric.Float64Histogram
	firstText     metric.Float64Histogram
	finished      metric.Int64Counter
	active        metric.Int64UpDownCounter
	rejected      metric.Int64Counter
	tokens        metric.Int64Counter
	cached        metric.Int64Counter
	stopped       metric.Int64Counter
	rounds        metric.Int64Histogram
	tools         metric.Int64Histogram
	searchActions metric.Int64Counter
	searchQueries metric.Int64Counter
	mcpOperations metric.Int64Counter
}

func newMetrics(meter metric.Meter) (*metrics, error) {
	var failures []error
	counter := func(name, unit string) metric.Int64Counter {
		value, err := meter.Int64Counter(name, metric.WithUnit(unit))
		failures = append(failures, err)
		return value
	}
	histogram := func(name, unit string) metric.Int64Histogram {
		value, err := meter.Int64Histogram(name, metric.WithUnit(unit))
		failures = append(failures, err)
		return value
	}
	duration := func(name string) metric.Float64Histogram {
		value, err := meter.Float64Histogram(name, metric.WithUnit("s"),
			metric.WithExplicitBucketBoundaries(.005, .01, .025, .05, .1, .25, .5, 1, 2, 5, 10, 20, 30, 60, 90, 120, 150))
		failures = append(failures, err)
		return value
	}
	active, err := meter.Int64UpDownCounter("harness.job.active", metric.WithUnit("{job}"))
	values := &metrics{
		jobDuration: duration("harness.job.duration"), stageDuration: duration("harness.stage.duration"), firstText: duration("harness.job.first_text_latency"),
		finished: counter("harness.job.finished", "{job}"), active: active, rejected: counter("harness.job.rejected", "{request}"),
		tokens: counter("harness.model.tokens", "{token}"), cached: counter("harness.model.cached_input_tokens", "{token}"),
		stopped: counter("harness.job.stopped", "{job}"), rounds: histogram("harness.job.model_rounds", "{request}"), tools: histogram("harness.job.tool_calls", "{call}"),
		searchActions: counter("harness.web_search.actions", "{action}"), searchQueries: counter("harness.web_search.queries", "{query}"),
		mcpOperations: counter("harness.mcp.operations", "{operation}"),
	}
	return values, errors.Join(append(failures, err)...)
}

func (p *Provider) RejectBusy(ctx context.Context) {
	if p != nil {
		p.metrics.rejected.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", "busy")))
	}
}
