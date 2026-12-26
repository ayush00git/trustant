// Copyright 2025-2026 Nuvolaris Inc
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published
// by the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

// mcpproxy.go re-exposes the current app's own MCP servers on the Trustant
// MCP endpoint (spec/22-mcpserver.md). It reads the private, credential-
// bearing config launch writes (writeManagedMCPConfigs), connects to every
// server as an MCP client, and registers each remote tool as
// <server>__<tool>. Credentials stay on this host: the external agent only
// ever sees the tools.
//
// Tool names are stable: every tool a server ever exposed is remembered in a
// catalog cache (mcpToolCachePath) and stays registered as a stub while no
// app is active or its server is down, so clients that ignore
// notifications/tools/list_changed (Codex) still see the same tool list.

package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpProxyConnectTimeout bounds one server's start + initialize + tools/list.
// The openserverless MCP runs through tsx and can take a while to boot.
var mcpProxyConnectTimeout = 90 * time.Second

// mcpProxyRetryInterval is how long a server that is down is left alone
// before a /mcp request starts it again.
var mcpProxyRetryInterval = time.Minute

type proxiedMCPServer struct {
	session *mcp.ClientSession
	cmd     *exec.Cmd
	tools   []string
}

type mcpProxyManager struct {
	mu        sync.Mutex
	app       string
	mtime     time.Time
	syncing   bool
	syncs     sync.WaitGroup // background restarts (tests wait for them)
	stubbed   bool
	servers   map[string]*proxiedMCPServer
	status    map[string]string
	entries   map[string]mcpServerEntry        // the config of the last restart
	failed    map[string]time.Time             // servers that are down, and when they were last tried
	runtime   string                           // the app's own runtime manifest (writeProxyRuntimeManifest)
	register  func(*mcp.Tool, mcp.ToolHandler) // test seam; default mcpServer.AddTool
	remove    func(...string)
	cfgPath   func(projectDir string) (string, error)
	appFn     func() string          // test seam; default the current app when its init is ready
	cachePath func() (string, error) // test seam; default mcpToolCachePath
}

// cachedMCPTool is one tool of a proxied server as last seen live.
type cachedMCPTool struct {
	Name        string               `json:"name"`
	Title       string               `json:"title,omitempty"`
	Description string               `json:"description,omitempty"`
	InputSchema any                  `json:"inputSchema,omitempty"`
	Annotations *mcp.ToolAnnotations `json:"annotations,omitempty"`
}

// mcpToolCachePath is the tool catalog of every proxied server ever started,
// next to the per-app private MCP configs. It holds only tool metadata.
func mcpToolCachePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "trustant", "runtime", "mcp-tools.json"), nil
}

// embeddedMCPTools is the tool catalog of the app's MCP servers, in the format
// of mcpToolCachePath. A new hosted pod has no cache, and Codex keeps the tool
// list it reads when it connects, before those servers are up.
//
//go:embed mcptools.json
var embeddedMCPTools []byte

const mcpStubStatus = "stub (app not ready)"

func (m *mcpProxyManager) appName() string {
	if m.appFn != nil {
		return m.appFn()
	}
	if mcpInit.snapshot().State != "ready" {
		return ""
	}
	return mcpApp()
}

var mcpProxies = &mcpProxyManager{}

// wantedState is what the proxies should currently reflect: the current app once its
// init is ready, and the mtime of its private MCP config. Empty app means "no
// proxies" (stubs only).
func (m *mcpProxyManager) wantedState() (app string, mtime time.Time, cfg string) {
	app = m.appName()
	if app == "" {
		return "", time.Time{}, ""
	}
	var err error
	pathFn := m.cfgPath
	if pathFn == nil {
		pathFn = managedMCPConfigPath
	}
	cfg, err = pathFn(filepath.Join(WorkbenchDir, app))
	if err != nil {
		return app, time.Time{}, ""
	}
	if info, err := os.Stat(cfg); err == nil {
		mtime = info.ModTime()
	}
	return app, mtime, cfg
}

