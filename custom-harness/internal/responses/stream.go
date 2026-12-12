package responses

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

type StreamEvent struct {
	Type     string          `json:"type"`
	Delta    string          `json:"delta"`
	Item     *OutputItem     `json:"item"`
	Response json.RawMessage `json:"response"`
	Code     string          `json:"code"`
}

func Stream(ctx context.Context, client *http.Client, endpoint, apiKey string, input Request, emit func(StreamEvent)) (Response, error) {
	input.Stream = true
	result, err := post(ctx, client, endpoint, apiKey, input, "text/event-stream")
	if err != nil {
		return Response{}, err
	}
	defer result.Body.Close()
	response, err := readStream(result.Body, emit)
	response.RequestID = result.Header.Get("x-request-id")
	return response, err
}

func readStream(body io.Reader, emit func(StreamEvent)) (Response, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	var data bytes.Buffer
	for scanner.Scan() {
		line := scanner.Text()
		if value, ok := strings.CutPrefix(line, "data:"); ok {
			data.WriteString(strings.TrimPrefix(value, " "))
			data.WriteByte('\n')
		}
		if line != "" || data.Len() == 0 {
			continue
		}
		if bytes.Equal(bytes.TrimSpace(data.Bytes()), []byte("[DONE]")) {
			break
		}
		var event StreamEvent
		if err := json.Unmarshal(data.Bytes(), &event); err != nil {
			return Response{}, fmt.Errorf("decode Responses stream event: %w", err)
		}
		data.Reset()
		switch event.Type {
		case "response.completed", "response.failed", "response.incomplete":
			return decodeResponse(event.Response)
		case "error":
			return Response{}, fmt.Errorf("Responses stream error (code=%q)", event.Code)
		default:
			emit(event)
		}
	}
	if err := scanner.Err(); err != nil {
		return Response{}, fmt.Errorf("read Responses stream: %w", err)
	}
	return Response{}, errors.New("Responses stream ended before a terminal event")
}
