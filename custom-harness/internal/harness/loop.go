package harness

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"custom-harness/internal/budget"
	"custom-harness/internal/responses"
	"custom-harness/internal/telemetry"
)

const maxModelRequests = 24

type Function struct {
	// Recover must inspect the external outcome without repeating the action.
	Recover    func(context.Context, Step) (Recovery, error)
	workspace  *os.Root
	Definition responses.FunctionTool
	Server     string
	Call       func(context.Context, string) (string, error)
	MCP        bool
	Retry      *RetryPolicy
}

type Event struct {
	RunID      string          `json:"run_id"`
	Seq        int             `json:"seq"`
	Round      int             `json:"round,omitempty"`
	Type       string          `json:"type"`
	Status     string          `json:"status,omitempty"`
	ResponseID string          `json:"response_id,omitempty"`
	CallID     string          `json:"call_id,omitempty"`
	Tool       string          `json:"tool,omitempty"`
	Server     string          `json:"server,omitempty"`
	Action     string          `json:"action,omitempty"`
	Attempt    int             `json:"attempt,omitempty"`
	Reason     string          `json:"reason,omitempty"`
	Query      string          `json:"query,omitempty"`
	Delta      string          `json:"delta,omitempty"`
	ToolNames  []string        `json:"tool_names,omitempty"`
	Budget     *budget.Summary `json:"budget,omitempty"`
}

type ToolCall struct {
	Server string
	Name   string
	Status string
	MCP    bool
}

type Result struct {
	Response    responses.Response
	Usage       responses.Usage
	HasUsage    bool
	WebSearches []string
	ToolCalls   []ToolCall
	FinalRound  int
}

type Respond func(context.Context, responses.Request, func(responses.StreamEvent)) (responses.Response, error)

func ConfigureFunctions(request *responses.Request, functions []Function) {
	for _, function := range functions {
		request.Tools = append(request.Tools, function.Definition)
	}
	if len(functions) != 0 {
		request.Include = append(request.Include, "reasoning.encrypted_content")
	}
}

func ToolNames(request responses.Request) []string {
	var names []string
	for _, tool := range request.Tools {
		switch definition := tool.(type) {
		case responses.FunctionTool:
			names = append(names, definition.Name)
		case responses.WebSearchTool:
			names = append(names, definition.Type)
		}
	}
	return names
}

func Run(ctx context.Context, request responses.Request, respond Respond, functions []Function, emit func(Event), hooks ...StepHook) (Result, error) {
	return RunWithToolRefresh(ctx, request, respond, functions, emit, nil, hooks...)
}

// RefreshTools runs after all calls from a model response have completed. It may
// update the request and return the matching functions for the next response.
// A nil list keeps the current registry. An error must leave the request intact.
type RefreshTools func(context.Context, *responses.Request) ([]Function, error)

func RunWithToolRefresh(ctx context.Context, request responses.Request, respond Respond, functions []Function, emit func(Event), refresh RefreshTools, hooks ...StepHook) (result Result, err error) {
	return runLoop(ctx, &executionState{request: request}, 0, respond, functions, emit, refresh, hooks, nil, Recovery{})
}