// maybeSync restarts the proxies in the background when the current app's readiness or
// its MCP config changed. It is called on every /mcp request and after
// init, so nothing is spawned while no MCP client is connected. The
// SDK emits notifications/tools/list_changed when the tool set changes.
func (m *mcpProxyManager) maybeSync() {
	m.ensureStubs()
	app, mtime, cfg := m.wantedState()
	m.mu.Lock()
	if m.syncing {
		m.mu.Unlock()
		return
	}
	full := app != m.app || !mtime.Equal(m.mtime)
	var retry map[string]mcpServerEntry
	if !full {
		// Same app and config: start again the servers that failed to start or
		// whose session ended, each at most once per mcpProxyRetryInterval.
		for name, at := range m.failed {
			entry, ok := m.entries[name]
			if !ok || time.Since(at) < mcpProxyRetryInterval {
				continue
			}
			if retry == nil {
				retry = map[string]mcpServerEntry{}
			}
			retry[name] = entry
			m.failed[name] = time.Now()
		}
		if retry == nil {
			m.mu.Unlock()
			return
		}
	}
	m.syncing = true
	m.app, m.mtime = app, mtime
	m.syncs.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.syncs.Done()
		defer func() {
			m.mu.Lock()
			m.syncing = false
			m.mu.Unlock()
		}()
		if full {
			m.restart(app, cfg)
			return
		}
		var wg sync.WaitGroup
		for name, entry := range retry {
			wg.Add(1)
			go func() {
				defer wg.Done()
				m.startOne(app, filepath.Join(WorkbenchDir, app), name, entry)
			}()
		}
		wg.Wait()
	}()
}

// fail records that a server is down, so maybeSync starts it again later.
func (m *mcpProxyManager) fail(name, status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.status == nil {
		m.status = map[string]string{}
	}
	if m.failed == nil {
		m.failed = map[string]time.Time{}
	}
	m.status[name] = status
	m.failed[name] = time.Now()
}

// syncNow is maybeSync without the goroutine (tests).
func (m *mcpProxyManager) syncNow() {
	m.ensureStubs()
	app, mtime, cfg := m.wantedState()
	m.mu.Lock()
	m.app, m.mtime = app, mtime
	m.mu.Unlock()
	m.restart(app, cfg)
}

func (m *mcpProxyManager) statusSnapshot() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]string, len(m.status))
	for k, v := range m.status {
		out[k] = v
	}
	return out
}

func (m *mcpProxyManager) addTool(t *mcp.Tool, h mcp.ToolHandler) {
	if m.register != nil {
		m.register(t, h)
		return
	}
	s, _ := trustantMCPServer()
	s.AddTool(t, h)
}

func (m *mcpProxyManager) removeTools(names ...string) {
	if len(names) == 0 {
		return
	}
	if m.remove != nil {
		m.remove(names...)
		return
	}
	s, _ := trustantMCPServer()
	s.RemoveTools(names...)
}

// stopAll closes every proxied server. Its tools are not removed: they are
// re-registered as stubs, so the tool list stays the same while no app runs.
func (m *mcpProxyManager) stopAll() {
	m.mu.Lock()
	servers := m.servers
	m.servers = nil
	m.status = nil
	m.entries, m.failed = nil, nil
	m.mu.Unlock()
	for _, p := range servers {
		p.close()
	}
	cache := m.loadCache()
	for name, p := range servers {
		if _, ok := cache[name]; !ok {
			m.removeTools(p.tools...) // never cached (cache unwritable): nothing to stub
		}
	}
	m.installStubs(cache)
}

// ensureStubs registers the cached tools once, before the first tools/list.
func (m *mcpProxyManager) ensureStubs() {
	m.mu.Lock()
	if m.stubbed {
		m.mu.Unlock()
		return
	}
	m.stubbed = true
	m.mu.Unlock()
	m.installStubs(m.loadCache())
}

// installStubs registers every cached tool whose server is not live.
func (m *mcpProxyManager) installStubs(cache map[string][]cachedMCPTool) {
	for _, server := range sortedKeys(cache) {
		m.mu.Lock()
		_, live := m.servers[server]
		if !live {
			if m.status == nil {
				m.status = map[string]string{}
			}
			if _, ok := m.status[server]; !ok {
				m.status[server] = mcpStubStatus
			}
		}
		m.mu.Unlock()
		if live {
			continue
		}
		for _, t := range cache[server] {
			m.registerStubTool(server, t)
		}
	}
}

