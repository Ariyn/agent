package responses

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const Endpoint = "https://api.openai.com/v1/responses"

type Request struct {
	Model        string         `json:"model"`
	Instructions string         `json:"instructions,omitempty"`
	Input        []InputMessage `json:"input"`
	Stream       bool           `json:"stream"`
	Store        bool           `json:"store"`
}

type InputMessage struct {
	Type    string      `json:"type"`
	Role    string      `json:"role"`
	Content []InputText `json:"content"`
}

type InputText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func NewTextRequest(model, instructions, prompt string) Request {
	return Request{
		Model:        model,
		Instructions: instructions,
		Input: []InputMessage{{
			Type: "message",
			Role: "user",
			Content: []InputText{{
				Type: "input_text",
				Text: prompt,
			}},
		}},
		Stream: false,
		Store:  false,
	}
}

type Response struct {
	Status string `json:"status"`
	Output []struct {
		Type    string `json:"type"`
		Content []struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			Refusal string `json:"refusal"`
		} `json:"content"`
	} `json:"output"`
	Error struct {
		Code string `json:"code"`
	} `json:"error"`
	IncompleteDetails struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Raw json.RawMessage `json:"-"`
}

func Create(ctx context.Context, client *http.Client, endpoint, apiKey string, payload []byte) (Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return Response{}, fmt.Errorf("create Responses request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+apiKey)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")

	result, err := client.Do(request)
	if err != nil {
		return Response{}, fmt.Errorf("send Responses request: %w", err)
	}
	defer result.Body.Close()
	if result.StatusCode < 200 || result.StatusCode >= 300 {
		return Response{}, httpError(result)
	}

	body, err := io.ReadAll(result.Body)
	if err != nil {
		return Response{}, fmt.Errorf("read Responses result: %w", err)
	}
	var response Response
	if err := json.Unmarshal(body, &response); err != nil {
		return Response{}, fmt.Errorf("decode Responses result: %w", err)
	}
	response.Raw = body
	return response, nil
}

func httpError(response *http.Response) error {
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	var details []string
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&body); err == nil && body.Error.Code != "" {
		details = append(details, "code="+body.Error.Code)
	}
	if requestID := response.Header.Get("x-request-id"); requestID != "" {
		details = append(details, "request_id="+requestID)
	}
	if len(details) == 0 {
		return fmt.Errorf("Responses API returned HTTP %d", response.StatusCode)
	}
	return fmt.Errorf("Responses API returned HTTP %d (%s)", response.StatusCode, strings.Join(details, ", "))
}

func (r Response) CompletionError() error {
	if r.Status == "completed" {
		return nil
	}
	reason := r.IncompleteDetails.Reason
	if r.Error.Code != "" {
		reason = r.Error.Code
	}
	if reason != "" {
		return fmt.Errorf("Responses API finished with status %q (%s)", r.Status, reason)
	}
	return fmt.Errorf("Responses API finished with status %q", r.Status)
}

func (r Response) Text() string {
	var parts []string
	for _, item := range r.Output {
		if item.Type != "message" {
			continue
		}
		for _, content := range item.Content {
			switch content.Type {
			case "output_text":
				parts = append(parts, content.Text)
			case "refusal":
				parts = append(parts, content.Refusal)
			}
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}
