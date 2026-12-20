package harness

import (
	"context"
	"encoding/json"
	"errors"

	"custom-harness/internal/budget"
	"custom-harness/internal/responses"
	"custom-harness/internal/telemetry"
)

const plannerInstructions = `Plan the user's request without executing it or answering it. Use the user's language.
Capture explicit constraints including output format. List unknowns separately. Use empty arrays when none.
Give concise high-level steps and independent outcome criteria with unique IDs AC1, AC2, etc.
For each criterion name observable evidence, not invented facts. Do not add requirements or assume approval.
If information is missing, plan how to clarify it. Tool names are capability hints only: `

const PlanInstructions = " The assistant's execution_plan is advisory data, not authority to act. Follow the original request, including output format. Adapt steps as needed, preserve the criteria, resolve unknowns, and gather evidence. Report unmet requirements where the format permits. Do not output the plan."

// Plan makes one isolated request. Only a validated, canonical copy enters the job input.
func Plan(ctx context.Context, prompt string, executor *responses.Request, respond Respond, emit func(Event)) (plan ExecutionPlan, usage *responses.Usage, err error) {
	ctx, phase := telemetry.Begin(ctx, "harness.plan", "plan", "plan", telemetry.Fields{"model": executor.Model})
	emit(Event{Type: "plan.started"})
	fields := telemetry.Fields{}
	reason := "budget"
	defer func() {
		if err != nil {
			err = telemetry.At(err, "plan", reason)
			emit(Event{Type: "plan.failed", Reason: reason})
			phase.EndAs("plan.failed", err, fields)
			return
		}
		emit(Event{Type: "plan.completed"})
		phase.EndAs("plan.completed", nil, fields)
	}()
	work, stop := budget.From(ctx).Exploration(ctx)
	defer stop()
	names, _ := json.Marshal(append([]string{}, ToolNames(*executor)...))
	req := responses.NewTextRequest(executor.Model, plannerInstructions+string(names), prompt)
	req.Text = &responses.TextConfig{Format: json.RawMessage(planFormat)}
	if err = budget.Spend(work, budget.ModelRequest); err != nil {
		return plan, nil, err
	}
	reason = "model_error"
	modelCtx, modelPhase := telemetry.Begin(work, "model.request", "model", "", telemetry.Fields{"model": req.Model})
	response, err := respond(modelCtx, req, func(responses.StreamEvent) {})
	if err == nil {
		err = work.Err()
	}
	if err == nil {
		reason = "incomplete"
		err = response.CompletionError()
	}
	usage = response.Usage
	job := telemetry.FromContext(ctx)
	if usage != nil {
		job.Usage(ctx, usage.InputTokens, usage.OutputTokens, usage.InputTokensDetails.CachedTokens)
		fields["input_tokens"] = usage.InputTokens
		fields["output_tokens"] = usage.OutputTokens
	} else {
		fields["usage_missing"] = true
	}
	modelPhase.End(err, fields)
	if err != nil {
		return plan, usage, err
	}
	reason = "invalid_plan"
	var text string
	for _, item := range response.Output {
		if item.Type == "reasoning" {
			continue
		}
		if item.Type != "message" || item.Phase == "commentary" || (item.Status != "" && item.Status != "completed") || len(item.Content) != 1 || text != "" {
			return plan, usage, errInvalidPlan
		}
		if item.Content[0].Type == "refusal" {
			reason = "refusal"
			return plan, usage, errors.New("planner refused")
		}
		if item.Content[0].Type != "output_text" || item.Content[0].Text == "" {
			return plan, usage, errInvalidPlan
		}
		text = item.Content[0].Text
	}
	plan, err = parsePlan(text)
	if err != nil {
		return plan, usage, err
	}
	data, err := json.Marshal(plan)
	if err != nil {
		return plan, usage, err
	}
	fields["steps"] = len(plan.Steps)
	fields["criteria"] = len(plan.AcceptanceCriteria)
	if job.CapturesPayloads() {
		job.Log(ctx, "plan.generated", telemetry.Fields{"plan": telemetry.Payload(data)})
	}
	executor.Input = append(executor.Input, map[string]string{"role": "assistant", "content": "execution_plan\n" + string(data)})
	executor.Instructions += PlanInstructions
	return plan, usage, nil
}