func (m *mcpProxyManager) registerStubTool(server string, t cachedMCPTool) {
	name := proxyToolName(server, t.Name)
	schema := t.InputSchema
	if schema == nil {
		schema = map[string]any{"type": "object"}
	}
	m.addTool(&mcp.Tool{Name: name, Title: t.Title, Description: "[" + server + "] " + t.Description, InputSchema: schema, Annotations: t.Annotations},
		func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if hosted.Enabled {
				session, err := m.waitLive(ctx, server)
				if err != nil {
					return mcpError("%s: %s", name, err), nil
				}
				return forwardMCPCall(ctx, session, name, t.Name, req), nil
			}
			m.mu.Lock()
			app, status := m.app, m.status[server]
			m.mu.Unlock()
			if app == "" {
				return mcpError("%s: the current app is not ready yet, or this server is down: see trustant_status / app_status", name), nil
			}
			if status == "" || status == mcpStubStatus {
				status = "starting, retry in a few seconds"
			}
			return mcpError("%s: the %s MCP server of app %s is not available (%s); see app_status", name, server, app, status), nil
		})
}

// waitLive waits for init and for a server of the current app to be up, at
// most hostedToolWait in all. A server that failed is an error at once.
func (m *mcpProxyManager) waitLive(ctx context.Context, server string) (*mcp.ClientSession, error) {
	deadline := time.After(hostedToolWait)
	if err := mcpInit.ready(ctx); err != nil {
		return nil, err
	}
	m.maybeSync()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		m.mu.Lock()
		p, status := m.servers[server], m.status[server]
		_, failed := m.failed[server]
		_, configured := m.entries[server]
		missing := m.entries != nil && !configured
		m.mu.Unlock()
		switch {
		case p != nil:
			return p.session, nil
		case failed:
			return nil, fmt.Errorf("the %s MCP server is not available (%s); see app_status", server, status)
		case missing:
			return nil, fmt.Errorf("the app has no %s MCP server", server)
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline:
			return nil, fmt.Errorf("the %s MCP server is still starting: try again in a minute", server)
		}
	}
}

func (m *mcpProxyManager) cacheFile() (string, error) {
	if m.cachePath != nil {
		return m.cachePath()
	}
	return mcpToolCachePath()
}

// loadCache returns the cached tools by server; in hosted mode, the embedded
// catalog for the servers never seen live.
func (m *mcpProxyManager) loadCache() map[string][]cachedMCPTool {
	cache := m.readCache()
	if !hosted.Enabled {
		return cache
	}
	var all map[string][]cachedMCPTool
	if err := json.Unmarshal(embeddedMCPTools, &all); err != nil {
		log.Printf("[mcp proxy] invalid embedded tool catalog: %s", err)
		return cache
	}
	for server, tools := range cache {
		all[server] = tools
	}
	return all
}

func (m *mcpProxyManager) readCache() map[string][]cachedMCPTool {
	path, err := m.cacheFile()
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var cache map[string][]cachedMCPTool
	if err := json.Unmarshal(data, &cache); err != nil {
		log.Printf("[mcp proxy] ignoring invalid %s: %s", path, err)
		return nil
	}
	delete(cache, mcpViteServer) // cached by an earlier version
	return cache
}

// saveCache records the tools a server exposes now. Tools it no longer
// exposes stay in the cache, so a name once listed never disappears.
func (m *mcpProxyManager) saveCache(server string, tools []*mcp.Tool) {
	path, err := m.cacheFile()
	if err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock() // serializes the read-modify-write between servers
	cache := m.loadCache()
	if cache == nil {
		cache = map[string][]cachedMCPTool{}
	}
	seen := map[string]bool{}
	var list []cachedMCPTool
	for _, t := range tools {
		seen[t.Name] = true
		list = append(list, cachedMCPTool{Name: t.Name, Title: t.Title, Description: t.Description, InputSchema: t.InputSchema, Annotations: t.Annotations})
	}
	for _, old := range cache[server] {
		if !seen[old.Name] {
			list = append(list, old)
		}
	}
	cache[server] = list
	if err := writeJSONAtomic(path, cache, 0600); err != nil {
		log.Printf("[mcp proxy] cannot write %s: %s", path, err)
	}
}

func (p *proxiedMCPServer) close() {
	if p.session != nil {
		p.session.Close()
	}
	killProxyProcessGroup(p.cmd)
}

