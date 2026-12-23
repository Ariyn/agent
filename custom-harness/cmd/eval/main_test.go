package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCases(t *testing.T) {
	for dir, n := range map[string]int{"cases": 15, "development": 10, "necron-parade-ready.json": 1} {
		cases, err := loadCases(filepath.Join("../../../evals", dir))
		if err != nil || len(cases) < n {
			t.Fatalf("%s: %v (%d)", dir, err, len(cases))
		}
		for _, c := range cases {
			if c.Grader != nil && c.Grader.Type == "json" && !matches(c.scenario, string(c.Grader.Expected)) {
				t.Fatal(c.ID)
			}
		}
	}
}

func TestStrictAnswer(t *testing.T) {
	var s scenario
	if err := strict([]byte(`{"grader":{"type":"json","expected":{"ids":[1,2],"n":0}}}`), &s); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{`{"n":false,"ids":[1,2]}`, `{"n":0.0,"ids":[1,2]}`, `{"n":0,"ids":[2,1]}`, `{"n":1,"n":0,"ids":[1,2]}`, `{"n":0,"ids":[1,2]}{}`, ""} {
		if matches(s, a) {
			t.Error(a)
		}
	}
	if !matches(s, `{"n":0,"ids":[1,2]}`) {
		t.Fatal("key ordering")
	}
}

const trace = `{"run_id":"x","seq":1,"type":"run.started"}
{"run_id":"x","seq":2,"type":"model.started"}
{"run_id":"x","seq":3,"type":"tool.started","tool":"read_file","call_id":"a"}
{"run_id":"x","seq":4,"type":"tool.finished","tool":"read_file","call_id":"a","status":"failed"}
{"run_id":"x","seq":5,"type":"tool.started","tool":"read_file","call_id":"b"}
{"run_id":"x","seq":6,"type":"tool.finished","tool":"read_file","call_id":"b","status":"completed"}
{"run_id":"x","seq":7,"type":"run.finished","status":"completed"}
`

func TestToolEvidence(t *testing.T) {
	for _, bad := range []string{"", strings.Replace(trace, "seq\":2", "seq\":4", 1), strings.ReplaceAll(trace, "run.finished", "run.paused"), strings.Replace(trace, `"call_id":"a"`, `"call_id":"c"`, 1), trace + trace} {
		if events(strings.NewReader(bad), "x") != nil {
			t.Error(bad)
		}
	}
	r := capture{Job: "x", Status: 200, Body: json.RawMessage(`{"response":"OK"}`)}
	cs, err := loadCases("../../../evals/cases/I01.json")
	if err != nil {
		t.Fatal(err)
	}
	s := cs[0].scenario
	check := func(want string) {
		t.Helper()
		if got := grade(s, r); got.Status != want {
			t.Fatalf("want %s got %+v", want, got)
		}
	}
	check("review_pending")
	r.Evidence = events(strings.NewReader(trace), "x")
	check("fail")
	s.Files = map[string]string{"backup": "OK"}
	s.RequireError = true
	check("pass")
	r.Evidence.ReadErrors = 0
	check("fail")
	r.Job = "another"
	check("review_pending")
	r.Status = 503
	check("execution_error")
}

func TestHTTPReplay(t *testing.T) {
	t.Setenv("AGENT_API_TOKEN", "example-auth")
	dir := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var data map[string]string
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer example-auth" || json.Unmarshal(b, &data) != nil || len(data) != 1 || data["prompt"] == "" {
			t.Error("unexpected request")
		}
		w.Header().Set("X-Job-ID", "x")
		fmt.Fprint(w, `{"response":"OK"}`)
	}))
	defer server.Close()
	output := filepath.Join(dir, "run")
	args := []string{"run", "-cases", "../../../evals/cases/I01.json", "-repeat", "2", "-out", output, "-url", server.URL + "/v1/run", "-model", "mock", "-revision", "abc"}
	if code, err := execute(t.Context(), args, io.Discard); err != nil || code != 3 {
		t.Fatal(code, err)
	}
	if _, err := execute(t.Context(), args, io.Discard); err == nil {
		t.Fatal("overwriting")
	}
	server.Close()
	t.Setenv("AGENT_API_TOKEN", "")
	replay := append([]string{}, args[:5]...)
	replay = append(replay, "-replay", output, "-out", filepath.Join(dir, "again"))
	if code, err := execute(t.Context(), replay, io.Discard); err != nil || code != 3 {
		t.Fatal(code, err)
	}
	cases, _ := loadCases(args[2])
	if _, err := regrade(cases, 1, output); err == nil {
		t.Fatal("extra trial")
	}
	cases[0].hash = "different"
	if _, err := readTrial(output, cases[0], 1); err == nil {
		t.Fatal("hash mismatch")
	}
}

func TestCompareRegrades(t *testing.T) {
	path := "../../../evals/cases/I01.json"
	cases, err := loadCases(path)
	if err != nil {
		t.Fatal(err)
	}
	a, b := t.TempDir(), t.TempDir()
	r := report{Trial: 1, ID: "I01", Hash: cases[0].hash, Config: config{Mode: "local", Model: "test", Binary: "old", Settings: "fixed"}, Run: capture{Job: "x", Status: 200, Body: json.RawMessage(`{"response":"wrong"}`), Evidence: &evidence{ID: "x", Complete: true, Models: 1}}, Evaluation: result("pass", "")}
	if err = save(a, "I01.json", r); err != nil {
		t.Fatal(err)
	}
	r.Run.Body = json.RawMessage(`{"response":"OK"}`)
	r.Config.Binary = "new"
	if err = save(b, "I01.json", r); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		before, after string
		code          int
		decision      string
	}{{a, b, 0, "improved"}, {b, a, 1, "reject"}, {a, a, 3, "inconclusive"}} {
		var out bytes.Buffer
		code, err := execute(t.Context(), []string{"compare", "-cases", path, tc.before, tc.after}, &out)
		var got comparison
		if err != nil || code != tc.code || json.Unmarshal(out.Bytes(), &got) != nil || got.Decision != tc.decision {
			t.Fatal(code, err, out.String())
		}
	}
	if err = os.Remove(filepath.Join(b, "I01.json")); err != nil {
		t.Fatal(err)
	}
	if _, err = regrade(cases, 1, b); err == nil {
		t.Fatal("missing trial")
	}
}

func TestNoRedirect(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/run" {
			t.Error("followed redirect")
		}
		http.Redirect(w, r, "/elsewhere", 307)
	}))
	defer s.Close()
	if got := request(t.Context(), s.URL+"/v1/run", "token", "hello", ""); got.Status != 307 {
		t.Fatal(got)
	}
}
