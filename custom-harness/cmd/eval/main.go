package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
)

type options struct {
	cases, bin, model, url, events, replay, out, revision string
	repeat                                                int
}

type config struct {
	Mode     string `json:"mode"`
	Model    string `json:"model"`
	Revision string `json:"revision"`
	Binary   string `json:"binary_sha256,omitempty"`
	Settings string `json:"settings"`
}

type report struct {
	ID         string  `json:"case_id"`
	Hash       string  `json:"case_sha256"`
	Trial      int     `json:"trial"`
	Config     config  `json:"config"`
	Run        capture `json:"run"`
	Evaluation verdict `json:"evaluation"`
}
type suite map[string]report

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code, err := execute(ctx, os.Args[1:], os.Stdout)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 2
	}
	os.Exit(code)
}

func execute(ctx context.Context, args []string, w io.Writer) (int, error) {
	if len(args) == 0 {
		return 0, errors.New("usage: eval run [flags] | eval compare [-cases path] BASE CANDIDATE")
	}
	var o options
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	f.StringVar(&o.cases, "cases", "evals/cases", "scenario JSON file or directory")
	f.IntVar(&o.repeat, "repeat", 1, "trials per case")
	switch args[0] {
	case "run":
		f.StringVar(&o.bin, "harness", "", "local harness executable (web search disabled)")
		f.StringVar(&o.model, "model", "", "model ID")
		f.StringVar(&o.url, "url", "", "HTTP /v1/run URL for existing server")
		f.StringVar(&o.events, "events", "", "existing server JSONL event file")
		f.StringVar(&o.revision, "revision", "", "agent commit or image ID")
		f.StringVar(&o.replay, "replay", "", "directory containing saved captures")
		f.StringVar(&o.out, "out", "", "new output directory")
	case "compare":
	default:
		return 0, errors.New("expected run or compare")
	}
	if err := f.Parse(args[1:]); err != nil {
		return 0, err
	}
	if o.repeat < 1 {
		return 0, errors.New("repeat must be positive")
	}
	cases, err := loadCases(o.cases)
	if err != nil {
		return 0, err
	}
	if args[0] == "compare" {
		if f.NArg() != 2 {
			return 0, errors.New("compare requires BASE CANDIDATE")
		}
		a, err := regrade(cases, o.repeat, f.Arg(0))
		if err != nil {
			return 0, err
		}
		b, err := regrade(cases, o.repeat, f.Arg(1))
		if err != nil {
			return 0, err
		}
		return compare(w, a, b)
	}
	if f.NArg() != 0 || o.out == "" {
		return 0, errors.New("run requires -out NEW_DIRECTORY and no positional arguments")
	}
	cfg, err := o.validate(cases)
	if err != nil {
		return 0, err
	}
	if err = os.MkdirAll(filepath.Dir(o.out), 0700); err != nil {
		return 0, err
	}
	if err = os.Mkdir(o.out, 0700); err != nil {
		return 0, err
	}
	results := suite{}
	for _, c := range cases {
		for i := 1; i <= o.repeat; i++ {
			if err = ctx.Err(); err != nil {
				return 0, err
			}
			key := trialKey(c.ID, i)
			r := report{ID: c.ID, Hash: c.hash, Trial: i, Config: cfg}
			switch cfg.Mode {
			case "replay":
				r, err = readTrial(o.replay, c, i)
			case "local":
				r.Run, err = local(ctx, o.bin, o.model, c.scenario)
			case "http":
				r.Run = request(ctx, o.url, os.Getenv("AGENT_API_TOKEN"), c.Prompt, o.events)
			}
			if err != nil {
				return 0, fmt.Errorf("%s: %w", key, err)
			}
			if cfg.Mode != "replay" {
				r.Evaluation = grade(c.scenario, r.Run)
			}
			results[key] = r
			if err = save(o.out, key+".json", r); err != nil {
				return 0, err
			}
			fmt.Fprintln(w, key, r.Evaluation.Status, r.Evaluation.Reason)
		}
	}
	if err = save(o.out, "summary.json", summarize(results)); err != nil {
		return 0, err
	}
	return exitStatus(results), nil
}

