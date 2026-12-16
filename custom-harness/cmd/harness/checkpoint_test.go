//go:build unix

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"custom-harness/internal/harness"
	"go.opentelemetry.io/otel/trace"
)

type stopAfterSave struct{}

func (stopAfterSave) Write(p []byte) (int, error) {
	n, err := os.Stderr.Write(p)
	if string(p) == os.Getenv("STOP_AT")+"\n" {
		time.Sleep(time.Minute)
	}
	return n, err
}

// Run the real CLI entry point in a child with a deterministic HTTP transport.
func TestCheckpointChild(t *testing.T) {
	if os.Getenv("HARNESS_TEST_CHILD") != "1" {
		return
	}
	http.DefaultTransport = modelTransport(func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		fmt.Fprintln(os.Stderr, "model-request")
		raw := `{"status":"completed","output":[{"type":"function_call","name":"read_file","call_id":"read","arguments":"{\"path\":\"fixture.txt\"}"}]}`
		if os.Getenv("FIRST") != "1" && !bytes.Contains(body, []byte("function_call_output")) {
			return nil, fmt.Errorf("unexpected model call")
		}
		if os.Getenv("FIRST") != "1" {
			if !bytes.Contains(body, []byte("deployment_env=staging-lab")) || !bytes.Contains(body, []byte("function_call_output")) || !bytes.Contains(body, []byte(`"model":"fixture-model"`)) {
				return nil, fmt.Errorf("missing restored input")
			}
			raw = `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"staging-lab"}]}]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw)), Header: http.Header{}}, nil
	})
	var stderr io.Writer = os.Stderr
	if os.Getenv("FIRST") == "1" {
		stderr = stopAfterSave{}
	}
	if err := run(context.Background(), os.Args[3:], os.Stdout, stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func TestCheckpointProcessResume(t *testing.T) {
	for _, stop := range []string{"checkpoint_saved=2", "checkpoint_running=2 revision=3", "checkpoint_running=3 revision=5"} {
		t.Run(stop, func(t *testing.T) { checkProcessResume(t, stop) })
	}
}
func checkProcessResume(t *testing.T, stop string) {
	spent, tools, models := 26, 1, 2
	if stop == "checkpoint_running=2 revision=3" {
		spent++
		tools++
	}
	if stop == "checkpoint_running=3 revision=5" {
		spent += 12
		models++
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	dir, workspace := t.TempDir(), t.TempDir()
	fixture := filepath.Join(workspace, "fixture.txt")
	if err := os.WriteFile(fixture, []byte("deployment_env=staging-lab"), 0600); err != nil {
		t.Fatal(err)
	}
	db, events := filepath.Join(dir, "state.db"), filepath.Join(dir, "events")
	child := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestCheckpointChild$", "--", "--checkpoint-db", db, "--env-file", os.DevNull, "--events", events}, args...)...)
		cmd.Env = []string{"HARNESS_TEST_CHILD=1", "OPENAI_API_KEY=test", "HOME=" + dir, "TMPDIR=" + dir}
		return cmd
	}
	first := child("--model", "fixture-model", "--workspace", workspace, "--prompt", "read", "--budget-file", "../../budget.example.json")
	first.Env = append(first.Env, "FIRST=1", "STOP_AT="+stop)
	pipe, err := first.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	defer first.Process.Kill()
	scanner := bufio.NewScanner(pipe)
	var log, id string
	for scanner.Scan() {
		line := scanner.Text()
		log += line + "\n"
		if strings.HasPrefix(line, "job_id=") {
			id = strings.TrimPrefix(line, "job_id=")
		}
		if line == stop {
			break
		}
	}
	if id == "" || !strings.Contains(log, stop) || strings.Count(log, "model-request") != 1 {
		t.Fatal(log)
	}
	if out, err := child("--resume", id).CombinedOutput(); err == nil || !bytes.Contains(out, []byte("already running")) {
		t.Fatalf("lock %v %s", err, out)
	}
	if err := first.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := first.Wait(); err == nil {
		t.Fatal("expected killed child")
	}
	if tools == 1 {
		if err := os.Remove(fixture); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"--resume", id}
	if models == 3 {
		for _, opts := range [][]string{nil, {"--resolve", "retry", "--revision", "3"}} {
			if out, err := child(append(args, opts...)...).CombinedOutput(); err == nil || bytes.Contains(out, []byte("model-request")) {
				t.Fatalf("unexpected recovery %v %s", err, out)
			}
		}
		args = append(args, "--resolve", "retry", "--revision", "5")
	}
	out, err := child(args...).CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("staging-lab")) || bytes.Count(out, []byte("model-request")) != 1 {
		t.Fatalf("resume %v %s", err, out)
	}
	cached := child("--resume", id, "--json")
	cached.Env = []string{"HARNESS_TEST_CHILD=1"}
	out, err = cached.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("staging-lab")) || bytes.Contains(out, []byte("model-request")) {
		t.Fatalf("cached %v %s", err, out)
	}
	data, err := os.ReadFile(events)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for i, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var e harness.Event
		if err := json.Unmarshal(line, &e); err != nil || e.RunID != id || e.Seq != i+1 {
			t.Fatalf("event %s %v", line, err)
		}
		counts[e.Type]++
		if e.Type == "budget.finished" && (e.Budget.Spent != spent || e.Budget.Remaining != 60-spent) {
			t.Fatal(e.Budget)
		}
	}
	if counts["model.started"] != models || counts["tool.started"] != tools || counts["run.resumed"] != 1 || counts["budget.finished"] != 1 {
		t.Fatal(counts)
	}
}

func TestResumeTraceIdentity(t *testing.T) {
	_, observer := startOTLP(t, "100")
	first, job := observer.StartJob(t.Context(), "cli", "test")
	before := trace.SpanContextFromContext(first)
	job.Finish(nil, "")
	second, resumed := observer.StartJobWithID(t.Context(), "cli", "", job.ID)
	after := trace.SpanContextFromContext(second)
	resumed.Finish(nil, "done")
	if err := observer.Close(); err != nil {
		t.Fatal(err)
	}
	if resumed.ID != job.ID || !before.IsValid() || !after.IsValid() || before.TraceID() == after.TraceID() {
		t.Fatal("resume must retain job ID with a new trace")
	}
}