type mcpServerEntry struct {
	Type    string            `json:"type"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
	URL     string            `json:"url"`
}

// mcpViteServer is the server configure.go adds for an AgenticReact app: it
// lives inside the Vite dev server, which the MCP entry point never starts.
const mcpViteServer = "agentireact"

// viteOnly says a server of .mcp.json is served by the app's Vite dev server
// (localhost:5173): it cannot run here, so it is neither proxied nor stubbed.
func viteOnly(name string, e mcpServerEntry) bool {
	return name == mcpViteServer || devServerURL(e.URL)
}

func (m *mcpProxyManager) restart(app, cfg string) {
	m.stopAll()
	if app == "" || cfg == "" {
		return
	}
	data, err := os.ReadFile(cfg)
	if err != nil {
		return // not initialized yet: no config, no proxies
	}
	var config struct {
		MCPServers map[string]mcpServerEntry `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		m.setStatus("_config", "invalid "+cfg+": "+err.Error())
		return
	}
	for name, entry := range config.MCPServers {
		if viteOnly(name, entry) {
			delete(config.MCPServers, name)
		}
	}
	projectDir := filepath.Join(WorkbenchDir, app)
	runtime, err := writeProxyRuntimeManifest(app, projectDir, cfg, sortedKeys(config.MCPServers))
	if err != nil {
		log.Printf("[mcp proxy] cannot write the runtime manifest of %s: %s", app, err)
	}
	m.mu.Lock()
	m.entries, m.runtime = config.MCPServers, runtime
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, name := range sortedKeys(config.MCPServers) {
		entry := config.MCPServers[name]
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.startOne(app, projectDir, name, entry)
		}()
	}
	wg.Wait()
}

func (m *mcpProxyManager) setStatus(name, value string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.status == nil {
		m.status = map[string]string{}
	}
	m.status[name] = value
}

// writeProxyRuntimeManifest writes the runtime manifest the proxied servers of
// app read (TRUSTANT_RUNTIME_CONFIG), next to its private MCP config. The
// launch's own manifest (~/.config/trustant/pi-runtime.json) names the app
// open in the UI, not this one: with it, trustant-react-mcp refuses to start
// here, and crashes when that other workbench was removed.
func writeProxyRuntimeManifest(app, projectDir, cfg string, servers []string) (string, error) {
	workspace, err := filepath.EvalSymlinks(projectDir)
	if err != nil {
		return "", err
	}
	path := filepath.Join(filepath.Dir(cfg), "mcp-runtime.json")
	manifest := trustantPiRuntimeManifest{
		Version: trustantPiRuntimeManifestVersion,
		Workbenches: []trustantPiRuntimeWorkbench{{
			App: app, Workspace: workspace, RequiredMCPServers: servers, MCPConfig: cfg,
		}},
	}
	if err := writeJSONAtomic(path, manifest, 0600); err != nil {
		return "", err
	}
	return path, nil
}

// devServerURL reports an MCP server served by the app's own dev server
// (Agentic React at Vite's port), which never runs for the MCP entry point.
func devServerURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return u.Port() == "5173" && (host == "localhost" || host == "127.0.0.1" || host == "::1")
}

// mcpProxyProtocolVersion is the protocol the proxy speaks to the app's
// servers: the latest one before server/discover.
const mcpProxyProtocolVersion = "2025-11-25"

var proxyToolNameUnsafe = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// proxyToolName is <server>__<tool>, restricted to the characters and length
// MCP clients accept for tool names.
func proxyToolName(server, tool string) string {
	name := proxyToolNameUnsafe.ReplaceAllString(server, "_") + "__" + proxyToolNameUnsafe.ReplaceAllString(tool, "_")
	if len(name) > 64 {
		name = name[:64]
	}
	return name
}

