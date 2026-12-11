package harness

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func PlaywrightTransport(origin, script string) (*mcp.CommandTransport, func(), error) {
	target, err := url.Parse(origin)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") ||
		target.Hostname() == "" || target.User != nil || target.RawQuery != "" || target.ForceQuery ||
		target.Fragment != "" || (target.Path != "" && target.Path != "/") {
		return nil, nil, errors.New("PLAYWRIGHT_ORIGIN must be an HTTP(S) origin without credentials or a path")
	}
	script, err = filepath.Abs(script)
	if err != nil {
		return nil, nil, err
	}
	if _, err := os.Stat(script); err != nil {
		return nil, nil, fmt.Errorf("locate Playwright MCP script: %w", err)
	}

	home, err := os.MkdirTemp("", "custom-harness-browser-")
	if err != nil {
		return nil, nil, fmt.Errorf("prepare Playwright MCP directory: %w", err)
	}
	cmd := exec.Command("node", script)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"TMPDIR=" + home,
		"PLAYWRIGHT_ORIGIN=" + origin,
		"PLAYWRIGHT_BROWSERS_PATH=0",
	}
	transport := &mcp.CommandTransport{Command: cmd, TerminateDuration: time.Second}
	return transport, func() { os.RemoveAll(home) }, nil
}
