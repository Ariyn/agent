package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"

	"custom-harness/internal/budget"
	"custom-harness/internal/checkpointsqlite"
	"custom-harness/internal/harness"
	"custom-harness/internal/telemetry"
)

const defaultInstructions = "You are an engineering assistant. Respond in the user's language and state any assumptions that affect your answer."

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "harness:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) (err error) {
	flags := flag.NewFlagSet("harness", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dbPath := flags.String("checkpoint-db", "", "SQLite checkpoint file for local CLI jobs")
	resolve := flags.String("resolve", "", "resolve interrupted step: retry or reuse")
	revision := flags.Int("revision", 0, "checkpoint revision for -resolve")
	outputFile := flags.String("tool-output-file", "", "verified tool output for -resolve reuse")
	resume := flags.String("resume", "", "resume a checkpointed job by ID")
	prompt := flags.String("prompt", "", "user prompt (required for new jobs)")
	model := flags.String("model", "", "Responses API model (overrides OPENAI_MODEL and CODEX_MODEL)")
	instructions := flags.String("instructions", defaultInstructions, "instructions sent with the prompt")
	envFile := flags.String("env-file", "", "path to a dotenv file")
	workspacePath := flags.String("workspace", "", "directory to expose to the read_file tool")
	toolsFile := flags.String("tools-file", "", "path to a JSON tool manifest (defaults to the built-in manifest)")
	manageTools := flags.Bool("manage-tools", false, "expose MCP management tools to update the specified tool manifest")
	playwrightScript := flags.String("playwright-mcp", "../src/playwright-mcp.ts", "path to the Playwright MCP script")
	webSearch := flags.String("web-search", "", "web search mode: live, indexed, cached, or disabled")
	maxToolCalls := flags.Int("max-tool-calls", 12, "hosted tool calls per model response with web search enabled (0 uses the API default)")
	budgetFile := flags.String("budget-file", "", "path to a JSON job budget")
	listen := flags.String("listen", "", "serve the HTTP API at this address instead of running a prompt")
	stream := flags.Bool("stream", false, "stream model text to stdout")
	events := flags.String("events", "", "append ordered run events to a JSONL file")
	otlpEndpoint := flags.String("otlp-endpoint", "", "OTLP/HTTP collector base URL (or OTEL_EXPORTER_OTLP_ENDPOINT)")
	samplePercent := flags.String("telemetry-sample-percent", "", "percent of jobs exported as logs and traces (default 10)")
	dryRun := flags.Bool("dry-run", false, "print the first request JSON without calling the API")
	rawJSON := flags.Bool("json", false, "print the final API response as JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("use -prompt to provide the prompt")
	}
	var choice *resolution
	if *resolve != "" || *revision != 0 || *outputFile != "" {
		if *resume == "" || *revision <= 0 || (*resolve != "retry" && *resolve != "reuse") || (*resolve == "reuse") != (*outputFile != "") {
			return errors.New("use -resume with -revision N and either -resolve retry or -resolve reuse -tool-output-file PATH")
		}
		choice = &resolution{revision: *revision, action: harness.RecoveryAction(*resolve), path: *outputFile}
	}
	var db *checkpointsqlite.Store
	var saved harness.Checkpoint
	if *resume != "" && *dbPath == "" {
		return errors.New("-resume requires -checkpoint-db")
	}
	if *dbPath != "" {
		if *listen != "" || *dryRun || *manageTools || *toolsFile != "" {
			return errors.New("-checkpoint-db supports only fixed CLI tools without -listen, -dry-run, -tools-file or -manage-tools")
		}
		if *resume != "" {
			flags.Visit(func(f *flag.Flag) {
				switch f.Name {
				case "prompt", "budget-file", "model", "instructions", "web-search", "max-tool-calls", "stream":
					err = fmt.Errorf("-resume uses saved settings and cannot accept -%s", f.Name)
				}
			})
			if err != nil {
				return err
			}
			if _, err := os.Stat(*dbPath); err != nil {
				return err
			}
		}
		if *events != "" && samePath(*dbPath, *events) {
			return errors.New("event log and checkpoint database must be separate files")
		}
		db, err = checkpointsqlite.Open(ctx, *dbPath)
		if err != nil {
			return err
		}
		defer db.Close()
		if *resume != "" {
			unlock, err := lockJob(*dbPath, *resume)
			if err != nil {
				return err
			}
			defer unlock()
			saved, err = db.Load(ctx, *resume)
			if err != nil {
				return err
			}
			flight := saved.InFlight()
			if choice != nil && (flight == nil || choice.revision != saved.Revision()) {
				return harness.ErrCheckpointConflict
			}
			if flight != nil {
				fmt.Fprintf(stderr, "interrupted job_id=%s step=%d kind=%s tool=%q call_id=%q revision=%d\n", saved.JobID(), flight.Seq, flight.Kind, flight.Tool, flight.CallID, saved.Revision())
				if flight.Kind == harness.StepModelRequest && choice == nil {
					return fmt.Errorf("%w: model request may have been billed; to authorize a new request add --resolve retry --revision %d", harness.ErrRecoveryBlocked, saved.Revision())
				}
			}
			if saved.Done() {
				cached, err := harness.RestoreJob(ctx, nil, saved, nil)
				if err != nil {
					return err
				}
				result, _, err := cached.Run(ctx, 0)
				if err != nil {
					return err
				}
				fmt.Fprintf(stderr, "job_id=%s\n", saved.JobID())
				if *rawJSON {
					_, err = fmt.Fprintln(stdout, string(result.Response.Raw))
				} else {
					_, err = fmt.Fprintln(stdout, result.Response.Text())
				}
				return err
			}
			*model = saved.Model()
			*stream = saved.Streaming()
			if *workspacePath == "" {
				*workspacePath = saved.Workspace()
			}
		}
	}
	if *resume == "" && *listen == "" && strings.TrimSpace(*prompt) == "" {
		return errors.New("-prompt is required")
	}
	if *listen != "" && (*prompt != "" || *dryRun || *rawJSON) {
		return errors.New("-listen cannot be combined with -prompt, -dry-run, or -json")
	}
	if *maxToolCalls < 0 {
		return errors.New("-max-tool-calls cannot be negative")
	}
	jobBudget, err := budget.Load(*budgetFile)
	if err != nil {
		return err
	}
	toolsPath := *toolsFile
	if *manageTools {
		if toolsPath == "" {
			return errors.New("-manage-tools requires -tools-file")
		}
		path, err := filepath.EvalSymlinks(toolsPath)
		if err != nil {
			return fmt.Errorf("resolve managed tools file: %w", err)
		}
		toolsPath = path
	}

	dotenv, err := loadDotenv(*envFile)
	if err != nil {
		return err
	}
	selectedModel := strings.TrimSpace(*model)
	if selectedModel == "" {
		selectedModel = configValue(dotenv, "OPENAI_MODEL", "CODEX_MODEL")
	}
	if selectedModel == "" {
		return errors.New("set -model, OPENAI_MODEL, or CODEX_MODEL")
	}

	mode := strings.TrimSpace(*webSearch)
	if mode == "" {
		mode = configValue(dotenv, "CODEX_WEB_SEARCH_MODE")
	}
	if mode == "" {
		mode = "disabled"
		if *listen != "" {
			mode = "live"
		}
	}
	switch mode {
	case "live", "indexed", "cached", "disabled":
	default:
		return errors.New("web search mode must be live, indexed, cached, or disabled")
	}
	config := runConfig{
		model: selectedModel, instructions: *instructions, workspacePath: *workspacePath,
		webSearchMode: mode, maxToolCalls: *maxToolCalls, playwrightOrigin: configValue(dotenv, "PLAYWRIGHT_ORIGIN"),
		playwrightScript: *playwrightScript, stream: *stream || *listen != "",
		toolsPath: toolsPath, manageTools: *manageTools,
		budget: jobBudget,
	}
	if *listen != "" {
		switch configValue(dotenv, "HARNESS_PLANNER_MODE") {
		case "", "off":
		case "required":
			config.requirePlan = true
		default:
			return errors.New("HARNESS_PLANNER_MODE must be off or required")
		}
		switch configValue(dotenv, "HARNESS_VERIFIER_MODE") {
		case "", "off":
		case "observe", "repair":
			if !config.requirePlan {
				return errors.New("HARNESS_VERIFIER_MODE requires HARNESS_PLANNER_MODE=required")
			}
			config.observeVerification = true
			config.repair = configValue(dotenv, "HARNESS_VERIFIER_MODE") == "repair"
			if config.repair {
				switch configValue(dotenv, "HARNESS_REPAIR_MAX_ATTEMPTS") {
				case "", "1":
				case "0":
					config.repair = false
				default:
					return errors.New("HARNESS_REPAIR_MAX_ATTEMPTS must be 0 or 1")
				}
			}
			config.agentToken = configValue(dotenv, "AGENT_API_TOKEN")
		default:
			return errors.New("HARNESS_VERIFIER_MODE must be off, observe or repair")
		}
	}
	if *dryRun || *listen != "" {
		config.tools, err = loadTools(toolsPath)
		if err != nil {
			return err
		}
	}
	if *dryRun {
		ctx, cancel := context.WithTimeout(ctx, budget.JobTimeout)
		defer cancel()
		ctx, ledger := budget.Start(ctx, config.budget)
		if err := budget.Spend(ctx, budget.Prepare); err != nil {
			return err
		}
		request, functions, closeTools, err := config.prepareJob(ctx, *prompt)
		if err != nil {
			return err
		}
		defer closeTools()
		workCtx, stopWork := ledger.Exploration(ctx)
		defer stopWork()
		request = harness.PreviewBudgetRequest(workCtx, request, functions)
		payload, err := json.MarshalIndent(request, "", "  ")
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		_, err = fmt.Fprintln(stdout, string(payload))
		return err
	}

	config.apiKey = configValue(dotenv, "OPENAI_API_KEY")
	if config.apiKey == "" {
		return errors.New("set OPENAI_API_KEY in the environment or .env file")
	}
	if strings.ContainsFunc(config.apiKey, unicode.IsSpace) {
		return errors.New("API key must be a single token")
	}
	config.client = &http.Client{
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	emit := func(harness.Event) {}
	if *events != "" {
		file, err := os.OpenFile(*events, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
		if err != nil {
			return fmt.Errorf("open event log: %w", err)
		}
		defer file.Close()
		encoder := json.NewEncoder(file)
		var logFailed bool
		emit = func(event harness.Event) {
			if !logFailed {
				if err := encoder.Encode(event); err != nil {
					logFailed = true
					fmt.Fprintln(stderr, "write event log:", err)
				}
			}
		}
	}
	if *otlpEndpoint == "" {
		*otlpEndpoint = configValue(dotenv, "OTEL_EXPORTER_OTLP_ENDPOINT")
	}
	if *samplePercent == "" {
		*samplePercent = configValue(dotenv, "HARNESS_TELEMETRY_SAMPLE_PERCENT")
		if *samplePercent == "" {
			*samplePercent = "10"
		}
	}
	environment := configValue(dotenv, "HARNESS_TELEMETRY_ENVIRONMENT")
	if environment == "" {
		environment = "local"
	}
	token := configValue(dotenv, "AGENT_API_TOKEN")
	observer, err := telemetry.New(ctx, *otlpEndpoint, environment, *samplePercent, config.apiKey, token)
	if err != nil {
		return err
	}
	defer func() {
		if err := observer.Close(); err != nil {
			fmt.Fprintln(stderr, "flush telemetry:", err)
		}
	}()
	if *listen != "" {
		return serve(ctx, *listen, token, config, emit, stderr, observer)
	}

	ctx, cancel := context.WithTimeout(ctx, budget.JobTimeout)
	defer cancel()
	var job *telemetry.Job
	if *resume != "" {
		ctx, job = observer.StartJobWithID(ctx, "cli", "", saved.JobID())
	} else {
		ctx, job = observer.StartJob(ctx, "cli", *prompt)
		if db != nil {
			unlock, err := lockJob(*dbPath, job.ID)
			if err != nil {
				job.Finish(err, "")
				return err
			}
			defer unlock()
		}
	}
	if observer != nil || db != nil {
		fmt.Fprintf(stderr, "job_id=%s\n", job.ID)
	}
	var answer string
	defer func() { job.Finish(err, answer) }()
	lastTextRound := 0
	sink := func(event harness.Event) {
		emit(event)
		if event.Type == "tool.finished" {
			fmt.Fprintf(stderr, "tool %q call_id=%q status=%s\n", event.Tool, event.CallID, event.Status)
		}
		if *stream && !*rawJSON && event.Type == "model.text.delta" {
			if lastTextRound != 0 && lastTextRound != event.Round {
				fmt.Fprintln(stdout)
			}
			fmt.Fprint(stdout, event.Delta)
			lastTextRound = event.Round
		}
	}
	var result harness.Result
	if db != nil {
		if err := checkWorkspace(*dbPath, *workspacePath); err != nil {
			return err
		}
		result, err = config.runCheckpointed(ctx, *prompt, db, saved, sink, stderr, choice)
	} else {
		result, err = config.run(ctx, *prompt, sink)
	}
	response := result.Response
	answer = response.Text()
	if *rawJSON && len(response.Raw) != 0 {
		if _, err := fmt.Fprintln(stdout, string(response.Raw)); err != nil {
			return err
		}
	}
	if err != nil || *rawJSON {
		return err
	}
	if lastTextRound != 0 {
		if _, err := fmt.Fprintln(stdout); err != nil || lastTextRound == result.FinalRound {
			return err
		}
	}
	if answer == "" {
		return telemetry.At(errors.New("response has no text; use -json to inspect its output items"), "model", "model_error")
	}
	_, err = fmt.Fprintln(stdout, answer)
	return err
}
