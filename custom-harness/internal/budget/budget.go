package budget

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"custom-harness/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const (
	JobTimeout       = 120 * time.Second
	RepairJobTimeout = 150 * time.Second

	Prepare      = "prepare"
	ModelRequest = "model_request"
	LocalTool    = "local_tool"
	InternalTool = "internal_tool"
	MCPConnect   = "mcp_connect"
	MCPListTools = "mcp_list_tools"
	MCPTool      = "mcp_tool"
	WebSearch    = "web_search"
)

var (
	ErrCredits = errors.New("exploration credit budget exhausted")
	ErrTime    = errors.New("time reserved for final answer")
)

type Config struct {
	Credits            int            `json:"credits"`
	FinalAnswerSeconds int            `json:"final_answer_seconds"`
	Weights            map[string]int `json:"weights"`
}

func Load(path string) (*Config, error) {
	if path == "" {
		return nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open budget file: %w", err)
	}
	defer file.Close()
	var config Config
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return nil, fmt.Errorf("read budget file: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("budget file must contain one JSON object")
	}
	actions := []string{Prepare, ModelRequest, LocalTool, InternalTool, MCPConnect, MCPListTools, MCPTool, WebSearch}
	for _, action := range actions {
		if config.Weights[action] <= 0 {
			return nil, fmt.Errorf("budget weight %q must be a positive integer", action)
		}
	}
	if len(config.Weights) != len(actions) {
		return nil, errors.New("budget contains an unknown action weight")
	}
	if config.Credits < config.Weights[ModelRequest] || config.Credits-config.Weights[ModelRequest] < config.Weights[Prepare] {
		return nil, errors.New("budget credits must cover preparation and a final model request")
	}
	if config.FinalAnswerSeconds <= 0 || config.FinalAnswerSeconds >= int(JobTimeout/time.Second) {
		return nil, fmt.Errorf("budget final_answer_seconds must be between 1 and %d", int(JobTimeout/time.Second)-1)
	}
	return &config, nil
}

type Usage struct {
	Count   int `json:"count"`
	Credits int `json:"credits"`
}

type Summary struct {
	Limit               int              `json:"limit"`
	ConsumedCredits     int              `json:"consumed_credits"`
	Spent               int              `json:"spent"`
	Remaining           int              `json:"remaining"`
	FinalAnswerReserved int              `json:"final_answer_reserved"`
	FinalAnswerSeconds  int              `json:"final_answer_seconds"`
	FinalAnswerReason   string           `json:"final_answer_reason,omitempty"`
	UnconfirmedCredits  int              `json:"unconfirmed_credits,omitempty"`
	WebCallsUnconfirmed int              `json:"web_calls_charged_unconfirmed,omitempty"`
	WebCallsOverLimit   int              `json:"web_calls_over_limit,omitempty"`
	Actions             map[string]Usage `json:"actions"`
}

// Ledger belongs to one job. The model stream and tool dispatcher update it
// synchronously, including tool preparation and refresh.
type Ledger struct {
	config        *Config
	spent         int
	repairReserve int
	webReserve    int
	unconfirmed   int
	overLimit     int
	finalReason   string
	actions       map[string]Usage
}

type ledgerKey struct{}

func Start(ctx context.Context, config *Config) (context.Context, *Ledger) {
	if config == nil {
		return ctx, nil
	}
	ledger := &Ledger{config: config, actions: make(map[string]Usage)}
	return context.WithValue(ctx, ledgerKey{}, ledger), ledger
}

func From(ctx context.Context) *Ledger {
	ledger, _ := ctx.Value(ledgerKey{}).(*Ledger)
	return ledger
}

func (l *Ledger) Exploration(ctx context.Context) (context.Context, context.CancelFunc) {
	if l != nil {
		if deadline, ok := ctx.Deadline(); ok {
			reserved := time.Duration(l.config.FinalAnswerSeconds) * time.Second
			return context.WithDeadlineCause(ctx, deadline.Add(-reserved), ErrTime)
		}
	}
	return ctx, func() {}
}

func (l *Ledger) Weight(action string) int { return l.config.Weights[action] }

// Interrupted searches consume the full reservation for the rest of the job.
// Only confirmed attempts contribute to spent and per-action usage.
func (l *Ledger) consumed() int {
	return l.spent + l.unconfirmed*l.Weight(WebSearch)
}

