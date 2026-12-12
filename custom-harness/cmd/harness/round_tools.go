package main

import (
	"context"
	"maps"
	"slices"
	"time"

	"custom-harness/internal/harness"
	"custom-harness/internal/telemetry"
)

const mcpSetupTimeout = 15 * time.Second

type roundToolState struct {
	pending  *pendingToolRefresh
	sessions []runMCPSession
}

type pendingToolRefresh struct {
	tools   toolConfig
	touched map[string]bool
	callIDs []string
}

type runMCPSession struct {
	name   string
	config mcpServerConfig
	bind   harness.MCPBinder
	close  func()
}

type roundToolSnapshot struct {
	servers  map[string]mcpServerConfig
	bindings map[string]map[string]string
	active   map[string]bool
	touched  map[string]bool
}

func (config runConfig) scheduleToolRefresh(ctx context.Context, tools toolConfig, server string) (when, activation string) {
	state := config.roundTools
	if state == nil {
		return "next_run", ""
	}
	if state.pending == nil {
		state.pending = &pendingToolRefresh{touched: make(map[string]bool)}
	}
	state.pending.tools = tools
	state.pending.touched[server] = true
	if id := telemetry.CallID(ctx); id != "" {
		state.pending.callIDs = append(state.pending.callIDs, id)
	}
	return "next_round", "pending"
}

func (config runConfig) mcpBindings() map[string]map[string]string {
	bindings := make(map[string]map[string]string)
	for _, tool := range config.tools.Tools {
		if tool.Kind == "mcp" && config.toolEnabled(tool) {
			if bindings[tool.Server] == nil {
				bindings[tool.Server] = make(map[string]string)
			}
			bindings[tool.Server][tool.Name] = tool.Tool
		}
	}
	return bindings
}

func snapshotTools(config runConfig, functions []harness.Function) roundToolSnapshot {
	active := make(map[string]bool)
	for _, function := range functions {
		if function.MCP {
			active[function.Server] = true
		}
	}
	return roundToolSnapshot{servers: config.tools.Servers, bindings: config.mcpBindings(), active: active}
}

func (snapshot *roundToolSnapshot) wasUnavailable(name string, server mcpServerConfig, bindings map[string]string) bool {
	return snapshot != nil && !snapshot.active[name] && !snapshot.touched[name] && sameMCPServer(snapshot.servers[name], server) &&
		maps.Equal(snapshot.bindings[name], bindings)
}

func sameMCPServer(a, b mcpServerConfig) bool {
	return a.Transport == b.Transport && a.Preset == b.Preset && a.Command == b.Command && a.URL == b.URL && slices.Equal(a.Args, b.Args)
}

func (config runConfig) bindMCP(ctx context.Context, name string, bindings map[string]string, refreshCatalog bool) (result map[string]harness.Function, cleanup func(), err error) {
	server := config.tools.Servers[name]
	ctx, phase := telemetry.Begin(ctx, "mcp.prepare", "mcp.prepare", "mcp_prepare", telemetry.Fields{"server": name, "transport": server.Transport})
	defer func() {
		err = telemetry.At(err, "mcp_prepare", "tool_setup_error")
		phase.End(err, nil)
		telemetry.FromContext(ctx).MCPOperation(ctx, "prepare", err)
	}()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, mcpSetupTimeout)
	defer cancel()
	state := config.roundTools
	if state != nil {
		for _, entry := range state.sessions {
			if entry.name == name && sameMCPServer(entry.config, server) {
				functions, err := entry.bind(ctx, bindings, refreshCatalog)
				return functions, func() {}, err
			}
		}
	}
	bind, closeSession, err := config.connectMCP(ctx, name)
	if err != nil {
		return nil, nil, err
	}
	functions, err := bind(ctx, bindings, false)
	if err != nil {
		closeSession()
		return nil, nil, err
	}
	if state == nil {
		return functions, closeSession, nil
	}
	state.sessions = append(state.sessions, runMCPSession{name: name, config: server, bind: bind, close: closeSession})
	return functions, func() {}, nil
}

// Keep sessions reachable from the committed catalog. A probe can open a new
// endpoint for the same server name while the current round still uses the old one.
func (state *roundToolState) retain(snapshot roundToolSnapshot) {
	state.sessions = slices.DeleteFunc(state.sessions, func(entry runMCPSession) bool {
		if snapshot.active[entry.name] && sameMCPServer(snapshot.servers[entry.name], entry.config) {
			return false
		}
		entry.close()
		return true
	})
}

func (state *roundToolState) close() {
	for _, entry := range state.sessions {
		entry.close()
	}
}
