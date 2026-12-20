package main

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func loadDotenv(path string) (map[string]string, error) {
	if path != "" {
		return readDotenv(path)
	}

	values, err := readDotenv(".env")
	if !errors.Is(err, fs.ErrNotExist) {
		return values, err
	}
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if filepath.Base(dir) == "custom-harness" {
		values, err = readDotenv(filepath.Join("..", ".env"))
		if !errors.Is(err, fs.ErrNotExist) {
			return values, err
		}
	}
	return nil, nil
}

func readDotenv(path string) (map[string]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	values := make(map[string]string)
	scanner := bufio.NewScanner(file)
	for line := 1; scanner.Scan(); line++ {
		entry := scanner.Text()
		if line == 1 {
			entry = strings.TrimPrefix(entry, "\uFEFF")
		}
		entry = strings.TrimSpace(entry)
		if strings.HasPrefix(entry, "export ") || strings.HasPrefix(entry, "export\t") {
			entry = strings.TrimSpace(entry[len("export"):])
		}
		name, value, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		name = strings.TrimSpace(name)
		switch name {
		case "OPENAI_API_KEY", "OPENAI_MODEL", "CODEX_MODEL", "AGENT_API_TOKEN", "CODEX_WEB_SEARCH_MODE", "PLAYWRIGHT_ORIGIN",
			"OTEL_EXPORTER_OTLP_ENDPOINT", "HARNESS_TELEMETRY_SAMPLE_PERCENT", "HARNESS_TELEMETRY_ENVIRONMENT", "HARNESS_PLANNER_MODE", "HARNESS_VERIFIER_MODE", "HARNESS_REPAIR_MAX_ATTEMPTS":
			parsed, ok := parseDotenvValue(strings.TrimSpace(value))
			if !ok {
				return nil, fmt.Errorf("%s:%d: invalid quoted value for %s", path, line, name)
			}
			values[name] = parsed
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return values, nil
}

func parseDotenvValue(value string) (string, bool) {
	if strings.HasPrefix(value, "'") || strings.HasPrefix(value, "\"") {
		parsed, rest, closed := strings.Cut(value[1:], value[:1])
		rest = strings.TrimSpace(rest)
		return parsed, closed && (rest == "" || strings.HasPrefix(rest, "#"))
	}
	parsed, _, _ := strings.Cut(value, "#")
	return strings.TrimSpace(parsed), true
}

func configValue(dotenv map[string]string, names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			return value
		}
	}
	for _, name := range names {
		if value := strings.TrimSpace(dotenv[name]); value != "" {
			return value
		}
	}
	return ""
}