// remaining includes the final answer allowance.
func (l *Ledger) remaining() int {
	return l.config.Credits - l.consumed()
}

func (l *Ledger) Available() int {
	if l.overLimit > 0 {
		return 0
	}
	return l.remaining() - l.Weight(ModelRequest) - l.webReserve - l.repairReserve
}

func (l *Ledger) WebOverrun() bool { return l.overLimit > 0 }

func Check(ctx context.Context, action string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ledger := From(ctx)
	if ledger == nil {
		return nil
	}
	if ledger.Available() < ledger.Weight(action) {
		log(ctx, "budget.denied", action, ledger.Weight(action), ledger.Available())
		return ErrCredits
	}
	return nil
}

func Spend(ctx context.Context, action string) error {
	if err := Check(ctx, action); err != nil {
		return err
	}
	if ledger := From(ctx); ledger != nil {
		ledger.charge(ctx, action, 1)
	}
	return nil
}

func (l *Ledger) StartFinal(ctx context.Context, reason string) {
	l.finalReason = reason
	l.charge(ctx, ModelRequest, 1)
	log(ctx, "budget.final_answer", reason, l.Weight(ModelRequest), l.remaining())
}

func (l *Ledger) ReserveWeb(ctx context.Context, calls int) {
	if calls > 0 {
		l.webReserve = calls * l.Weight(WebSearch)
		log(ctx, "budget.reserved", WebSearch, l.webReserve, l.Available())
	}
}

func (l *Ledger) SettleWeb(ctx context.Context, observed int, complete bool) {
	reserved := l.webReserve / l.Weight(WebSearch)
	l.webReserve = 0
	charged := min(observed, reserved)
	if !complete && reserved > charged {
		l.unconfirmed += reserved - charged
		log(ctx, "budget.unconfirmed", WebSearch, (reserved-charged)*l.Weight(WebSearch), l.remaining())
	}
	if charged > 0 {
		l.charge(ctx, WebSearch, charged)
	}
	if observed > reserved {
		l.overLimit += observed - reserved
		log(ctx, "budget.web_overrun", WebSearch, 0, l.Available())
	}
}

func (l *Ledger) charge(ctx context.Context, action string, count int) {
	credits := l.Weight(action) * count
	l.spent += credits
	usage := l.actions[action]
	l.actions[action] = Usage{Count: usage.Count + count, Credits: usage.Credits + credits}
	log(ctx, "budget.charged", action, credits, l.remaining()-l.webReserve)
}

func (l *Ledger) Summary() Summary {
	return Summary{
		Limit: l.config.Credits, ConsumedCredits: l.consumed(),
		Spent: l.spent, Remaining: l.remaining(),
		UnconfirmedCredits:  l.unconfirmed * l.Weight(WebSearch),
		FinalAnswerReserved: l.Weight(ModelRequest), FinalAnswerSeconds: l.config.FinalAnswerSeconds,
		FinalAnswerReason: l.finalReason, WebCallsUnconfirmed: l.unconfirmed, WebCallsOverLimit: l.overLimit, Actions: l.actions,
	}
}

func log(ctx context.Context, event, action string, credits, balance int) {
	telemetry.FromContext(ctx).Log(ctx, event, telemetry.Fields{
		"action": action, "credits": credits, "balance": balance,
	})
	trace.SpanFromContext(ctx).AddEvent(event, trace.WithAttributes(
		attribute.String("action", action), attribute.Int("credits", credits), attribute.Int("balance", balance),
	))
}

// SpendVerification runs only after execution. The final answer no longer
// needs a reserve, and any actual final request has already been charged.
func SpendVerification(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if l := From(ctx); l != nil {
		if l.WebOverrun() || l.remaining()-l.webReserve < l.Weight(ModelRequest) {
			return ErrCredits
		}
		l.charge(ctx, ModelRequest, 1)
	}
	return nil
}

// ReserveRecheck leaves one model call for judging the repaired answer.
func (l *Ledger) ReserveRecheck() (func(), bool) {
	if l == nil {
		return func() {}, true
	}
	if l.Available() < l.Weight(ModelRequest) {
		return nil, false
	}
	l.repairReserve = l.Weight(ModelRequest)
	return func() { l.repairReserve = 0 }, true
}