func (m *mcpProxyManager) startOne(app, projectDir, name string, entry mcpServerEntry) {
	ctx, cancel := context.WithTimeout(context.Background(), mcpProxyConnectTimeout)
	defer cancel()

	var transport mcp.Transport
	var cmd *exec.Cmd
	switch entry.Type {
	case "http", "streamable-http", "remote":
		if entry.URL == "" {
			m.fail(name, "error: no url")
			return
		}
		transport = &mcp.StreamableClientTransport{Endpoint: entry.URL}
	default:
		if entry.Command == "" {
			m.fail(name, "error: no command")
			return
		}
		cmd = exec.Command(entry.Command, entry.Args...)
		cmd.Dir = projectDir
		cmd.Env = os.Environ()
		for _, k := range sortedKeys(entry.Env) {
			cmd.Env = append(cmd.Env, k+"="+entry.Env[k])
		}
		m.mu.Lock()
		runtime := m.runtime
		m.mu.Unlock()
		if _, ok := entry.Env["TRUSTANT_RUNTIME_CONFIG"]; ok && runtime != "" {
			cmd.Env = append(cmd.Env, "TRUSTANT_RUNTIME_CONFIG="+runtime) // the last one wins
		}
		cmd.Stderr = &proxyStderr{server: name}
		prepareProxyCommand(cmd)
		transport = &mcp.CommandTransport{Command: cmd, TerminateDuration: 3 * time.Second}
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "trustant-proxy", Version: appVersion}, nil)
	// The classic initialize handshake: with the SDK's default (2026-07-28)
	// it first probes with server/discover, which the app's servers (Python
	// MCP SDK, pydantic) reject with a long validation error on stderr before
	// falling back to initialize anyway.
	session, err := client.Connect(ctx, transport, &mcp.ClientSessionOptions{ProtocolVersion: mcpProxyProtocolVersion})
	if err != nil {
		killProxyProcessGroup(cmd)
		m.fail(name, "error: "+err.Error())
		return
	}
	p := &proxiedMCPServer{session: session, cmd: cmd}
	var tools []*mcp.Tool
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			p.close()
			m.fail(name, "error listing tools: "+err.Error())
			return
		}
		tools = append(tools, tool)
	}
	// Cache before registering: stopAll stubs exactly what the cache holds.
	m.saveCache(name, tools)
	for _, tool := range tools {
		p.tools = append(p.tools, m.registerProxyTool(name, session, tool))
	}

	m.mu.Lock()
	// The app may have changed while this server was booting.
	if m.app != app {
		m.mu.Unlock()
		p.close()
		m.installStubs(map[string][]cachedMCPTool{name: m.loadCache()[name]})
		return
	}
	if m.servers == nil {
		m.servers = map[string]*proxiedMCPServer{}
	}
	m.servers[name] = p
	delete(m.failed, name)
	m.mu.Unlock()
	m.setStatus(name, fmt.Sprintf("ok (%d tools)", len(p.tools)))

	// A server that exits or drops its session must not stay listed as ok:
	// its tools go back to stubs and maybeSync starts it again.
	go func() {
		session.Wait()
		m.mu.Lock()
		if m.servers[name] != p { // stopped on purpose (stopAll)
			m.mu.Unlock()
			return
		}
		delete(m.servers, name)
		m.mu.Unlock()
		p.close()
		m.fail(name, "down: the server stopped")
		m.installStubs(map[string][]cachedMCPTool{name: m.loadCache()[name]})
	}()
}

func (m *mcpProxyManager) registerProxyTool(server string, session *mcp.ClientSession, tool *mcp.Tool) string {
	name := proxyToolName(server, tool.Name)
	schema := tool.InputSchema
	if schema == nil {
		schema = map[string]any{"type": "object"}
	}
	desc := "[" + server + "] " + tool.Description
	original := tool.Name
	m.addTool(&mcp.Tool{Name: name, Title: tool.Title, Description: desc, InputSchema: schema, Annotations: tool.Annotations},
		func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return forwardMCPCall(ctx, session, name, original, req), nil
		})
	return name
}

// forwardMCPCall calls the tool original of a proxied server, listed as name.
func forwardMCPCall(ctx context.Context, session *mcp.ClientSession, name, original string, req *mcp.CallToolRequest) *mcp.CallToolResult {
	var args any
	if req.Params != nil && len(req.Params.Arguments) > 0 {
		args = req.Params.Arguments
	}
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: original, Arguments: args})
	if err != nil {
		return mcpError("%s: %s", name, err)
	}
	return res
}

// proxyStderr forwards a proxied server's stderr to the Trustant log, line
// prefixed, so a crashing server is diagnosable.
type proxyStderr struct {
	server string
	buf    []byte
}

func (p *proxyStderr) Write(b []byte) (int, error) {
	p.buf = append(p.buf, b...)
	for {
		i := strings.IndexByte(string(p.buf), '\n')
		if i < 0 {
			break
		}
		log.Printf("[mcp proxy %s] %s", p.server, string(p.buf[:i]))
		p.buf = p.buf[i+1:]
	}
	return len(b), nil
}
