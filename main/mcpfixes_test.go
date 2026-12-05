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

package main

// Tests for the fixes of spec/22-mcpserver.md found reviewing #266 (issue
// #268 §5): undeploy, package deletion, proxy restart, staleness, app_fetch
// containment, secret files, and no deploy under a running publish.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestDeletingAPackageUndeploysItsActions(t *testing.T) {
	_, dir := mcpTestEnv(t)
	opsLog, _ := fakeOps(t, "")
	putFile(t, filepath.Join(dir, ".env"), "OPS_APIHOST=http://miniops.me\n")
	cs := connectTestMCP(t)

	callText(t, cs, "files_write", map[string]any{"path": "packages/hello/world.py", "content": "x"})
	callText(t, cs, "files_write", map[string]any{"path": "packages/hello/other.js", "content": "x"})
	callText(t, cs, "files_write", map[string]any{"path": "packages/keep/me.py", "content": "x"})

	out, isErr := callText(t, cs, "files_delete", map[string]any{"path": "packages/hello", "recursive": true})
	if isErr || !strings.Contains(out, "Undeployed hello/other") || !strings.Contains(out, "Undeployed hello/world") {
		t.Fatalf("files_delete: %s", out)
	}
	got := opsLog()
	// ops action delete, never ops ide undeploy: that one empties the web bucket.
	want := []string{"action delete hello/other AUTH_CHECK=mcpapp:key", "action delete hello/world AUTH_CHECK=mcpapp:key"}
	if len(got) != 5 || got[3] != want[0] || got[4] != want[1] {
		t.Fatalf("ops calls %q", got)
	}
	for _, line := range got {
		if strings.Contains(line, "undeploy") {
			t.Fatalf("ops ide undeploy must not be used: %q", line)
		}
	}
	if recs := loadDeployRecords(dir); len(recs) != 1 || recs["keep/me"].Deployed.IsZero() {
		t.Fatalf("records after the delete: %v", recs)
	}
}

func TestStalenessIgnoresFunctions(t *testing.T) {
	root := t.TempDir()
	putFile(t, filepath.Join(root, "src", "main.tsx"), "x")
	putFile(t, filepath.Join(root, "src", "packages", "ui.ts"), "x") // not the functions folder
	before := newestSource(root)
	future := time.Now().Add(time.Hour)
	fn := filepath.Join(root, "packages", "hello", "world.py")
	putFile(t, fn, "x")
	os.Chtimes(fn, future, future)
	os.Chtimes(filepath.Dir(fn), future, future)
	os.Chtimes(filepath.Join(root, "packages"), future, future)
	if got := newestSource(root); !got.Equal(before) {
		t.Fatalf("a function changed the frontend's newest source: %v -> %v", before, got)
	}
	nested := filepath.Join(root, "src", "packages", "ui.ts")
	os.Chtimes(nested, future, future)
	if got := newestSource(root); !got.Equal(future) {
		t.Fatalf("src/packages is frontend source: %v", got)
	}
}

func TestAppFetchStaysUnderAPIMy(t *testing.T) {
	_, dir := mcpTestEnv(t)
	// A host that must never be contacted for an escaping path.
	putFile(t, filepath.Join(dir, ".env"), "OPS_HOST=http://127.0.0.1:1\n")
	for _, p := range []string{"/api/my/../../secret", "/api/my/%2e%2e/x", "/api/my/..%2f..%2fx", "/api/my/a/../../x", "/api/mystery"} {
		out, err := appFetch(context.Background(), mcpFetchArgs{Path: p})
		if err != nil || out["status"] != 404 {
			t.Errorf("%s: %v %v, want a 404 without a request", p, out["status"], err)
		}
	}
	// A path that stays inside is sent (and fails to connect here).
	if _, err := appFetch(context.Background(), mcpFetchArgs{Path: "/api/my/a/../hello/world?x=1"}); err == nil || !strings.Contains(err.Error(), "not answering") {
		t.Errorf("a path inside /api/my must be forwarded: %v", err)
	}
}

func TestSecretFilesAreNotReadable(t *testing.T) {
	_, dir := mcpTestEnv(t)
	putFile(t, filepath.Join(dir, ".env"), "OPS_PASSWORD=devsecret\n")
	putFile(t, filepath.Join(dir, ".env.production"), "OPS_PASSWORD=prodsecret\n")
	putFile(t, filepath.Join(dir, ".env.dist"), "OPS_PASSWORD=\n")
	cs := connectTestMCP(t)

	for _, p := range []string{".env", ".env.production", "./.env", "src/../.env.production"} {
		out, isErr := callText(t, cs, "files_read", map[string]any{"path": p})
		if !isErr || strings.Contains(out, "secret") {
			t.Errorf("files_read %s: %q %v", p, out, isErr)
		}
	}
	if out, isErr := callText(t, cs, "files_read", map[string]any{"path": ".env.dist"}); isErr || !strings.Contains(out, "OPS_PASSWORD") {
		t.Errorf(".env.dist must stay readable: %q", out)
	}
	out, _ := callText(t, cs, "files_search", map[string]any{"pattern": "OPS_PASSWORD"})
	if strings.Contains(out, "secret") || !strings.Contains(out, ".env.dist") {
		t.Errorf("files_search: %s", out)
	}
	if out, _ := callText(t, cs, "files_list", map[string]any{}); !strings.Contains(out, ".env.production") {
		t.Errorf("the secret files are still listed: %s", out)
	}
}

