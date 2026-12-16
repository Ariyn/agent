package telemetry

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"maps"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

type Fields map[string]any

type jobKey struct{}
type callKey struct{}
type roundKey struct{}

type Job struct {
	ID       string
	provider *Provider
	ctx      context.Context
	root     trace.Span
	started  time.Time
	sampled  bool
	seq      int64
	first    bool
	rounds   int64
	input    int64
	output   int64
	cached   int64
	tools    map[string]int64
}

func FromContext(ctx context.Context) *Job {
	job, _ := ctx.Value(jobKey{}).(*Job)
	return job
}

func CallID(ctx context.Context) string {
	id, _ := ctx.Value(callKey{}).(string)
	return id
}

func selected(id string, basisPoints uint64) bool {
	digest := sha256.Sum256([]byte(id))
	return binary.BigEndian.Uint64(digest[:8])%10_000 < basisPoints
}

func (p *Provider) StartJob(ctx context.Context, entrypoint, prompt string) (context.Context, *Job) {
	return p.StartJobWithID(ctx, entrypoint, prompt, rand.Text())
}

// StartJobWithID starts a new trace for a known logical job.
func (p *Provider) StartJobWithID(ctx context.Context, entrypoint, prompt, id string) (context.Context, *Job) {
	job := &Job{ID: id, provider: p, started: time.Now()}
	ctx = context.WithValue(ctx, jobKey{}, job)
	if p == nil {
		job.ctx = ctx
		return ctx, job
	}
	job.sampled = selected(job.ID, p.sampleBasisPoints)
	job.tools = make(map[string]int64)
	opts := []trace.SpanStartOption{trace.WithNewRoot(), trace.WithTimestamp(job.started),
		trace.WithAttributes(attribute.String("job_id", job.ID), attribute.String("entrypoint", entrypoint))}
	if parent := trace.SpanContextFromContext(ctx); parent.IsValid() {
		opts = append(opts, trace.WithLinks(trace.Link{SpanContext: parent}))
	}
	ctx, job.root = p.tracer.Start(ctx, "harness.job", opts...)
	job.ctx = ctx
	p.metrics.active.Add(ctx, 1)
	fields := Fields{"entrypoint": entrypoint, "prompt": Payload(prompt)}
	if deadline, ok := ctx.Deadline(); ok {
		fields["budget_ms"] = max(0, deadline.Sub(job.started).Milliseconds())
	}
	job.Log(ctx, "run.started", fields)
	return ctx, job
}

type Failure struct {
	Stage, Reason string
	err           error
}

func (f *Failure) Error() string { return f.err.Error() }
func (f *Failure) Unwrap() error { return f.err }

// At records the innermost failing stage without changing errors.Is behavior.
func At(err error, stage, reason string) error {
	if err == nil {
		return nil
	}
	var failure *Failure
	if errors.As(err, &failure) {
		return err
	}
	return &Failure{Stage: stage, Reason: reason, err: err}
}

func Outcome(err error) string {
	switch {
	case err == nil:
		return "completed"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	default:
		return "failed"
	}
}

func failureReason(err error) (stage, reason string) {
	stage, reason = "prepare", "other"
	var failure *Failure
	if errors.As(err, &failure) {
		stage, reason = failure.Stage, failure.Reason
	}
	switch Outcome(err) {
	case "timeout":
		reason = "deadline_exceeded"
	case "cancelled":
		reason = "cancelled"
	}
	return stage, reason
}

