package telemetry

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestJobSamplingUsesStableBoundaries(t *testing.T) {
	// The first eight bytes of SHA-256("abc") are ba7816bf8f01cfea.
	const bucket = 74
	if selected("abc", 0) || !selected("abc", 10_000) || selected("abc", bucket) || !selected("abc", bucket+1) {
		t.Fatal("sample selection must use a stable bucket and a strict threshold")
	}
}

func TestPayloadMasksCredsBeforeTruncating(t *testing.T) {
	redact := newRedactor([]string{"test-config-secret"})
	input := `{"list":[{"api_key":"fixture-api","value":"test-config-secret"}],"encrypted_content":"fixture-blob","body":"Bearer fixture-auth","item":9223372036854775807}`
	got, cut := redact.payload(input)
	if cut || !strings.Contains(got, `"item":9223372036854775807`) || !strings.Contains(got, `"body":"Bearer [REDACTED]"`) {
		t.Fatalf("unexpected masked payload %q", got)
	}
	for _, secret := range []string{"fixture-api", "test-config-secret", "fixture-blob", "fixture-auth"} {
		if strings.Contains(got, secret) {
			t.Fatalf("payload contains secret %q", secret)
		}
	}
	got, cut = redact.payload("secret=whole-value\n" + strings.Repeat("가", MaxPayloadBytes))
	if !cut || len(got) > MaxPayloadBytes || !utf8.ValidString(got) || strings.Contains(got, "whole-value") {
		t.Fatal("payload should be masked and truncated at a UTF-8 boundary")
	}
}
