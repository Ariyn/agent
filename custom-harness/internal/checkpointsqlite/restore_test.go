package checkpointsqlite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"custom-harness/internal/budget"
	"custom-harness/internal/harness"
	"custom-harness/internal/responses"
)

func TestRestoreJob(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "jobs.db")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "fixture.txt"), []byte("staging-lab"), 0600); err != nil {
		t.Fatal(err)
	}
	openRoot := func(p string) *os.Root {
		root, err := os.OpenRoot(p)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { root.Close() })
		return root
	}
	open := func() *Store {
		s, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	db := open()
	cfg, err := budget.Load("../../budget.example.json")
	if err != nil {
		t.Fatal(err)
	}
	initial, _ := budget.Start(ctx, cfg)
	if err := budget.Spend(initial, budget.Prepare); err != nil {
		t.Fatal(err)
	}
	models, reads := 0, 0
	functions := func(root *os.Root) []harness.Function {
		f := harness.ReadFile(root)
		read := f.Call
		f.Call = func(ctx context.Context, args string) (string, error) { reads++; return read(ctx, args) }
		return []harness.Function{f}
	}
	var id string
	seq := 0
	emit := func(e harness.Event) {
		if id == "" {
			id = e.RunID
		}
		seq++
		if id != e.RunID || seq != e.Seq {
			t.Fatalf("event %+v", e)
		}
	}
	respond := func(_ context.Context, r responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
		models++
		raw := `{"status":"completed","output":[{"type":"function_call","name":"read_file","call_id":"a","arguments":"{\"path\":\"fixture.txt\"}"}]}`
		if models == 2 {
			input, _ := json.Marshal(r.Input)
			if !strings.Contains(string(input), "staging-lab") {
				t.Fatalf("lost result %s", input)
			}
			raw = `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"staging-lab"}]}]}`
		}
		var resp responses.Response
		err := json.Unmarshal([]byte(raw), &resp)
		return resp, err
	}
	root := openRoot(dir)
	funcs := functions(root)
	req := responses.NewTextRequest("test", "", "read")
	harness.ConfigureFunctions(&req, funcs)
	job, err := harness.NewJob(db, req, respond, funcs, emit)
	if err != nil {
		t.Fatal(err)
	}
	if _, done, err := job.Run(initial, 1); err != nil || done {
		t.Fatal(done, err)
	}
	root.Close()
	db.Close()
	db = open()
	load := func() harness.Checkpoint {
		c, err := db.Load(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := load()
	before, _ := c.MarshalBinary()
	caller, ledger := budget.Start(ctx, cfg)
	unavailable := errors.New("offline")
	_, err = harness.RestoreJob(caller, db, c, func(setup context.Context) (harness.Runtime, error) {
		if budget.From(setup) != nil {
			t.Fatal("setup inherited ledger")
		}
		return harness.Runtime{}, unavailable
	})
	if !errors.Is(err, unavailable) || !errors.Is(err, harness.ErrRestoreEnvironment) {
		t.Fatal(err)
	}
	runtime := harness.Runtime{Functions: functions(openRoot(dir)), Respond: respond, Emit: emit}
	for _, kind := range []string{"workspace", "server", "definition", "missing", "closed", "model"} {
		bad := runtime
		bad.Functions = functions(openRoot(dir))
		switch kind {
		case "workspace":
			bad.Functions = functions(openRoot(t.TempDir()))
		case "closed":
			closed := openRoot(dir)
			closed.Close()
			bad.Functions = functions(closed)
		case "server":
			bad.Functions[0].Server = "other"
		case "definition":
			bad.Functions[0].Definition.Strict = false
		case "missing":
			bad.Functions = nil
		case "model":
			bad.Respond = nil
		}
		_, err := harness.RestoreJob(caller, db, c, func(context.Context) (harness.Runtime, error) { return bad, nil })
		if !errors.Is(err, harness.ErrRestoreEnvironment) {
			t.Fatalf("%s: %v", kind, err)
		}
	}
	after, _ := load().MarshalBinary()
	if !bytes.Equal(before, after) || models != 1 || reads != 0 || ledger.Summary().Spent != 0 {
		t.Fatal("failed setup changed state")
	}
	restore := func() *harness.MemoryJob {
		j, err := harness.RestoreJob(ctx, db, load(), func(context.Context) (harness.Runtime, error) { return runtime, nil })
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	if _, done, err := restore().Run(ctx, 1); err != nil || done || load().Budget().Remaining != 46 {
		t.Fatal(done, err)
	}
	if err := os.Remove(filepath.Join(dir, "fixture.txt")); err != nil {
		t.Fatal(err)
	}
	result, done, err := restore().Run(ctx, 0)
	if err != nil || !done || result.FinalRound != 2 || result.Response.Text() != "staging-lab" || load().Budget().Remaining != 34 {
		t.Fatal(done, err, result)
	}
	cached, err := harness.RestoreJob(ctx, nil, load(), nil)
	if err != nil {
		t.Fatal(err)
	}
	result, done, err = cached.Run(ctx, 0)
	if err != nil || !done || result.Response.Text() != "staging-lab" || models != 2 || reads != 1 {
		t.Fatal(done, err, models, reads)
	}
}