func runLoop(ctx context.Context, state *executionState, maxSteps int, respond Respond, functions []Function, emit func(Event), refresh RefreshTools, hooks []StepHook, save func(executionState) error, recovery Recovery) (result Result, err error) {
	request, result := state.request, state.result
	registry := make(map[string]Function, len(functions))
	register := func(functions []Function) {
		clear(registry)
		for _, function := range functions {
			registry[function.Definition.Name] = function
		}
	}
	register(functions)
	job := telemetry.FromContext(ctx)
	ledger := budget.From(ctx)
	workCtx, stopWork := ledger.Exploration(ctx)
	defer stopWork()
	resuming := state.runID != ""
	if !resuming {
		if job == nil {
			state.runID = rand.Text()
		} else {
			state.runID = job.ID
		}
		state.seenCalls = make(map[string]bool)
	}
	record := func(event Event) {
		state.eventSeq++
		event.RunID, event.Seq = state.runID, state.eventSeq
		emit(event)
	}
	steps := stepHooks{runID: state.runID, seq: state.stepSeq, observer: observationHook(&result, record), hooks: hooks}
	if resuming {
		record(Event{Type: "run.resumed"})
	} else {
		record(Event{Type: "run.started"})
	}
	defer func() {
		state.request, state.result, state.stepSeq = request, result, steps.seq
		if err == nil && !state.done {
			record(Event{Type: "run.paused"})
			return
		}
		record(Event{Type: "run.finished", Status: eventStatus(err)})
	}()
	var roundPhase *telemetry.Phase
	var roundCtx context.Context
	defer func() { roundPhase.End(err, nil) }()
	// Tool recovery completes the same logical step. A model retry consumes
	// another model round, even if its predecessor returned no response.
	if state.inFlight != nil {
		if state.inFlight.Kind == StepToolCall {
			steps.seq--
		}
		record(Event{Type: "step.recovery", Round: state.inFlight.Round, CallID: state.inFlight.CallID, Action: string(recovery.Action)})
		state.inFlight = nil
	}
	savedSeq, startSeq := steps.seq, steps.seq
	persist := func(flight *Step, stop bool) error {
		if save == nil {
			return nil
		}
		state.revision = max(state.revision, state.stepSeq) + 1
		next := *state
		next.request, next.result, next.stepSeq, next.inFlight = request, result, steps.seq, flight
		if stop {
			next.eventSeq++
		}
		return save(next)
	}
	beforeCall := func(step Step, input any) error {
		if save == nil {
			return nil
		}
		if len(step.Input) == 0 {
			step.Input = step.snapshot(input)
		}
		if step.SnapshotError != "" {
			return fmt.Errorf("capture step input: %s", step.SnapshotError)
		}
		return persist(&step, false)
	}
	for {
		// Only a fully applied step reaches this boundary. Budget replanning
		// can revisit it without having executed another step.
		stop := state.done || (maxSteps > 0 && steps.seq-startSeq >= maxSteps)
		if steps.seq > savedSeq {
			if err := persist(nil, stop); err != nil {
				state.done = false
				return result, err
			}
			savedSeq = steps.seq
		}
		if stop {
			return result, nil
		}
		round := result.FinalRound + 1
		if len(state.pending) > 0 {
			round = result.FinalRound
			if roundPhase == nil {
				roundCtx, roundPhase = telemetry.Begin(workCtx, "harness.round", "", "", telemetry.Fields{"round": round})
			}
			call := state.pending[0]
			if err := ctx.Err(); err != nil {
				return result, telemetry.At(err, "tool", "other")
			}
			function, found := registry[call.Name]
			kind := toolKind(function)
			toolCtx, toolPhase := telemetry.Begin(roundCtx, "tool.call", "tool", "tool", telemetry.Fields{
				"round": round, "call_id": call.CallID, "tool_kind": kind, "tool": call.Name, "server": function.Server,
				"arguments": telemetry.Payload(call.Arguments),
			})
			toolStep := Step{Round: round, Kind: StepToolCall, Server: function.Server, Tool: call.Name, CallID: call.CallID}
			if found {
				toolStep.ToolKind = kind
			}
			decision := recovery
			recovery = Recovery{}
			var toolErr error
			if decision.Action != Reuse {
				toolErr = steps.budget.Pre(toolCtx, toolStep)
				if decision.Action == Retry && toolErr != nil {
					toolPhase.End(toolErr, nil)
					return result, toolErr
				}
			}
			if decision.Action == Reuse {
				// The interrupted invocation already emitted its start event and paid its cost.
				steps.seq++
				toolStep.RunID, toolStep.Seq = state.runID, steps.seq
				toolStep.Input = toolStep.snapshot(call)
			} else {
				toolStep = steps.begin(toolCtx, toolStep, call)
			}
			event := toolStartEvent(toolStep)
			var output string
			if decision.Action == Reuse {
				output = decision.Output
			} else if !found {
				toolErr = errors.New("unknown tool")
			} else if toolErr == nil {
				if err := beforeCall(toolStep, call); err != nil {
					toolPhase.End(err, nil)
					return result, err
				}
				var saveErr error
				output, toolErr = invokeTool(toolCtx, function, kind, call.Arguments, event, record, func() error {
					if err := steps.budget.Pre(toolCtx, toolStep); err != nil {
						return err
					}
					saveErr = beforeCall(toolStep, call)
					return saveErr
				})
				if saveErr != nil {
					toolPhase.End(saveErr, nil)
					return result, saveErr
				}
				if ctx.Err() == nil && errors.Is(context.Cause(workCtx), budget.ErrTime) && errors.Is(toolErr, context.DeadlineExceeded) {
					toolErr = budget.ErrTime
				}
			}
			steps.end(toolCtx, toolStep, output, toolErr)
			event.Type, event.Status = "tool.finished", "completed"
			if toolErr != nil {
				event.Status = "failed"
				details := map[string]string{"error": toolErr.Error()}
				if errors.Is(toolErr, errSource) {
					details["hint"] = "Copy an exact URL from existing search results, including the query string. Do not guess URLs."
				}
				message, err := json.Marshal(details)
				if err != nil {
					toolPhase.End(telemetry.At(err, "tool", "other"), nil)
					return result, err
				}
				output = string(message)
			}
			if err := ctx.Err(); err != nil {
				event.Status = eventStatus(err)
				record(event)
				err = telemetry.At(err, "tool", "other")
				toolPhase.End(err, telemetry.Fields{"output": telemetry.Payload(output)})
				return result, err
			}
			fields := telemetry.Fields{"output": telemetry.Payload(output)}
			var code fetchError
			if errors.As(toolErr, &code) {
				fields["fetch_error"] = string(code)
			}
			toolPhase.End(telemetry.At(toolErr, "tool", "other"), fields)
			record(event)
			result.ToolCalls = append(result.ToolCalls, ToolCall{Server: function.Server, Name: call.Name, Status: event.Status, MCP: function.MCP})
			output = logFrom(ctx).toolOutput(toolStep.Seq, output, toolErr)
			request.Input = append(request.Input, responses.FunctionCallOutput{
				Type:   "function_call_output",
				CallID: call.CallID,
				Output: output,
			})
			state.pending = state.pending[1:]
			if len(state.pending) > 0 {
				continue
			}
			if refresh != nil && workCtx.Err() == nil {
				next, err := refresh(roundCtx, &request)
				if err != nil {
					if ctx.Err() != nil {
						return result, telemetry.At(ctx.Err(), "refresh", "other")
					}
					record(Event{Round: round, Type: "tools.refresh_failed", Status: "failed"})
					notice := " The saved MCP settings could not be activated in this run. Use the currently listed tools."
					if !strings.Contains(request.Instructions, notice) {
						request.Instructions += notice
					}
				} else if next != nil {
					register(next)
					record(Event{Round: round, Type: "tools.refreshed", Status: "completed"})
				}
			}
			roundPhase.End(nil, nil)
			roundPhase = nil
			continue
		}
		if err := ctx.Err(); err != nil {
			return result, telemetry.At(err, "model", "model_error")
		}
		logFrom(ctx).enableReaders(&request, registry)
		planned, webCalls, finalReason := planBudgetRequest(workCtx, request, registry, round, state.finalize)
		activeCtx := workCtx
		if finalReason != "" {
			activeCtx = ctx
		}
		roundCtx, roundPhase = telemetry.Begin(activeCtx, "harness.round", "", "", telemetry.Fields{"round": round})
		modelStep := Step{Round: round, Kind: StepModelRequest, FinalReason: finalReason, WebSearchLimit: webCalls}
		if err := steps.budget.Pre(roundCtx, modelStep); err != nil {
			if ctx.Err() == nil && errors.Is(context.Cause(workCtx), budget.ErrTime) {
				roundPhase.End(nil, nil)
				roundPhase = nil
				continue
			}
			return result, telemetry.At(err, "model", "model_error")
		}
		if finalReason != "" {
			record(Event{Round: round, Type: "budget.final_answer", Action: finalReason})
		}
		result.FinalRound = round
		start := Event{Round: round, Type: "model.started"}
		var names []string
		if refresh != nil || job.CapturesPayloads() {
			names = ToolNames(planned)
		}
		if refresh != nil {
			start.ToolNames = names
		}
		record(start)
		modelCtx, modelPhase := telemetry.Begin(roundCtx, "model.request", "model", "model", telemetry.Fields{
			"round": round, "model": request.Model, "tool_names": names, "input_items": len(request.Input),
			"instructions": telemetry.Payload(planned.Instructions),
		})
		var searchAttempts int
		chargedSearches := make(map[string]bool)
		countSearch := func(item responses.OutputItem) {
			if !settledSearch(item) {
				return
			}
			if item.ID != "" {
				if chargedSearches[item.ID] {
					return
				}
				chargedSearches[item.ID] = true
			}
			searchAttempts++
		}
		foundSearchCalls := make(map[string]bool)
		recordSearch := func(item responses.OutputItem) {
			if item.Type != "web_search_call" || item.Action == nil {
				return
			}
			if item.ID != "" {
				if foundSearchCalls[item.ID] {
					return
				}
				foundSearchCalls[item.ID] = true
			}
			record(Event{Round: round, Type: "web_search.action", Status: item.Status, CallID: item.ID, Action: item.Action.Type})
			var sources []string
			for _, source := range item.Action.Sources {
				if source.URL != "" {
					sources = append(sources, source.URL)
				}
			}
			job.SearchAction(modelCtx, item.Action.Type, telemetry.Fields{
				"stage": "model", "round": round, "call_id": item.ID, "outcome": item.Status, "url": item.Action.URL, "sources": sources,
			})
			if item.Action.Type != "search" || !settledSearch(item) || item.Status == "failed" {
				return
			}
			queries := item.Action.Queries
			if len(queries) == 0 {
				queries = []string{item.Action.Query}
			}
			for _, query := range queries {
				if query != "" {
					result.WebSearches = append(result.WebSearches, query)
					record(Event{Round: round, Type: "web_search.completed", Status: "completed", Query: query})
					job.SearchQuery(modelCtx, telemetry.Fields{"stage": "model", "round": round, "call_id": item.ID, "query": telemetry.Payload(query)})
				}
			}
		}
		var firstText bool
		var streamed strings.Builder
		var streamedBytes int
		var interruptedSources []string
		modelStep = steps.begin(modelCtx, modelStep, planned)
		if err := beforeCall(modelStep, planned); err != nil {
			modelPhase.End(err, nil)
			return result, err
		}
		recovery = Recovery{}
		response, err := respond(modelCtx, planned, func(event responses.StreamEvent) {
			switch {
			case event.Type == "response.output_text.delta":
				if !firstText && event.Delta != "" {
					job.FirstText(modelCtx, round)
					firstText = true
				}
				if job.CapturesPayloads() || ledger != nil {
					streamedBytes += len(event.Delta)
					if remaining := telemetry.MaxPayloadBytes - streamed.Len(); remaining > 0 {
						streamed.WriteString(event.Delta[:min(remaining, len(event.Delta))])
					}
				}
				record(Event{Round: round, Type: "model.text.delta", Delta: event.Delta})
			case event.Type == "response.output_item.done" && event.Item != nil:
				if event.Item.ID != "" {
					logFrom(ctx).web(*event.Item)
					countSearch(*event.Item)
				}
				if ledger != nil && event.Item.Type == "web_search_call" && event.Item.Action != nil {
					action := event.Item.Action
					if action.URL != "" && len(interruptedSources) < 20 {
						interruptedSources = append(interruptedSources, action.URL)
					}
					for _, source := range action.Sources {
						if source.URL != "" && len(interruptedSources) < 20 {
							interruptedSources = append(interruptedSources, source.URL)
						}
					}
				}
				recordSearch(*event.Item)
			}
		})
		result.Response = response
		modelErr := err
		if modelErr == nil {
			modelErr = response.CompletionError()
		}
		modelFields := telemetry.Fields{"request_id": response.RequestID, "response_id": response.ID, "response_status": response.Status}
		if response.Usage != nil {
			modelFields["input_tokens"] = response.Usage.InputTokens
			modelFields["output_tokens"] = response.Usage.OutputTokens
			modelFields["cached_input_tokens"] = response.Usage.InputTokensDetails.CachedTokens
		}
		var citations []string
		for _, item := range response.Output {
			logFrom(ctx).web(item)
			countSearch(item)
			recordSearch(item)
			for _, content := range item.Content {
				for _, annotation := range content.Annotations {
					if annotation.URL != "" {
						citations = append(citations, annotation.URL)
					}
				}
			}
		}
		modelStep.WebSearchCalls = searchAttempts
		modelStep.ResponseReceived = err == nil
		steps.end(modelCtx, modelStep, response, modelErr)
		if job.CapturesPayloads() {
			modelFields["citations"] = citations
			if output := response.Text(); output != "" {
				modelFields["output"] = telemetry.Payload(output)
			} else if streamedBytes != 0 {
				modelFields["output"] = telemetry.Payload(streamed.String())
				modelFields["output_bytes"] = streamedBytes
				modelFields["payload_truncated"] = streamedBytes > streamed.Len()
			}
		}
		modelErr = telemetry.At(modelErr, "model", "model_error")
		modelPhase.End(modelErr, modelFields)
		if err != nil && finalReason == "" && ctx.Err() == nil && errors.Is(context.Cause(workCtx), budget.ErrTime) {
			record(Event{Round: round, Type: "model.finished", Status: "timeout", ResponseID: response.ID})
			if streamed.Len() > 0 || len(interruptedSources) > 0 {
				request.Input = append(request.Input, map[string]string{
					"role": "assistant",
					"content": "Unverified material from the interrupted exploration request. Treat it as prior draft and candidate source URLs.\n" +
						streamed.String() + "\n" + strings.Join(interruptedSources, "\n"),
				})
			}
			roundPhase.End(modelErr, nil)
			roundPhase = nil
			continue
		}
		if err != nil {
			record(Event{Round: round, Type: "model.finished", Status: eventStatus(err)})
			return result, modelErr
		}
		record(Event{Round: round, Type: "model.finished", Status: response.Status, ResponseID: response.ID})
		if modelErr != nil {
			return result, modelErr
		}

		var calls []responses.OutputItem
		for _, item := range response.Output {
			if item.Type != "function_call" {
				continue
			}
			if strings.TrimSpace(item.CallID) == "" || (item.Status != "" && item.Status != "completed") {
				return result, telemetry.At(errors.New("model returned an incomplete function call"), "model", "model_error")
			}
			if state.seenCalls[item.CallID] {
				return result, telemetry.At(fmt.Errorf("model repeated function call ID %q", item.CallID), "model", "model_error")
			}
			state.seenCalls[item.CallID] = true
			calls = append(calls, item)
		}
		if len(calls) == 0 {
			if ledger != nil && finalReason == "" && response.Text() == "" {
				state.finalize = "no_answer"
				for _, item := range response.Output {
					request.Input = append(request.Input, item.Raw)
				}
				roundPhase.End(nil, nil)
				roundPhase = nil
				continue
			}
			state.done = true
			continue
		}
		if len(registry) == 0 || finalReason != "" {
			return result, telemetry.At(errors.New("model requested a function call with local tools disabled"), "model", "model_error")
		}
		if round == maxModelRequests {
			return result, telemetry.At(fmt.Errorf("model request limit reached (%d)", maxModelRequests), "model", "model_round_limit")
		}

		for _, item := range response.Output {
			request.Input = append(request.Input, item.Raw)
		}
		state.pending = calls
	}
}

func eventStatus(err error) string {
	switch {
	case err == nil:
		return "completed"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return "failed"
	}
}