func (o *options) validate(cases []testCase) (config, error) {
	var modes int
	for _, s := range []string{o.bin, o.url, o.replay} {
		if s != "" {
			modes++
		}
	}
	if modes != 1 || o.events != "" && o.url == "" {
		return config{}, errors.New("choose one of -harness, -url or -replay; -events requires -url")
	}
	if o.replay != "" {
		return config{Mode: "replay"}, nil
	}
	if o.model == "" || o.revision == "" {
		return config{}, errors.New("live runs require -model and -revision")
	}
	cfg := config{Model: o.model, Revision: o.revision}
	if o.bin != "" {
		if os.Getenv("OPENAI_API_KEY") == "" {
			return cfg, errors.New("set OPENAI_API_KEY")
		}
		path, err := filepath.Abs(o.bin)
		if err != nil {
			return cfg, err
		}
		o.bin = path
		file, err := os.Open(path)
		if err != nil {
			return cfg, err
		}
		defer file.Close()
		sum := sha256.New()
		if _, err = io.Copy(sum, file); err != nil {
			return cfg, err
		}
		cfg.Binary = fmt.Sprintf("%x", sum.Sum(nil))
		cfg.Mode = "local"
		cfg.Settings = "fresh-http-v1/search-disabled/fixture-only"
		return cfg, nil
	}
	for _, c := range cases {
		if len(c.Files) > 0 {
			return cfg, errors.New("file fixtures require -harness")
		}
	}
	u, err := url.Parse(o.url)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "/v1/run" {
		return cfg, errors.New("expected /v1/run URL without credentials, query or fragment")
	}
	loopback := u.Hostname() == "127.0.0.1" || u.Hostname() == "::1" || u.Hostname() == "localhost"
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return cfg, errors.New("use HTTPS or loopback HTTP /v1/run")
	}
	if strings.TrimSpace(os.Getenv("AGENT_API_TOKEN")) == "" {
		return cfg, errors.New("set AGENT_API_TOKEN")
	}
	cfg.Mode = "http"
	cfg.Settings = "external-unverified"
	return cfg, nil
}

type testCase struct {
	scenario
	hash string
}

var validID = regexp.MustCompile("^[A-Za-z0-9_-]+$")

func loadCases(path string) ([]testCase, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	paths := []string{path}
	if info.IsDir() {
		paths = nil
		entries, err := os.ReadDir(path)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if filepath.Ext(e.Name()) == ".json" {
				paths = append(paths, filepath.Join(path, e.Name()))
			}
		}
	}
	if len(paths) == 0 {
		return nil, errors.New("no cases")
	}
	seen := map[string]bool{"summary": true}
	var cases []testCase
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var s scenario
		if err = strict(b, &s); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		if !validID.MatchString(s.ID) || seen[strings.ToLower(s.ID)] || strings.TrimSpace(s.Prompt) == "" || (s.Grader == nil) == (len(s.Review.Criteria) == 0) {
			return nil, fmt.Errorf("invalid or duplicate scenario: %s", p)
		}
		if s.MinReads < 0 || len(s.Files) == 0 && (s.MinReads != 0 || s.RequireError) {
			return nil, fmt.Errorf("invalid file checks: %s", p)
		}
		if g := s.Grader; g != nil {
			if len(g.Expected) == 0 || (g.Type != "exact" && g.Type != "json") || (g.Type == "exact" && g.Expected[0] != '"') {
				return nil, fmt.Errorf("invalid grader: %s", p)
			}
		}
		seen[strings.ToLower(s.ID)] = true
		cases = append(cases, testCase{s, fmt.Sprintf("%x", sha256.Sum256(b))})
	}
	return cases, nil
}

func trialKey(id string, i int) string {
	if i == 1 {
		return id
	}
	return fmt.Sprintf("%s.%d", id, i)
}

func save(dir, name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), append(b, '\n'), 0600)
}

func readTrial(dir string, c testCase, i int) (report, error) {
	var r report
	name := filepath.Join(dir, trialKey(c.ID, i)+".json")
	b, err := os.ReadFile(name)
	if err != nil {
		return r, err
	}
	if err = strict(b, &r); err != nil {
		return r, fmt.Errorf("%s: %w", name, err)
	}
	if r.Trial == 0 && r.Config.Mode == "" {
		r.Trial = 1
		r.Config.Mode = "legacy"
	}
	if r.ID != c.ID || r.Hash != c.hash || r.Trial != i {
		return r, fmt.Errorf("case or trial mismatch: %s", name)
	}
	r.Evaluation = grade(c.scenario, r.Run)
	return r, nil
}