func TestNoDeployOrSwitchWhilePublishing(t *testing.T) {
	_, dir := mcpTestEnv(t)
	opsLog, logins := fakeOps(t, "")
	putFile(t, filepath.Join(dir, ".env"), "OPS_APIHOST=http://miniops.me\n")
	os.MkdirAll(filepath.Join(WorkspaceDir, "workspace", "otherapp"), 0755)
	saved := mcpPublish
	mcpPublish = &mcpPublishJob{app: "mcpapp", kind: "publish", running: true}
	t.Cleanup(func() { mcpPublish = saved })
	cs := connectTestMCP(t)

	out, isErr := callText(t, cs, "files_write", map[string]any{"path": "packages/hello/world.py", "content": "x"})
	if !isErr || !strings.Contains(out, "publish of mcpapp is running") {
		t.Fatalf("files_write during a publish: %q %v", out, isErr)
	}
	if *logins != 0 || opsLog()[0] != "" {
		t.Fatalf("ops was used under a running publish: logins=%d %q", *logins, opsLog())
	}
	if _, err := os.Stat(filepath.Join(dir, "packages", "hello", "world.py")); err != nil {
		t.Fatal("the file is still written; only the deploy waits")
	}
	if out, isErr := callText(t, cs, "app_select", map[string]any{"name": "otherapp"}); !isErr || !strings.Contains(out, "is running") {
		t.Fatalf("app_select during a publish: %q %v", out, isErr)
	}
	if mcpApp() != "mcpapp" {
		t.Fatalf("current app changed to %s", mcpApp())
	}
}

func TestMCPProxyRestartsAStoppedServer(t *testing.T) {
	mcpTestEnv(t)
	cfg := filepath.Join(t.TempDir(), "mcp.json")
	exe, _ := os.Executable()
	data, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{
		"fake": map[string]any{"type": "stdio", "command": exe, "args": []string{"-test.run=^$"},
			"env": map[string]string{"TRUSTANT_FAKE_MCP_SERVER": "1"}},
	}})
	if err := os.WriteFile(cfg, data, 0600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	registered := map[string]mcp.ToolHandler{}
	cache := filepath.Join(t.TempDir(), "mcp-tools.json")
	m := &mcpProxyManager{
		cfgPath:   func(string) (string, error) { return cfg, nil },
		cachePath: func() (string, error) { return cache, nil },
		register:  func(tool *mcp.Tool, h mcp.ToolHandler) { mu.Lock(); registered[tool.Name] = h; mu.Unlock() },
		remove:    func(...string) {},
	}
	savedRetry := mcpProxyRetryInterval
	mcpProxyRetryInterval = time.Hour
	t.Cleanup(func() { mcpProxyRetryInterval = savedRetry })
	m.syncNow()
	t.Cleanup(m.stopAll)
	call := func() (string, bool) {
		mu.Lock()
		h := registered["fake__echo"]
		mu.Unlock()
		args, _ := json.Marshal(map[string]string{"text": "hi"})
		res, err := h(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "fake__echo", Arguments: args}})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(*mcp.TextContent).Text, res.IsError
	}
	if text, isErr := call(); isErr || text != "echo:hi:" {
		t.Fatalf("proxied call: %q %v", text, isErr)
	}

	// The server dies: it is reported down, and its tool is a stub again.
	m.mu.Lock()
	m.servers["fake"].cmd.Process.Kill()
	m.mu.Unlock()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.HasPrefix(m.statusSnapshot()["fake"], "down") {
		if time.Now().After(deadline) {
			t.Fatalf("a dead server is still %q", m.statusSnapshot()["fake"])
		}
		time.Sleep(20 * time.Millisecond)
	}
	if text, isErr := call(); !isErr || !strings.Contains(text, "down") {
		t.Fatalf("call of a dead server: %q %v", text, isErr)
	}

	// Not retried before the interval, then started again.
	m.maybeSync()
	m.syncs.Wait()
	if st := m.statusSnapshot()["fake"]; !strings.HasPrefix(st, "down") {
		t.Fatalf("retried too early: %q", st)
	}
	mcpProxyRetryInterval = 0
	m.maybeSync()
	m.syncs.Wait()
	if st := m.statusSnapshot()["fake"]; !strings.HasPrefix(st, "ok") {
		t.Fatalf("not restarted: %q", st)
	}
	if text, isErr := call(); isErr || text != "echo:hi:" {
		t.Fatalf("call after the restart: %q %v", text, isErr)
	}
}

