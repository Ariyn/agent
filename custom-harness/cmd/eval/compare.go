package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

func exitStatus(s suite) int {
	code := 0
	for _, r := range s {
		switch r.Evaluation.Status {
		case "fail", "execution_error":
			return 1
		case "review_pending":
			code = 3
		}
	}
	return code
}

type summary struct {
	Counts  map[string]int `json:"counts"`
	P50     int64          `json:"latency_p50_ms"`
	P95     int64          `json:"latency_p95_ms"`
	Tokens  int            `json:"total_input_output_tokens"`
	Samples int            `json:"usage_samples"`
}

func summarize(s suite) summary {
	out := summary{Counts: map[string]int{}}
	var times []int64
	for _, r := range s {
		out.Counts[r.Evaluation.Status]++
		times = append(times, r.Run.Latency)
		var a response
		if json.Unmarshal(r.Run.Body, &a) == nil && a.Usage != nil {
			out.Tokens += a.Usage.Input + a.Usage.Output
			out.Samples++
		}
	}
	slices.Sort(times)
	out.P50 = times[(len(times)-1)/2]
	out.P95 = times[(95*len(times)-1)/100]
	return out
}

func regrade(cases []testCase, n int, dir string) (suite, error) {
	out := suite{}
	var cfg config
	for _, c := range cases {
		for i := 1; i <= n; i++ {
			r, err := readTrial(dir, c, i)
			if err != nil {
				return nil, err
			}
			if len(out) > 0 && cfg != r.Config {
				return nil, fmt.Errorf("mixed configurations in %s", dir)
			}
			cfg = r.Config
			out[trialKey(c.ID, i)] = r
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		name := e.Name()
		if name != "summary.json" && strings.HasSuffix(name, ".json") {
			if _, ok := out[strings.TrimSuffix(name, ".json")]; !ok {
				return nil, fmt.Errorf("unexpected trial %s; check -repeat and -cases", name)
			}
		}
	}
	return out, nil
}

type comparison struct {
	Baseline  config            `json:"baseline"`
	Candidate config            `json:"candidate"`
	Before    summary           `json:"before"`
	After     summary           `json:"after"`
	Improved  []string          `json:"improved"`
	Regressed []string          `json:"regressed"`
	Pending   []string          `json:"pending"`
	Failures  map[string]string `json:"candidate_failures"`
	Decision  string            `json:"decision"`
	Reason    string            `json:"reason"`
}

func compare(w io.Writer, a, b suite) (int, error) {
	c := comparison{
		Before: summarize(a), After: summarize(b), Failures: map[string]string{},
		Improved: []string{}, Regressed: []string{}, Pending: []string{},
	}
	for k, r := range a {
		t := b[k]
		c.Baseline, c.Candidate = r.Config, t.Config
		x, y := r.Evaluation.Status, t.Evaluation.Status
		if y == "fail" || y == "execution_error" {
			c.Failures[k] = t.Evaluation.Reason
		}
		switch {
		case x == "review_pending" || y == "review_pending":
			c.Pending = append(c.Pending, k)
		case x == "pass" && y != "pass":
			c.Regressed = append(c.Regressed, k)
		case x == "fail" && y == "pass":
			c.Improved = append(c.Improved, k)
		}
	}
	slices.Sort(c.Improved)
	slices.Sort(c.Regressed)
	slices.Sort(c.Pending)
	base, next := c.Baseline, c.Candidate
	code := 3
	c.Decision = "inconclusive"
	switch {
	case base.Mode != "local" || next.Mode != "local" || base.Settings != next.Settings || base.Model != next.Model || strings.TrimSpace(base.Model) == "" || base.Binary == "" || next.Binary == "":
		c.Reason = "unverified_or_different_settings"
	case base.Binary == next.Binary:
		c.Reason = "same_binary_control"
	case len(c.Regressed) > 0:
		c.Decision = "reject"
		c.Reason = "regression"
		code = 1
	case len(c.Pending) > 0:
		c.Reason = "review_pending"
	case c.Before.Counts["execution_error"]+c.After.Counts["execution_error"] > 0:
		c.Reason = "execution_error"
	case len(c.Improved) == 0:
		c.Reason = "no_gain"
	default:
		c.Decision = "improved"
		c.Reason = "requires_independent_validation"
		code = 0
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return code, enc.Encode(c)
}
