package harness

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http/httptrace"
	"net/url"
	"slices"
	"sync/atomic"
	"syscall"
	"time"

	"custom-harness/internal/budget"
	"custom-harness/internal/telemetry"
)

const (
	connectionRefused = "connection_refused"
	connectTimeout    = "connect_timeout"
)

type RetryPolicy struct {
	ReadOnly    bool     `json:"read_only"`
	MaxAttempts int      `json:"max_attempts"`
	On          []string `json:"on"`
	BackoffMS   int      `json:"backoff_ms"`
}

func (policy RetryPolicy) Validate() error {
	if !policy.ReadOnly {
		return errors.New("retry requires read_only: true")
	}
	if policy.MaxAttempts != 2 {
		return errors.New("retry max_attempts must be 2 (the first call and one retry)")
	}
	if maxDelay := int(budget.JobTimeout / time.Millisecond); policy.BackoffMS < 0 || policy.BackoffMS > maxDelay {
		return fmt.Errorf("retry backoff_ms must be between 0 and %d", maxDelay)
	}
	if len(policy.On) == 0 {
		return errors.New("retry on must contain at least one connection error")
	}
	seen := make(map[string]bool, len(policy.On))
	for _, cause := range policy.On {
		if (cause != connectionRefused && cause != connectTimeout) || seen[cause] {
			return fmt.Errorf("unsupported or duplicate retry error %q", cause)
		}
		seen[cause] = true
	}
	return nil
}

func invokeTool(ctx context.Context, tool Function, kind, arguments string, event Event, record func(Event)) (string, error) {
	action := toolAction(kind)
	if err := budget.Spend(ctx, action); err != nil {
		return "", err
	}
	if tool.Retry == nil {
		telemetry.FromContext(ctx).ToolStarted(kind)
		return tool.Call(ctx, arguments)
	}

	output, err, cause := toolAttempt(ctx, tool, kind, arguments, 1, event, record)
	if !slices.Contains(tool.Retry.On, cause) {
		return output, err
	}
	delay := time.Duration(tool.Retry.BackoffMS) * time.Millisecond
	if stop := waitForRetry(ctx, action, delay); stop != nil {
		recordRetrySkipped(ctx, event, stop, record)
		return output, err
	}
	if stop := budget.Spend(ctx, action); stop != nil {
		recordRetrySkipped(ctx, event, stop, record)
		return output, err
	}
	output, err, _ = toolAttempt(ctx, tool, kind, arguments, 2, event, record)
	return output, err
}

func waitForRetry(ctx context.Context, action string, delay time.Duration) error {
	if err := budget.Check(ctx, action); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= delay {
		return context.DeadlineExceeded
	}
	if delay == 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func toolAttempt(ctx context.Context, tool Function, kind, arguments string, attempt int, event Event, record func(Event)) (string, error, string) {
	job := telemetry.FromContext(ctx)
	job.ToolStarted(kind)
	attemptCtx, phase := telemetry.Begin(ctx, "tool.attempt", "tool.attempt", "", telemetry.Fields{
		"call_id": event.CallID, "tool": event.Tool, "server": event.Server, "tool_kind": kind, "attempt": attempt,
	})
	var dialing, connected atomic.Bool
	attemptCtx = httptrace.WithClientTrace(attemptCtx, &httptrace.ClientTrace{
		ConnectStart: func(_, _ string) { dialing.Store(true) },
		GotConn:      func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	output, err := tool.Call(attemptCtx, arguments)
	var cause string
	if !connected.Load() {
		cause = dialFailure(err, dialing.Load())
	}
	fields := telemetry.Fields{}
	if cause != "" {
		fields["retry_cause"] = cause
	}
	phase.End(err, fields)
	event.Type, event.Status, event.Attempt, event.Reason = "tool.attempt.finished", eventStatus(err), attempt, cause
	record(event)
	return output, err, cause
}

// A POST error after the transport obtained a connection has an uncertain
// outcome. In particular a timeout may have occurred while reading a response.
func dialFailure(err error, dialing bool) string {
	var request *url.Error
	if !errors.As(err, &request) || request.Op != "Post" {
		return ""
	}
	var dial *net.OpError
	if errors.As(request, &dial) && dial.Op == "dial" {
		if errors.Is(dial, syscall.ECONNREFUSED) {
			return connectionRefused
		}
		if dial.Timeout() {
			return connectTimeout
		}
	}
	// The call deadline can race the transport's own dial timeout.
	if dialing && request.Timeout() {
		return connectTimeout
	}
	return ""
}

func recordRetrySkipped(ctx context.Context, event Event, err error, record func(Event)) {
	reason := "deadline"
	switch {
	case errors.Is(err, budget.ErrCredits):
		reason = "credits"
	case errors.Is(err, context.Canceled):
		reason = "cancelled"
	}
	event.Type, event.Reason = "tool.retry_skipped", reason
	record(event)
	telemetry.FromContext(ctx).Log(ctx, event.Type, telemetry.Fields{"reason": reason, "tool": event.Tool, "server": event.Server})
}