func (j *Job) Finish(err error, answer string) {
	if j.provider == nil {
		return
	}
	ctx := context.WithoutCancel(j.ctx)
	end := time.Now()
	outcome := Outcome(err)
	fields := Fields{
		"outcome": outcome, "duration_ms": end.Sub(j.started).Milliseconds(), "rounds": j.rounds,
		"input_tokens": j.input, "output_tokens": j.output, "cached_input_tokens": j.cached,
		"output": Payload(answer),
	}
	m := j.provider.metrics
	if err != nil {
		stage, reason := failureReason(err)
		fields["stage"], fields["reason"], fields["error"] = stage, reason, Payload(err.Error())
		m.stopped.Add(ctx, 1, metric.WithAttributes(attribute.String("stage", stage), attribute.String("reason", reason)))
		j.root.SetAttributes(attribute.String("stage", stage), attribute.String("reason", reason))
		j.root.SetStatus(codes.Error, reason)
	}
	j.root.SetAttributes(attribute.String("outcome", outcome), attribute.Int64("rounds", j.rounds))
	j.Log(ctx, "run.finished", fields)
	j.root.End(trace.WithTimestamp(end))
	labels := metric.WithAttributes(attribute.String("outcome", outcome))
	m.jobDuration.Record(ctx, end.Sub(j.started).Seconds(), labels)
	m.finished.Add(ctx, 1, labels)
	m.active.Add(ctx, -1)
	m.rounds.Record(ctx, j.rounds)
	for _, kind := range []string{"local", "mcp", "hosted", "internal"} {
		m.tools.Record(ctx, j.tools[kind], metric.WithAttributes(attribute.String("tool_kind", kind)))
	}
}

func (j *Job) CapturesPayloads() bool { return j != nil && j.sampled }

func (j *Job) Log(ctx context.Context, event string, fields Fields) {
	if !j.CapturesPayloads() {
		return
	}
	var record log.Record
	now := time.Now()
	record.SetTimestamp(now)
	record.SetBody(log.StringValue(event))
	record.SetEventName(event)
	record.SetSeverity(log.SeverityInfo)
	record.SetSeverityText("INFO")
	if outcome, _ := fields["outcome"].(string); outcome == "failed" || outcome == "timeout" {
		record.SetSeverity(log.SeverityWarn)
		record.SetSeverityText("WARN")
	}
	j.seq++
	record.AddAttributes(log.String("event", event), log.String("job_id", j.ID), log.Int64("seq", j.seq), log.Int64("elapsed_ms", now.Sub(j.started).Milliseconds()))
	if round, ok := ctx.Value(roundKey{}).(int); ok && fields["round"] == nil {
		record.AddAttributes(log.Int("round", round))
	}
	if id := CallID(ctx); id != "" && fields["call_id"] == nil {
		record.AddAttributes(log.String("call_id", id))
	}
	redact := j.provider.redact
	for key, value := range fields {
		switch typed := value.(type) {
		case Payload:
			clean, truncated := redact.payload(string(typed))
			record.AddAttributes(log.String(key, clean))
			if truncated {
				record.AddAttributes(log.Bool("payload_truncated", true), log.Int(key+"_bytes", len(typed)))
			}
		case string:
			clean, _ := truncateText(redact.text(typed))
			record.AddAttributes(log.String(key, clean))
		case int:
			record.AddAttributes(log.Int(key, typed))
		case int64:
			record.AddAttributes(log.Int64(key, typed))
		case bool:
			record.AddAttributes(log.Bool(key, typed))
		case []string:
			values := make([]log.Value, 0, len(typed))
			for _, item := range typed {
				clean, _ := truncateText(redact.text(item))
				values = append(values, log.StringValue(clean))
			}
			record.AddAttributes(log.Slice(key, values...))
		}
	}
	j.provider.logger.Emit(context.WithoutCancel(ctx), record)
}

type Phase struct {
	ctx          context.Context
	job          *Job
	span         trace.Span
	start        time.Time
	event, stage string
	fields       Fields
}

// Begin records a span and its start/end logs. An empty stage denotes a nested
// span whose time is already represented by its parent in stage metrics.
func Begin(ctx context.Context, name, event, stage string, fields Fields) (context.Context, *Phase) {
	job := FromContext(ctx)
	if job == nil || job.provider == nil {
		return ctx, nil
	}
	if id, ok := fields["call_id"].(string); ok {
		ctx = context.WithValue(ctx, callKey{}, id)
	}
	if round, ok := fields["round"].(int); ok {
		ctx = context.WithValue(ctx, roundKey{}, round)
	}
	start := time.Now()
	ctx, span := job.provider.tracer.Start(ctx, name, trace.WithTimestamp(start))
	p := &Phase{ctx: ctx, job: job, span: span, start: start, event: event, stage: stage, fields: maps.Clone(fields)}
	if p.fields == nil {
		p.fields = Fields{}
	}
	if stage != "" {
		p.fields["stage"] = stage
	}
	if event != "" {
		job.Log(ctx, event+".started", p.fields)
	}
	maps.DeleteFunc(p.fields, func(_ string, value any) bool {
		_, payload := value.(Payload)
		return payload
	})
	return ctx, p
}

