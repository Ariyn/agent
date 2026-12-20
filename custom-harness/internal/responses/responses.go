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

type TextConfig struct {
	Format json.RawMessage `json:"format"`
}

type Request struct {
	Text         *TextConfig `json:"text,omitempty"`
	Model        string      `json:"model"`
	Instructions string      `json:"instructions,omitempty"`
	Input        []any       `json:"input"`
	Tools        []any       `json:"tools,omitempty"`
	MaxToolCalls int         `json:"max_tool_calls,omitempty"`
	Include      []string    `json:"include,omitempty"`
	Stream       bool        `json:"stream"`
	Store        bool        `json:"store"`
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

type FunctionTool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	Strict      bool            `json:"strict"`
}

type WebSearchTool struct {
	Type              string `json:"type"`
	ExternalWebAccess bool   `json:"external_web_access"`
}

type FunctionCallOutput struct {
	Type   string `json:"type"`
	CallID string `json:"call_id"`
	Output string `json:"output"`
}

func NewTextRequest(model, instructions, prompt string) Request {
	return Request{
		Model:        model,
		Instructions: instructions,
		Input: []any{InputMessage{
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
	RequestID string       `json:"-"`
	ID        string       `json:"id"`
	Status    string       `json:"status"`
	Output    []OutputItem `json:"output"`
	Usage     *Usage       `json:"usage"`
	Error     struct {
		Code string `json:"code"`
	} `json:"error"`
	IncompleteDetails struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Raw json.RawMessage `json:"-"`
}

type Usage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	InputTokensDetails struct {
		CachedTokens     int `json:"cached_tokens"`
		CacheWriteTokens int `json:"cache_write_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

type OutputContent struct {
	Type        string `json:"type"`
	Text        string `json:"text"`
	Refusal     string `json:"refusal"`
	Annotations []struct {
		URL string `json:"url"`
	} `json:"annotations"`
}

type OutputItem struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Phase     string          `json:"phase"`
	Status    string          `json:"status"`
	CallID    string          `json:"call_id"`
	Name      string          `json:"name"`
	Arguments string          `json:"arguments"`
	Content   []OutputContent `json:"content"`
	Action    *struct {
		Type    string   `json:"type"`
		Query   string   `json:"query"`
		Queries []string `json:"queries"`
		URL     string   `json:"url"`
		Sources []struct {
			URL string `json:"url"`
		} `json:"sources"`
	} `json:"action"`
	Raw json.RawMessage `json:"-"`
}

func (item *OutputItem) UnmarshalJSON(data []byte) error {
	type plainItem OutputItem
	if err := json.Unmarshal(data, (*plainItem)(item)); err != nil {
		return err
	}
	// Replay the original item with provider-owned fields intact.
	item.Raw = bytes.Clone(data)
	return nil
}

func Create(ctx context.Context, client *http.Client, endpoint, apiKey string, input Request) (Response, error) {
	result, err := post(ctx, client, endpoint, apiKey, input, "application/json")
	if err != nil {
		return Response{}, err
	}
	defer result.Body.Close()
	body, err := io.ReadAll(result.Body)
	if err != nil {
		return Response{}, fmt.Errorf("read Responses result: %w", err)
	}
	response, err := decodeResponse(body)
	response.RequestID = result.Header.Get("x-request-id")
	return response, err
}

func post(ctx context.Context, client *http.Client, endpoint, apiKey string, input Request, accept string) (*http.Response, error) {
	payload, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("encode Responses request: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("create Responses request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+apiKey)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", accept)

	result, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("send Responses request: %w", err)
	}
	if result.StatusCode < 200 || result.StatusCode >= 300 {
		defer result.Body.Close()
		return nil, httpError(result)
	}
	return result, nil
}

func decodeResponse(body []byte) (Response, error) {
	var response Response
	if err := json.Unmarshal(body, &response); err != nil {
		return Response{}, fmt.Errorf("decode Responses result: %w", err)
	}
	response.Raw = bytes.Clone(body)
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
		if item.Type != "message" || item.Phase == "commentary" {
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
