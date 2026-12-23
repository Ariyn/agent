// Command eval evaluates HTTP agents without linking their implementation.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"unicode/utf8"
)

type scenario struct {
	ID           string            `json:"id"`
	Prompt       string            `json:"prompt"`
	Files        map[string]string `json:"files,omitempty"`
	MinReads     int               `json:"min_reads"`
	RequireError bool              `json:"require_read_error"`
	Grader       *struct {
		Type     string          `json:"type"`
		Expected json.RawMessage `json:"expected"`
	} `json:"grader"`
	Review struct {
		Criteria map[string]string `json:"criteria"`
	} `json:"review"`
}

type verdict struct {
	Status   string            `json:"status"`
	Reason   string            `json:"reason,omitempty"`
	Criteria map[string]string `json:"criteria,omitempty"`
}

func result(status, reason string) verdict { return verdict{Status: status, Reason: reason} }

// Walk tokens before unmarshalling. A normal map silently drops duplicate keys.
func checkValue(d *json.Decoder, depth int) error {
	if depth > 128 {
		return errors.New("JSON too deep")
	}
	v, err := d.Token()
	if err != nil {
		return err
	}
	delim, ok := v.(json.Delim)
	if !ok {
		return nil
	}
	keys := map[string]bool{}
	for d.More() {
		if delim == '{' {
			k, err := d.Token()
			if err != nil {
				return err
			}
			key, ok := k.(string)
			if !ok || keys[key] {
				return errors.New("invalid or duplicate key")
			}
			keys[key] = true
		}
		if err := checkValue(d, depth+1); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}

func strict(data []byte, dst any) error {
	if !utf8.Valid(data) {
		return errors.New("invalid UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := checkValue(d, 0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("trailing JSON")
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	return d.Decode(dst)
}

func matches(s scenario, answer string) bool {
	if s.Grader.Type == "exact" {
		var want string
		return json.Unmarshal(s.Grader.Expected, &want) == nil && answer == want
	}
	var want, got any
	return strict(s.Grader.Expected, &want) == nil && strict([]byte(answer), &got) == nil && reflect.DeepEqual(want, got)
}

type usage struct {
	Input  int `json:"input_tokens"`
	Output int `json:"output_tokens"`
}
type response struct {
	Answer   string            `json:"response"`
	Usage    *usage            `json:"usage"`
	Searches []json.RawMessage `json:"webSearches"`
	Calls    []json.RawMessage `json:"toolCalls"`
}

func grade(s scenario, r capture) verdict {
	if r.Error != "" {
		return result("execution_error", r.Error)
	}
	if r.Status != 200 {
		return result("execution_error", "http_error")
	}
	var a response
	if strict(r.Body, &a) != nil || strings.TrimSpace(a.Answer) == "" {
		return result("execution_error", "invalid_response")
	}
	if s.Grader == nil {
		return verdict{Status: "review_pending", Reason: "rubric", Criteria: s.Review.Criteria}
	}
	if !matches(s, a.Answer) {
		return result("fail", "answer_mismatch")
	}
	if len(a.Calls)+len(a.Searches) > 0 {
		return result("fail", "unexpected_tool")
	}
	e := r.Evidence
	if e == nil || !e.Complete || e.Models < 1 || r.Job == "" || e.ID != r.Job {
		return result("review_pending", "missing_tool_evidence")
	}
	if len(s.Files) == 0 && len(e.Tools) > 0 {
		return result("fail", "unexpected_tool")
	}
	if len(s.Files) > 0 {
		if e.Reads < max(1, s.MinReads) {
			return result("fail", "missing_read_file")
		}
		if s.RequireError && e.ReadErrors == 0 {
			return result("fail", "missing_read_error")
		}
		for _, name := range e.Tools {
			if name != "read_file" {
				return result("fail", "unexpected_tool")
			}
		}
	}
	return result("pass", "")
}
