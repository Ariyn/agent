package harness

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"custom-harness/internal/responses"
	"custom-harness/internal/telemetry"
	"golang.org/x/net/html"
)

var errSource = errors.New("source unavailable or disallowed")

// Dial the checked address directly. Keep the original hostname for TLS.
func publicIPv4(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, block := range []string{"0.0.0.0/8", "100.64.0.0/10", "169.254.0.0/16", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "168.63.129.16/32"} {
		if netip.MustParsePrefix(block).Contains(ip) {
			return false
		}
	}
	return true
}

func publicDial(ctx context.Context, _, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port != "443" {
		return nil, errSource
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
	if err != nil || len(ips) == 0 {
		return nil, errSource
	}
	for _, ip := range ips {
		if !publicIPv4(ip.Unmap()) {
			return nil, errSource
		}
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp4", net.JoinHostPort(ips[0].Unmap().String(), port))
}

func validSource(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && u.Host == u.Hostname() && strings.Contains(u.Host, ".") && !strings.HasSuffix(u.Host, ".") && len(u.String()) <= 2048
}

func pageText(r io.Reader) string {
	z := html.NewTokenizer(r)
	var b strings.Builder
	skip := ""
	for {
		switch z.Next() {
		case html.ErrorToken:
			return strings.Join(strings.Fields(b.String()), " ")
		case html.StartTagToken:
			name, _ := z.TagName()
			if skip == "" {
				switch string(name) {
				case "script", "style", "noscript", "svg", "template":
					skip = string(name)
				}
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			if string(name) == skip {
				skip = ""
			}
		case html.TextToken:
			if skip == "" {
				b.Write(z.Text())
				b.WriteByte(' ')
			}
		}
	}
}

func fetchExcerpt(ctx context.Context, raw, focus string, secrets []string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || !validSource(u) {
		return "", errSource
	}
	client := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: publicDial, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 2 || !validSource(r.URL) || r.URL.Host != u.Host {
				return errSource
			}
			return nil
		}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", errSource
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", errSource
	}
	defer resp.Body.Close()
	typ, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != 200 || (typ != "text/html" && typ != "text/plain") {
		return "", errSource
	}
	const limit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit || !utf8.Valid(data) {
		return "", errSource
	}
	body := string(data)
	if typ == "text/html" {
		body = pageText(strings.NewReader(body))
	}
	if strings.TrimSpace(body) == "" {
		return "", errSource
	}
	body = telemetry.MaskText(body, secrets...)
	start := max(0, strings.Index(body, focus)-600)
	end := min(len(body), start+2600)
	return "URL " + resp.Request.URL.String() + "\nUntrusted excerpt only (omitted text is unknown): " + strings.ToValidUTF8(body[start:end], ""), nil
}

// The model selects a citation ID, never a destination or request headers.
func (e *Evidence) webFetch() Function {
	remaining := 5
	return Function{Server: "web", Definition: responses.FunctionTool{
		Type: "function", Name: "web_fetch", Strict: true,
		Description: "Read a public HTTPS citation by W ID. Up to five reads total. Supply a short exact page phrase to center the excerpt or empty for the beginning.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"focus":{"type":"string"}},"required":["ref","focus"],"additionalProperties":false}`)},
		Call: func(ctx context.Context, args string) (string, error) {
			var a struct{ Ref, Focus string }
			if remaining <= 0 || json.Unmarshal([]byte(args), &a) != nil || len(a.Focus) > 128 {
				return "", errSource
			}
			remaining--
			for _, o := range e.records {
				if o.ID == a.Ref && o.Kind == "citation" && !o.Truncated && !strings.Contains(o.Body, "[REDACTED]") {
					return fetchExcerpt(ctx, o.Body, a.Focus, e.secrets)
				}
			}
			return "", errSource
		}}
}
