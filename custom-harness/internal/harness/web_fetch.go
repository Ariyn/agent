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

type fetchError string

func (e fetchError) Error() string { return string(e) }

const (
	errSource     fetchError = "source_not_observed"
	errPolicy     fetchError = "source_disallowed"
	errNetwork    fetchError = "network_error"
	errInvalidURL fetchError = "invalid_url"
)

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
		return nil, errPolicy
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
	if err != nil || len(ips) == 0 {
		return nil, errNetwork
	}
	for _, ip := range ips {
		if !publicIPv4(ip.Unmap()) {
			return nil, errPolicy
		}
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp4", net.JoinHostPort(ips[0].Unmap().String(), port))
}

func validSource(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && u.Host == u.Hostname() && strings.Contains(u.Host, ".") && !strings.HasSuffix(u.Host, ".") && len(u.String()) <= 2048
}

func pageText(r io.Reader) string {
	doc, err := html.Parse(r)
	if err != nil {
		return ""
	}
	var main, other strings.Builder
	var walk func(*html.Node, bool)
	walk = func(n *html.Node, primary bool) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "noscript", "svg", "template", "nav", "footer", "aside", "iframe":
				return
			case "main", "article":
				primary = true
			case "header":
				if !primary {
					return
				}
			}
			for _, attr := range n.Attr {
				if attr.Key == "hidden" || (attr.Key == "aria-hidden" && attr.Val == "true") {
					return
				}
				if attr.Key == "role" {
					switch attr.Val {
					case "navigation", "banner", "contentinfo", "menu":
						return
					case "main", "article":
						primary = true
					}
				}
				if attr.Key == "id" || attr.Key == "class" {
					for _, name := range strings.Fields(strings.ToLower(attr.Val)) {
						switch name {
						case "navigation", "navbar", "gnb", "lnb", "breadcrumb", "breadcrumbs", "footer", "sidebar", "skipnavigation":
							return
						case "product-detail", "product_detail", "xans-product-detail", "article-body", "entry-content":
							primary = true
						}
					}
				}
			}
		}
		if n.Type == html.TextNode {
			dst := &other
			if primary {
				dst = &main
			}
			dst.WriteString(n.Data)
			dst.WriteByte(' ')
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child, primary)
		}
	}
	walk(doc, false)
	if text := strings.Join(strings.Fields(main.String()), " "); text != "" {
		return text
	}
	return strings.Join(strings.Fields(other.String()), " ")
}

func webExcerpt(body, focus string) string {
	at := matchAt(body, strings.TrimSpace(focus))
	if at < 0 {
		longest := 0
		for _, term := range strings.Fields(focus) {
			if len(term) > longest && len(term) >= 4 {
				if i := matchAt(body, term); i >= 0 {
					at = i
					longest = len(term)
				}
			}
		}
	}
	part, _ := excerpt(body, max(0, at-600))
	return part
}

type webPage struct{ url, body string }

func fetchPage(ctx context.Context, raw string, secrets []string) (webPage, error) {
	u, err := url.Parse(raw)
	if err != nil || !validSource(u) {
		return webPage{}, errInvalidURL
	}
	client := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: publicDial, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 2 || !validSource(r.URL) || r.URL.Host != u.Host {
				return errPolicy
			}
			return nil
		}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return webPage{}, errInvalidURL
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, errPolicy) {
			return webPage{}, errPolicy
		}
		return webPage{}, errNetwork
	}
	defer resp.Body.Close()
	return readWebPage(resp, secrets)
}

func readWebPage(resp *http.Response, secrets []string) (webPage, error) {
	typ, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK {
		return webPage{}, fetchError("http_error")
	}
	if typ != "text/html" && typ != "text/plain" {
		return webPage{}, fetchError("unsupported_content")
	}
	const limit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return webPage{}, errNetwork
	}
	if len(data) > limit {
		return webPage{}, fetchError("content_too_large")
	}
	if !utf8.Valid(data) {
		return webPage{}, fetchError("unsupported_content")
	}
	body := string(data)
	if typ == "text/html" {
		body = pageText(strings.NewReader(body))
	}
	if strings.TrimSpace(body) == "" {
		return webPage{}, fetchError("empty_content")
	}
	body = telemetry.MaskText(body, secrets...)
	if len(body) > limit {
		return webPage{}, fetchError("content_too_large")
	}
	return webPage{telemetry.MaskText(resp.Request.URL.String(), secrets...), body}, nil
}

// Resolve only references observed by the hosted search in this job.
func (e *executionLog) webFetch() Function {
	return e.webReader(fetchPage)
}

func (e *executionLog) webReader(fetch func(context.Context, string, []string) (webPage, error)) Function {
	remaining := 5
	pages := make(map[string]webPage)
	return Function{Server: "web", Definition: responses.FunctionTool{
		Type: "function", Name: "web_fetch", Strict: true,
		Description: "After web search, read a public HTTPS source using its exact search result URL as ref. On source_not_observed, choose an exact URL from existing search results without editing it. Up to five reads total. Supply a distinctive phrase to center the excerpt or empty for the beginning.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"focus":{"type":"string","maxLength":128,"description":"At most 128 Unicode characters."}},"required":["ref","focus"],"additionalProperties":false}`)},
		Call: func(ctx context.Context, args string) (string, error) {
			var a struct{ Ref, Focus *string }
			if remaining <= 0 {
				return "", fetchError("fetch_limit_exceeded")
			}
			if json.Unmarshal([]byte(args), &a) != nil || a.Ref == nil || a.Focus == nil {
				return "", fetchError("invalid_arguments")
			}
			if utf8.RuneCountInString(*a.Focus) > 128 {
				return "", fetchError("focus_too_long")
			}
			ref := *a.Ref
			if u, err := url.Parse(ref); err != nil || !validSource(u) {
				return "", errInvalidURL
			}
			if !e.sources[ref] {
				return "", errSource
			}
			remaining--
			page, ok := pages[ref]
			if !ok {
				var err error
				page, err = fetch(ctx, ref, e.secrets)
				if err != nil {
					return "", err
				}
				pages[ref] = page
			}
			return "URL " + page.url + "\nUntrusted excerpt only (omitted text is unknown): " + webExcerpt(page.body, *a.Focus), nil
		}}
}
