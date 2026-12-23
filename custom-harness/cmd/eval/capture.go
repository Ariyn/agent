package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type evidence struct {
	ID         string   `json:"run_id"`
	Complete   bool     `json:"complete"`
	Tools      []string `json:"tools"`
	Reads      int      `json:"successful_reads"`
	ReadErrors int      `json:"failed_reads"`
	Models     int      `json:"model_requests"`
}
type capture struct {
	Started  string          `json:"started_at"`
	Latency  int64           `json:"latency_ms"`
	Status   int             `json:"http_status"`
	Error    string          `json:"error,omitempty"`
	Job      string          `json:"job_id,omitempty"`
	Body     json.RawMessage `json:"agent_response"`
	Evidence *evidence       `json:"evidence,omitempty"`
}

// Only retain counts and tool names, never deltas, arguments or query text.
func events(rd io.Reader, id string) *evidence {
	if id == "" {
		return nil
	}
	e := &evidence{ID: id}
	pending := map[string]string{}
	seq := 0
	scanner := bufio.NewScanner(rd)
	scanner.Buffer(nil, 4<<20)
	for scanner.Scan() {
		var v struct {
			ID                 string `json:"run_id"`
			Call               string `json:"call_id"`
			Seq                int
			Type, Tool, Status string
		}
		if json.Unmarshal(scanner.Bytes(), &v) != nil {
			return nil
		}
		if v.ID != id {
			continue
		}
		seq++
		if e.Complete || v.Seq != seq || (seq == 1) != (v.Type == "run.started") {
			return nil
		}
		switch v.Type {
		case "model.started":
			e.Models++
		case "tool.started":
			if v.Call == "" || v.Tool == "" || pending[v.Call] != "" {
				return nil
			}
			pending[v.Call] = v.Tool
			e.Tools = append(e.Tools, v.Tool)
		case "tool.finished":
			if v.Tool == "" || pending[v.Call] != v.Tool {
				return nil
			}
			delete(pending, v.Call)
			if v.Tool == "read_file" {
				switch v.Status {
				case "completed":
					e.Reads++
				case "failed":
					e.ReadErrors++
				default:
					return nil
				}
			}
		case "web_search.action", "web_search.completed":
			e.Tools = append(e.Tools, "web_search")
		case "run.finished":
			if v.Status != "completed" || len(pending) != 0 {
				return nil
			}
			e.Complete = true
		}
	}
	if scanner.Err() != nil || !e.Complete || e.Models == 0 {
		return nil
	}
	return e
}

func request(ctx context.Context, url, token, prompt, eventFile string) capture {
	body, _ := json.Marshal(map[string]string{"prompt": prompt})
	start := time.Now()
	r := capture{Started: start.UTC().Format(time.RFC3339Nano)}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		r.Error = "invalid_url"
		return r
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	client := http.Client{Timeout: 135 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		r.Latency = time.Since(start).Milliseconds()
		r.Error = "transport_error"
		return r
	}
	defer resp.Body.Close()
	r.Status = resp.StatusCode
	r.Job = resp.Header.Get("X-Job-ID")
	const limit = 4 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	r.Latency = time.Since(start).Milliseconds()
	key := os.Getenv("OPENAI_API_KEY")
	var raw any
	if err != nil || len(b) > limit || strict(b, &raw) != nil || bytes.Contains(b, []byte(token)) || (key != "" && bytes.Contains(b, []byte(key))) {
		r.Error = "invalid_or_unsafe_body"
	} else {
		r.Body = b
	}
	if eventFile != "" {
		if f, err := os.Open(eventFile); err == nil {
			r.Evidence = events(f, r.Job)
			f.Close()
		}
	}
	return r
}

// Start a fresh local server for each trial. Its workspace contains only inputs.
func local(ctx context.Context, bin, model string, s scenario) (capture, error) {
	dir, err := os.MkdirTemp("", "agent-eval-")
	if err != nil {
		return capture{}, err
	}
	defer os.RemoveAll(dir)
	work := filepath.Join(dir, "inputs")
	if err = os.Mkdir(work, 0700); err != nil {
		return capture{}, err
	}
	for name, data := range s.Files {
		if !filepath.IsLocal(name) || filepath.Base(name) != name {
			return capture{}, errors.New("invalid fixture filename")
		}
		if err = os.WriteFile(filepath.Join(work, name), []byte(data), 0600); err != nil {
			return capture{}, err
		}
	}
	token := rand.Text()
	log := filepath.Join(dir, "events.jsonl")
	args := []string{"-listen", "127.0.0.1:0", "-events", log, "-web-search", "disabled", "-model", model}
	if len(s.Files) > 0 {
		args = append(args, "-workspace", work)
	}
	child, cancel := context.WithTimeout(ctx, 150*time.Second)
	defer cancel()
	cmd := exec.CommandContext(child, bin, args...)
	cmd.Dir = dir
	cmd.Env = []string{"AGENT_API_TOKEN=" + token, "OPENAI_API_KEY=" + os.Getenv("OPENAI_API_KEY")}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return capture{}, err
	}
	if err = cmd.Start(); err != nil {
		return capture{}, err
	}
	defer func() { cancel(); cmd.Wait() }()
	addr := make(chan string, 1)
	go func() {
		defer close(addr)
		reader := bufio.NewReader(io.LimitReader(stderr, 64<<10))
		const prefix = "Custom harness listening on "
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			if strings.HasPrefix(line, prefix) {
				addr <- strings.TrimSpace(strings.TrimPrefix(line, prefix))
				io.Copy(io.Discard, stderr)
				return
			}
		}
	}()
	select {
	case a := <-addr:
		host, _, err := net.SplitHostPort(a)
		if err != nil || host != "127.0.0.1" {
			return capture{}, fmt.Errorf("harness did not start on loopback")
		}
		return request(child, "http://"+a+"/v1/run", token, s.Prompt, log), nil
	case <-time.After(10 * time.Second):
		return capture{}, errors.New("startup timeout")
	case <-child.Done():
		return capture{}, child.Err()
	}
}
