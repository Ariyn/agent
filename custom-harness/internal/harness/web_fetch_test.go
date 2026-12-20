package harness

import (
	"context"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

func TestFetchPolicy(t *testing.T) {
	for _, s := range []string{"10.2.3.4", "100.64.0.1", "127.0.0.1", "169.254.169.254", "192.168.1.1", "172.20.0.1", "::1", "fc00::1", "::ffff:127.0.0.1", "168.63.129.16"} {
		if publicIPv4(netip.MustParseAddr(s).Unmap()) {
			t.Fatal(s)
		}
	}
	if !publicIPv4(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("public IP denied")
	}
	for _, s := range []string{"http://example.org", "https://example.org:8080", "https://user@example.org", "file:///etc/passwd", "https://agent"} {
		u, _ := url.Parse(s)
		if validSource(u) {
			t.Fatal(s)
		}
	}
	if got := pageText(strings.NewReader("<script>hidden</script><style>hidden</style><b>가격</b> 2,000원 &amp; 품절")); got != "가격 2,000원 & 품절" {
		t.Fatal(got)
	}
	e := logFrom(WithExecutionLog(t.Context()))
	if _, err := e.webFetch().Call(t.Context(), `{"ref":"https://example.org"}`); err == nil {
		t.Fatal("accepted arbitrary URL")
	}
}

func TestWebFetchValidationAndReadLimit(t *testing.T) {
	e := logFrom(WithExecutionLog(t.Context()))
	const ref = "https://example.org/page?id=1"
	e.sources[ref] = true
	requests := 0
	reader := e.webReader(func(_ context.Context, raw string, _ []string) (webPage, error) {
		requests++
		if raw != ref {
			t.Fatal(raw)
		}
		return webPage{url: raw, body: "ok"}, nil
	})
	call := func(args string, want error) {
		t.Helper()
		if _, err := reader.Call(t.Context(), args); err != want {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	prefix := `{"ref":"` + ref + `","focus":"`
	call(`{}`, fetchError("invalid_arguments"))
	call(`{"ref":"http://example.org","focus":""}`, errInvalidURL)
	call(prefix+strings.Repeat("한", 129)+`"}`, fetchError("focus_too_long"))
	for range 6 {
		call(`{"ref":"https://example.org/page","focus":""}`, errSource)
	}
	if requests != 0 {
		t.Fatal("invalid ref fetched")
	}
	args := prefix + strings.Repeat("한", 128) + `"}`
	for range 5 {
		call(args, nil)
	}
	call(args, fetchError("fetch_limit_exceeded"))
	if requests != 1 {
		t.Fatal(requests)
	}
}

func TestWebPageErrors(t *testing.T) {
	for _, tc := range []struct {
		status     int
		mime, body string
		want       fetchError
	}{
		{404, "text/plain", "private response", "http_error"},
		{200, "application/pdf", "pdf", "unsupported_content"},
		{200, "text/plain", "\xff", "unsupported_content"},
		{200, "text/html", "<script>ignored</script>", "empty_content"},
		{200, "text/plain", strings.Repeat("a", (2<<20)+1), "content_too_large"},
	} {
		resp := &http.Response{StatusCode: tc.status, Header: http.Header{"Content-Type": {tc.mime}}, Body: io.NopCloser(strings.NewReader(tc.body))}
		if _, err := readWebPage(resp, nil); err != tc.want {
			t.Errorf("got %v, want %v", err, tc.want)
		}
	}
}
