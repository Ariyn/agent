package harness

import (
	"context"

	"custom-harness/internal/responses"
	"custom-harness/internal/telemetry"
)

func toolStartEvent(s Step) Event {
	return Event{Round: s.Round, Type: "tool.started", Tool: s.Tool, CallID: s.CallID, Server: s.Server}
}

// observationHook runs once per logical step. Attempt counts and streaming
// events stay at their source, where their timing and outcome are known.
func observationHook(result *Result, record func(Event)) StepHook {
	return StepHook{
		Pre: func(ctx context.Context, s Step) {
			switch s.Kind {
			case StepModelRequest:
				telemetry.FromContext(ctx).ModelStarted()
			case StepToolCall:
				record(toolStartEvent(s))
			}
		},
		Post: func(ctx context.Context, s Step) {
			if s.Kind != StepModelRequest || s.Usage == nil {
				return
			}
			u := s.Usage
			result.AddUsage(u)
			telemetry.FromContext(ctx).Usage(ctx, u.InputTokens, u.OutputTokens, u.InputTokensDetails.CachedTokens)
		},
	}
}

func (result *Result) AddUsage(u *responses.Usage) {
	if u == nil {
		return
	}
	result.HasUsage = true
	result.Usage.InputTokens += u.InputTokens
	result.Usage.OutputTokens += u.OutputTokens
	result.Usage.InputTokensDetails.CachedTokens += u.InputTokensDetails.CachedTokens
	result.Usage.InputTokensDetails.CacheWriteTokens += u.InputTokensDetails.CacheWriteTokens
	result.Usage.OutputTokensDetails.ReasoningTokens += u.OutputTokensDetails.ReasoningTokens
}
