package checkpointsqlite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"custom-harness/internal/budget"
	"custom-harness/internal/harness"
	"custom-harness/internal/responses"
)

func TestFileCheckpoint(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state ?# 한글.db")
	open := func() *Store {
		s, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	db := open()
	var store harness.CheckpointStore = db
	if _, err := store.Load(ctx, "unknown"); !errors.Is(err, harness.ErrCheckpointNotFound) {
		t.Fatal(err)
	}
	cfg, err := budget.Load("../../budget.example.json")
	if err != nil {
		t.Fatal(err)
	}
	ctx, _ = budget.Start(ctx, cfg)
	req := responses.NewTextRequest("model", "instructions", "read")
	tool := harness.Function{Definition: responses.FunctionTool{Type: "function", Name: "file", Parameters: json.RawMessage(`{}`)}, Call: func(context.Context, string) (string, error) { return "value", nil }}
	harness.ConfigureFunctions(&req, []harness.Function{tool})
	req.Tools = append(req.Tools, responses.WebSearchTool{Type: "web_search"})
	respond := func(_ context.Context, r responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
		raw := `{"status":"completed","output":[{"type":"reasoning","encrypted_content":"opaque"},{"type":"function_call","name":"file","call_id":"id","arguments":"{}"}]}`
		if len(r.Input) > 1 {
			raw = `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"final"}]}]}`
		}
		var resp responses.Response
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		resp.Raw = []byte(raw)
		resp.RequestID = "req-id"
		return resp, nil
	}
	job, err := harness.NewMemoryJob(req, respond, []harness.Function{tool}, func(harness.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = job.Checkpoint(); err == nil {
		t.Fatal("saved unstarted job")
	}
	advance := func() harness.Checkpoint {
		if _, _, err := job.Run(ctx, 1); err != nil {
			t.Fatal(err)
		}
		c, err := job.Checkpoint()
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Save(ctx, c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	first := advance()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal(info, err)
	}
	db = open()
	store = db
	restored, err := store.Load(ctx, first.JobID())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := restored.MarshalBinary()
	if restored.Done() || restored.StepSeq() != 1 || restored.Budget().Spent != 12 || !bytes.Contains(raw, []byte("opaque")) || !bytes.Contains(raw, []byte("req-id")) {
		t.Fatalf("bad snapshot %s", raw)
	}
	if err := store.Save(ctx, restored); err != nil {
		t.Fatal(err)
	}
	second := advance()
	if second.Budget().Spent != 13 || first.Budget().Spent != 12 {
		t.Fatal(second.Budget(), first.Budget())
	}
	if err := store.Save(ctx, first); !errors.Is(err, harness.ErrCheckpointConflict) {
		t.Fatal(err)
	}
	final := advance()
	loaded, err := store.Load(ctx, first.JobID())
	if err != nil || !loaded.Done() || loaded.StepSeq() != 3 || loaded.Budget().Spent != 25 || final.JobID() != loaded.JobID() {
		t.Fatal(err, loaded)
	}
	if _, err = db.db.Exec("UPDATE harness_checkpoints SET payload=?", []byte(`{"Version":999}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Load(ctx, first.JobID()); err == nil {
		t.Fatal("accepted unknown schema")
	}
}

func TestAutomaticSaveAcrossPause(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "automatic.db")
	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	req := responses.Request{}
	tool := harness.Function{Definition: responses.FunctionTool{Type: "function", Name: "read"}, Call: func(context.Context, string) (string, error) { return "saved", nil }}
	harness.ConfigureFunctions(&req, []harness.Function{tool})
	respond := func(_ context.Context, r responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
		raw := `{"status":"completed","output":[{"type":"function_call","name":"read","call_id":"a","arguments":"{}"}]}`
		if len(r.Input) > 0 {
			raw = `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"done"}]}]}`
		}
		var response responses.Response
		err := json.Unmarshal([]byte(raw), &response)
		return response, err
	}
	var id string
	job, err := harness.NewJob(store, req, respond, []harness.Function{tool}, func(e harness.Event) { id = e.RunID })
	if err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int{2, 0} {
		_, done, err := job.Run(ctx, limit)
		if err != nil || done != (limit == 0) {
			t.Fatal(done, err)
		}
		saved, err := store.Load(ctx, id)
		if err != nil || saved.Done() != done || saved.StepSeq() != map[int]int{2: 2, 0: 3}[limit] {
			t.Fatal(saved, err)
		}
		manual, err := job.Checkpoint()
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Save(ctx, manual); err != nil {
			t.Fatal(err)
		}
	}
}
