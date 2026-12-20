package telemetry

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const MaxPayloadBytes = 16 << 10

// Payload fields go through credential masking and size limits, and are never
// attached to spans. JSON payloads are also inspected by field name.
type Payload string

type redactor struct{ secrets []string }

func newRedactor(values []string) redactor {
	var secrets []string
	for _, value := range values {
		if value != "" {
			secrets = append(secrets, value)
		}
	}
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	return redactor{secrets: secrets}
}

var (
	authHeader = regexp.MustCompile(`(?im)\b(?:proxy-)?authorization\s*[:=]\s*[^\r\n,;&}]+`)
	bearer     = regexp.MustCompile(`(?i)\bBearer[ \t]+[A-Za-z0-9._~+/=-]+`)
	apiKey     = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{8,}`)
	privateKey = regexp.MustCompile(`(?s)-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY-----.*?(?:-----END (?:[A-Z0-9 ]+ )?PRIVATE KEY-----|$)`)
	credential = regexp.MustCompile(`(?i)(\b[A-Za-z0-9_.-]*(?:api[_-]?key|access[_-]?key|token|password|secret|encrypted[_-]?content)["']?\s*[:=]\s*)(?:"[^"\r\n]*"?|'[^'\r\n]*'?|[^\s,;&}\]]+)`)
	keyFormat  = strings.NewReplacer("_", "", "-", "", ".", "")
)

func (r redactor) text(value string) string {
	for _, secret := range r.secrets {
		value = strings.ReplaceAll(value, secret, "[REDACTED]")
	}
	value = authHeader.ReplaceAllString(value, "authorization: [REDACTED]")
	value = bearer.ReplaceAllString(value, "Bearer [REDACTED]")
	value = apiKey.ReplaceAllString(value, "[REDACTED]")
	value = privateKey.ReplaceAllString(value, "[REDACTED]")
	return credential.ReplaceAllString(value, "${1}[REDACTED]")
}

func (r redactor) json(value any) {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			name := strings.ToLower(keyFormat.Replace(key))
			switch {
			case name == "encryptedcontent":
				delete(value, key)
			case strings.Contains(name, "authorization") || strings.Contains(name, "apikey") || strings.Contains(name, "privatekey") || strings.Contains(name, "password") ||
				strings.Contains(name, "secret") || strings.Contains(name, "token") || strings.Contains(name, "credential") || strings.Contains(name, "cookie"):
				value[key] = "[REDACTED]"
			default:
				if text, ok := child.(string); ok {
					value[key] = r.text(text)
				} else {
					r.json(child)
				}
			}
		}
	case []any:
		for i, child := range value {
			if text, ok := child.(string); ok {
				value[i] = r.text(text)
			} else {
				r.json(child)
			}
		}
	}
}

func (r redactor) payload(value string) (text string, truncated bool) {
	return r.payloadLimit(value, MaxPayloadBytes)
}

// MaskPayloadLimit applies the same structured redaction before clipping a job-local record.
func MaskPayloadLimit(value string, limit int, secrets ...string) (string, bool) {
	return newRedactor(secrets).payloadLimit(value, max(0, limit))
}

func (r redactor) payloadLimit(value string, limit int) (string, bool) {
	var data any
	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.UseNumber()
	if json.Valid([]byte(value)) && decoder.Decode(&data) == nil {
		switch data.(type) {
		case map[string]any, []any:
			r.json(data)
			if encoded, err := json.Marshal(data); err == nil {
				return truncateLimit(string(encoded), limit)
			}
		}
	}
	return truncateLimit(r.text(value), limit)
}

func truncateText(value string) (string, bool) {
	return truncateLimit(value, MaxPayloadBytes)
}

func truncateLimit(value string, limit int) (string, bool) {
	value = strings.ToValidUTF8(value, "�")
	if len(value) > limit {
		end := limit
		for !utf8.RuneStart(value[end]) {
			end--
		}
		return strings.Clone(value[:end]), true
	}
	return value, false
}

// MaskPayload applies the same policy even when telemetry is disabled.
func MaskPayload(value string, secrets ...string) (string, bool) {
	return newRedactor(secrets).payload(value)
}

// MaskText preserves plain text formatting and does not apply log size limits.
func MaskText(value string, secrets ...string) string {
	return newRedactor(secrets).text(value)
}
