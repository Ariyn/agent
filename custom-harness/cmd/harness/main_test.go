package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"custom-harness/internal/responses"
)

func TestDryRunUsesDotenvModelWithoutAPIKey(t *testing.T) {
	for _, name := range []string{"OPENAI_MODEL", "CODEX_MODEL", "OPENAI_API_KEY", "PLAYWRIGHT_ORIGIN"} {
		t.Setenv(name, "")
	}
	envFile := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(envFile, []byte("export CODEX_MODEL='example-model' # dev\n"), 0600); err != nil {
		t.Fatal(err)
	}

	const prompt = "한글과 \"따옴표\"\n다음 줄"
	var stdout bytes.Buffer
	args := []string{"-env-file", envFile, "-prompt", prompt, "-web-search", "disabled", "-dry-run"}
	if err := run(context.Background(), args, &stdout, io.Discard); err != nil {
		t.Fatal(err)
	}
	var request struct {
		Model string                   `json:"model"`
		Input []responses.InputMessage `json:"input"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &request); err != nil {
		t.Fatal(err)
	}
	if request.Model != "example-model" || len(request.Input) != 1 ||
		len(request.Input[0].Content) != 1 || request.Input[0].Content[0].Text != prompt {
		t.Fatalf("unexpected request: %s", stdout.Bytes())
	}
}

func TestAPIKeyPrecedence(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "shell-token")
	envFile := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(envFile, []byte("OPENAI_API_KEY=\"file#token\" # dev\nUNRELATED_TOKEN=unrelated\n"), 0600); err != nil {
		t.Fatal(err)
	}
	values, err := readDotenv(envFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(values) != 1 || values["OPENAI_API_KEY"] != "file#token" {
		t.Fatal("did not read only the quoted OpenAI environment key")
	}
	if got := configValue(values, "OPENAI_API_KEY"); got != "shell-token" {
		t.Fatal("process environment did not take precedence over .env")
	}
	t.Setenv("OPENAI_API_KEY", "")
	if got := configValue(values, "OPENAI_API_KEY"); got != "file#token" {
		t.Fatal("did not fall back to .env")
	}
}
