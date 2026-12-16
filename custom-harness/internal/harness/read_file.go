package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"custom-harness/internal/responses"
)

const maxFileBytes = 64 * 1024

func ReadFile(workspace *os.Root) Function {
	return Function{
		Recover: func(context.Context, Step) (Recovery, error) { return Recovery{Action: Retry}, nil },
		Definition: responses.FunctionTool{
			Type:        "function",
			Name:        "read_file",
			Description: "Read a UTF-8 text file (at most 64 KiB) from the workspace using a relative path.",
			Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": {
					"type": "string",
					"description": "Path relative to the workspace, for example fixture.txt."
				}
			},
			"required": ["path"],
			"additionalProperties": false
		}`),
			Strict: true,
		},
		Server: "workspace", workspace: workspace,
		Call: func(_ context.Context, arguments string) (string, error) {
			result, err := readFile(workspace, arguments)
			if err != nil {
				return "", err
			}
			body, err := json.Marshal(result)
			return string(body), err
		},
	}
}

func readFile(workspace *os.Root, encodedArguments string) (map[string]string, error) {
	var arguments map[string]string
	if err := json.Unmarshal([]byte(encodedArguments), &arguments); err != nil || len(arguments) != 1 || arguments["path"] == "" {
		return nil, errors.New("read_file expects one non-empty string argument named path")
	}
	path := arguments["path"]
	if !filepath.IsLocal(path) {
		return nil, errors.New("path must be relative and stay within the workspace")
	}

	info, err := workspace.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("file not found in the workspace")
	}
	if err != nil {
		return nil, errors.New("cannot access file within the workspace")
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("path must refer to a regular file")
	}
	if info.Size() > maxFileBytes {
		return nil, fmt.Errorf("file exceeds the %d-byte limit", maxFileBytes)
	}

	file, err := openForRead(workspace, path)
	if err != nil {
		return nil, errors.New("cannot open file within the workspace")
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("path must refer to a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxFileBytes+1))
	if err != nil {
		return nil, errors.New("cannot read file")
	}
	if len(data) > maxFileBytes {
		return nil, fmt.Errorf("file exceeds the %d-byte limit", maxFileBytes)
	}
	if !utf8.Valid(data) {
		return nil, errors.New("file is not valid UTF-8")
	}
	return map[string]string{"path": path, "text": string(data)}, nil
}
