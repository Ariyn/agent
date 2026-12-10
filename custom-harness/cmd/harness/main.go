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
	"strings"
	"time"
	"unicode"

	"custom-harness/internal/responses"
)

const defaultInstructions = "You are an engineering assistant. Respond in the user's language and state any assumptions that affect your answer."

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "harness:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("harness", flag.ContinueOnError)
	flags.SetOutput(stderr)
	prompt := flags.String("prompt", "", "user prompt (required)")
	model := flags.String("model", "", "Responses API model (overrides OPENAI_MODEL and CODEX_MODEL)")
	instructions := flags.String("instructions", defaultInstructions, "instructions sent with the prompt")
	envFile := flags.String("env-file", "", "path to a dotenv file")
	dryRun := flags.Bool("dry-run", false, "print the request JSON without calling the API")
	rawJSON := flags.Bool("json", false, "print the complete API response as JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("use -prompt to provide the prompt")
	}
	if strings.TrimSpace(*prompt) == "" {
		return errors.New("-prompt is required")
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

	request := responses.NewTextRequest(selectedModel, *instructions, *prompt)
	payload, err := json.MarshalIndent(request, "", "  ")
	if err != nil {
		return fmt.Errorf("encode request: %w", err)
	}
	if *dryRun {
		_, err = fmt.Fprintln(stdout, string(payload))
		return err
	}

	apiKey := configValue(dotenv, "OPENAI_API_KEY", "CODEX_API_KEY")
	if apiKey == "" {
		return errors.New("set OPENAI_API_KEY or CODEX_API_KEY in the environment or .env file")
	}
	if strings.ContainsFunc(apiKey, unicode.IsSpace) {
		return errors.New("API key must be a single token")
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()

	client := &http.Client{
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := responses.Create(ctx, client, responses.Endpoint, apiKey, payload)
	if err != nil {
		return err
	}
	if *rawJSON {
		if _, err := fmt.Fprintln(stdout, string(response.Raw)); err != nil {
			return err
		}
		return response.CompletionError()
	}
	if err := response.CompletionError(); err != nil {
		return err
	}
	answer := response.Text()
	if answer == "" {
		return errors.New("response has no text; use -json to inspect its output items")
	}
	_, err = fmt.Fprintln(stdout, answer)
	return err
}