func (p *Phase) End(err error, fields Fields) { p.EndAs("", err, fields) }

func (p *Phase) EndAs(event string, err error, fields Fields) {
	if p == nil {
		return
	}
	end := time.Now()
	outcome := Outcome(err)
	maps.Copy(p.fields, fields)
	p.fields["outcome"] = outcome
	p.fields["duration_ms"] = end.Sub(p.start).Milliseconds()
	if err != nil {
		p.fields["error"] = Payload(err.Error())
		_, reason := failureReason(err)
		p.fields["reason"] = reason
		p.span.SetStatus(codes.Error, reason)
	}
	if p.span.IsRecording() {
		for key, value := range p.fields {
			switch value := value.(type) {
			case string:
				clean, _ := truncateText(p.job.provider.redact.text(value))
				p.span.SetAttributes(attribute.String(key, clean))
			case int:
				p.span.SetAttributes(attribute.Int(key, value))
			case int64:
				p.span.SetAttributes(attribute.Int64(key, value))
			case bool:
				p.span.SetAttributes(attribute.Bool(key, value))
			}
		}
	}
	if event == "" && p.event != "" {
		event = p.event + ".finished"
	}
	if event != "" {
		p.job.Log(p.ctx, event, p.fields)
	}
	if p.stage != "" {
		p.job.provider.metrics.stageDuration.Record(p.ctx, end.Sub(p.start).Seconds(),
			metric.WithAttributes(attribute.String("stage", p.stage), attribute.String("outcome", outcome)))
	}
	p.span.End(trace.WithTimestamp(end))
}

func (j *Job) ModelStarted() {
	if j != nil && j.provider != nil {
		j.rounds++
	}
}

func (j *Job) Usage(ctx context.Context, input, output, cached int) {
	if j == nil || j.provider == nil {
		return
	}
	inputCount, outputCount, cachedCount := int64(max(input, 0)), int64(max(output, 0)), int64(max(cached, 0))
	j.input += inputCount
	j.output += outputCount
	j.cached += cachedCount
	m := j.provider.metrics
	m.tokens.Add(ctx, inputCount, metric.WithAttributes(attribute.String("direction", "input")))
	m.tokens.Add(ctx, outputCount, metric.WithAttributes(attribute.String("direction", "output")))
	m.cached.Add(ctx, cachedCount)
}

func (j *Job) FirstText(ctx context.Context, round int) {
	if j == nil || j.provider == nil {
		return
	}
	if !j.first {
		j.first = true
		j.provider.metrics.firstText.Record(ctx, time.Since(j.started).Seconds())
	}
	j.Log(ctx, "model.first_text", Fields{"stage": "model", "round": round})
}

func (j *Job) ToolStarted(kind string) {
	if j != nil && j.provider != nil {
		j.tools[kind]++
	}
}

func (j *Job) SearchAction(ctx context.Context, action string, fields Fields) {
	if j == nil || j.provider == nil {
		return
	}
	j.ToolStarted("hosted")
	metricAction := action
	switch metricAction {
	case "search", "open_page", "find_in_page":
	default:
		metricAction = "other"
	}
	j.provider.metrics.searchActions.Add(ctx, 1, metric.WithAttributes(attribute.String("action", metricAction)))
	fields["action"] = action
	j.Log(ctx, "web_search.action", fields)
}

func (j *Job) SearchQuery(ctx context.Context, fields Fields) {
	if j != nil && j.provider != nil {
		j.provider.metrics.searchQueries.Add(ctx, 1)
		j.Log(ctx, "web_search.completed", fields)
	}
}

func (j *Job) MCPOperation(ctx context.Context, operation string, err error) {
	if j != nil && j.provider != nil {
		j.provider.metrics.mcpOperations.Add(ctx, 1, metric.WithAttributes(attribute.String("operation", operation), attribute.String("outcome", Outcome(err))))
	}
}