// The launch's runtime manifest names the app open in the UI. A proxied
// server of the MCP app must get one that names its own workbench, and the
// Agentic React server of the dev server is not an error.
func TestMCPProxyRuntimeManifestIsTheAppsOwn(t *testing.T) {
	_, appDir := mcpTestEnv(t)
	cfg := filepath.Join(t.TempDir(), "mcp.json")
	exe, _ := os.Executable()
	data, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{
		"fake": map[string]any{"type": "stdio", "command": exe, "args": []string{"-test.run=^$"},
			"env": map[string]string{"TRUSTANT_FAKE_MCP_SERVER": "1", "TRUSTANT_RUNTIME_CONFIG": "/stale/pi-runtime.json"}},
		"agentireact": map[string]any{"type": "http", "url": "http://localhost:5173/mcp"},
	}})
	if err := os.WriteFile(cfg, data, 0600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	registered := map[string]mcp.ToolHandler{}
	cache := filepath.Join(t.TempDir(), "mcp-tools.json")
	m := &mcpProxyManager{
		cfgPath:   func(string) (string, error) { return cfg, nil },
		cachePath: func() (string, error) { return cache, nil },
		register:  func(tool *mcp.Tool, h mcp.ToolHandler) { mu.Lock(); registered[tool.Name] = h; mu.Unlock() },
		remove:    func(...string) {},
	}
	m.syncNow()
	t.Cleanup(m.stopAll)

	mu.Lock()
	h := registered["fake__runtime"]
	mu.Unlock()
	if h == nil {
		t.Fatalf("fake__runtime not registered: %v", m.statusSnapshot())
	}
	res, err := h(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "fake__runtime", Arguments: json.RawMessage(`{}`)}})
	if err != nil {
		t.Fatal(err)
	}
	path := res.Content[0].(*mcp.TextContent).Text
	if path != filepath.Join(filepath.Dir(cfg), "mcp-runtime.json") {
		t.Fatalf("the server got the manifest %q", path)
	}
	var manifest trustantPiRuntimeManifest
	raw, _ := os.ReadFile(path)
	real, _ := filepath.EvalSymlinks(appDir)
	if json.Unmarshal(raw, &manifest) != nil || manifest.Version != trustantPiRuntimeManifestVersion ||
		len(manifest.Workbenches) != 1 || manifest.Workbenches[0].Workspace != real || manifest.Workbenches[0].App != "mcpapp" {
		t.Fatalf("manifest: %s", raw)
	}
	if st, ok := m.statusSnapshot()["agentireact"]; ok {
		t.Fatalf("the dev server's MCP must be hidden, got status %q", st)
	}
	m.mu.Lock()
	_, retried := m.failed["agentireact"]
	m.mu.Unlock()
	if retried {
		t.Fatal("the dev server's MCP must not be retried")
	}
	for name := range registered {
		if strings.HasPrefix(name, "agentireact__") {
			t.Fatalf("%s registered", name)
		}
	}
}

// TestMCPProxyHidesViteServers: agentireact is served by the app's Vite dev
// server, which the MCP entry point never starts, so it is not proxied.
func TestMCPProxyHidesViteServers(t *testing.T) {
	for name, e := range map[string]mcpServerEntry{
		"agentireact": {Type: "remote", URL: "http://localhost:5173/mcp"},
		"other":       {Type: "http", URL: "http://127.0.0.1:5173/mcp"},
	} {
		if !viteOnly(name, e) {
			t.Errorf("%s must be hidden", name)
		}
	}
	for name, e := range map[string]mcpServerEntry{
		"postgres": {Command: "postgres-mcp"},
		"remote":   {Type: "http", URL: "http://localhost:9000/mcp"},
	} {
		if viteOnly(name, e) {
			t.Errorf("%s must be proxied", name)
		}
	}
}

// The proxy must not probe the app's servers with server/discover: the
// Python MCP servers log a validation error for it on every start.
func TestMCPProxyUsesTheInitializeHandshake(t *testing.T) {
	src, err := os.ReadFile("mcpproxy.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "ProtocolVersion: mcpProxyProtocolVersion") || mcpProxyProtocolVersion >= "2026-07-28" {
		t.Fatalf("the proxy must connect with a protocol version before server/discover, got %q", mcpProxyProtocolVersion)
	}
}
