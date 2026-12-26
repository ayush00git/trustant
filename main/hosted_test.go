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

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func hostedTestEnv(t *testing.T) *mcp.ClientSession {
	t.Helper()
	app, _ := mcpTestEnv(t)
	saved := hosted
	hosted = hostedConfig{Enabled: true, App: app, Password: "secret-pw", Token: testMCPToken,
		PublicURL: "https://" + app + ".try.example.com", Removal: time.Date(2030, 1, 2, 3, 4, 0, 0, time.UTC)}
	savedJob := mcpPublish
	mcpPublish = &mcpPublishJob{}
	t.Cleanup(func() { hosted, mcpPublish = saved, savedJob })
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := newTrustantMCPServer().Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close(); ss.Wait() })
	return cs
}

// fakeDeploy replaces ops with a script printing out.
func fakeDeploy(t *testing.T, out string) (opsLog func() []string) {
	t.Helper()
	log, _ := fakeOps(t, "")
	f, err := os.OpenFile(mcpOpsCommand, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString("cat <<'EOF'\n" + out + "\nEOF\n")
	return log
}

const goodDeploy = "ok: updated action hello/hi\nbuild process exited with code 0\n| ERRORS     : 0"

func TestHostedConfig(t *testing.T) {
	env := map[string]string{hostedEnv: "1", hostedAppEnv: "maria1", hostedPasswordEnv: "pw", hostedTokenEnv: testMCPToken,
		hostedURLEnv: "https://maria1.try.example.com/", hostedRemovalEnv: "2030-01-02T03:04:00Z"}
	get := func(k string) string { return env[k] }
	c, err := loadHostedConfig(get)
	if err != nil || !c.Enabled || c.PublicURL != "https://maria1.try.example.com" {
		t.Fatalf("%+v %v", c, err)
	}
	for k := range env {
		if k == hostedEnv {
			continue
		}
		v := env[k]
		env[k] = ""
		if _, err := loadHostedConfig(get); err == nil {
			t.Errorf("a missing %s must be fatal, not a normal server", k)
		}
		env[k] = v
	}
	env[hostedEnv] = ""
	if c, err := loadHostedConfig(get); err != nil || c.Enabled {
		t.Fatalf("not hosted: %+v %v", c, err)
	}
}

func TestHostedServesOnlyMCP(t *testing.T) {
	hostedTestEnv(t)
	h := hostedHandler()
	for path, want := range map[string]int{"/": 404, "/applist.html": 404, "/api/repo": 404, "/api/terminal/x": 404, "/api/v1/token": 404,
		"/api/configuration": 404, "/api/publish/remote": 404, "/mcp": 401, "/api/v1/init": 401, "/healthz": 204} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://pod:8910"+path, nil))
		if rec.Code != want {
			t.Errorf("%s: %d, want %d", path, rec.Code, want)
		}
	}
}

func TestHostedTools(t *testing.T) {
	cs := hostedTestEnv(t)
	tools := map[string]bool{}
	for tool, err := range cs.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		tools[tool.Name] = true
	}
	for _, name := range []string{"apps_list", "apps_catalog", "app_select", "app_create", "app_delete", "app_push",
		"license_set", "publish_provision", "publish_run", "publish_state", "publish_progress"} {
		if tools[name] {
			t.Errorf("%s must not be registered in hosted mode", name)
		}
	}
	for _, name := range []string{"app_status", "app_save", "app_show", "app_fetch", "app_publish", "publish_status",
		"files_write", "files_read", "action_deploy", "db_postgres", "bucket_web",
		"app_env", "app_api", "app_code", "view_page"} {
		if !tools[name] {
			t.Errorf("%s is missing in hosted mode", name)
		}
	}
	text := cs.InitializeResult().Instructions
	if strings.Contains(text, "apps_list") || strings.Contains(text, "license") || strings.Contains(text, "PUBLISH") || !strings.Contains(text, "2 January 2030 at 03:04 UTC") {
		t.Errorf("hosted instructions:\n%s", text)
	}
	if out, bad := callText(t, cs, "app_status", nil); bad || !strings.Contains(out, "https://mcpapp.try.example.com") || !strings.Contains(out, "2 January 2030") {
		t.Errorf("app_status: %s", out)
	}
}

// The workbench view has no PUBLISH tab: app_publish publishes by itself.
func TestHostedWorkbenchView(t *testing.T) {
	cs := hostedTestEnv(t)
	ctx := context.Background()
	for tool, err := range cs.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		if tool.Name == "app_publish" && tool.Meta["ui"] != nil {
			t.Errorf("app_publish must open no view: %v", tool.Meta)
		}
	}
	for r, err := range cs.Resources(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(r.URI, "ui://") && r.URI != mcpWorkbenchURI {
			t.Errorf("unexpected view %s", r.URI)
		}
	}
	res, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: mcpWorkbenchURI})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Contents[0].Text, `window.TRUSTANT_HIDDEN_TABS = ["publish"];`) {
		t.Error("the hosted view must hide the PUBLISH tab")
	}
	if out, bad := callText(t, cs, "view_page", map[string]any{"id": "publish"}); !bad || !strings.Contains(out, "unknown view") {
		t.Errorf("view_page publish: %v %.200s", bad, out)
	}
	for _, id := range []string{"env", "api", "code", "postgres", "redis", "milvus", "web", "data"} {
		if out, bad := callText(t, cs, "view_page", map[string]any{"id": id}); bad || !strings.Contains(out, "window.TV") {
			t.Errorf("view_page %s: %.200s", id, out)
		}
	}
}

func TestHostedPublishReturnsURL(t *testing.T) {
	cs := hostedTestEnv(t)
	opsLog := fakeDeploy(t, goodDeploy)
	out, bad := callText(t, cs, "app_publish", nil)
	if bad || !strings.Contains(out, `"url": "https://mcpapp.try.example.com"`) || !strings.Contains(out, `"state": "done"`) {
		t.Fatalf("app_publish: %v %s", bad, out)
	}
	if l := opsLog(); len(l) != 1 || l[0] != "ide deploy AUTH_CHECK=mcpapp:key" {
		t.Fatalf("ops calls: %q", l)
	}
	if out, _ := callText(t, cs, "publish_status", nil); !strings.Contains(out, `"url": "https://mcpapp.try.example.com"`) {
		t.Fatalf("publish_status: %s", out)
	}
}

func TestHostedPublishFailures(t *testing.T) {
	for name, output := range map[string]string{
		"frontend build": "error TS1005\nbuild process exited with code 2\n| ERRORS     : 0",
		"upload":         "build process exited with code 0\n| ERRORS     : 3",
		"no build":       "nothing",
		"function":       goodDeploy + "\n❌ deploy error",
	} {
		t.Run(name, func(t *testing.T) {
			cs := hostedTestEnv(t)
			fakeDeploy(t, output)
			out, bad := callText(t, cs, "app_publish", nil)
			if !bad || !strings.Contains(out, "failed") || strings.Contains(out, `"url"`) {
				t.Fatalf("app_publish: %v %s", bad, out)
			}
		})
	}
}

func TestHostedSlowPublishAnswersRunning(t *testing.T) {
	cs := hostedTestEnv(t)
	savedWait := hostedToolWait
	hostedToolWait = 50 * time.Millisecond
	defer func() { hostedToolWait = savedWait }()
	release := make(chan struct{})
	done := make(chan struct{})
	mcpPublish.start(hosted.App, "publish", func(context.Context, *apiHooks) (*mcpAPIResult, error) {
		defer close(done)
		<-release
		return &mcpAPIResult{Status: 200, Body: []byte(`{}`)}, nil
	})
	out, bad := callText(t, cs, "app_publish", nil) // joins the running one
	if bad || !strings.Contains(out, `"state": "running"`) || strings.Contains(out, `"url"`) {
		t.Fatalf("app_publish: %v %s", bad, out)
	}
	close(release)
	<-done
	waitPublish(context.Background(), time.After(5*time.Second))
	if out, _ := callText(t, cs, "publish_status", nil); !strings.Contains(out, `"url"`) {
		t.Fatalf("publish_status: %s", out)
	}
}

func TestHostedCreatesItsApp(t *testing.T) {
	hostedTestEnv(t)
	hosted.App = "maria1"
	mcpCurrent = &mcpCurrentApp{}
	src := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "."}, {"-c", "user.name=t", "-c", "user.email=t@e", "commit", "-q", "--allow-empty", "-m", "x"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = src
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %s", out)
		}
	}
	saved := hostedStarterURL
	hostedStarterURL = src
	defer func() { hostedStarterURL = saved }()
	app, err := ensureMCPCurrentApp(context.Background(), func(string, string) {}, func() bool { return true })
	if err != nil || app != "maria1" || !mcpAppExists("maria1") || mcpApp() != "maria1" {
		t.Fatalf("%q %v", app, err)
	}
	if err := storeHostedPassword(); err != nil {
		t.Fatal(err)
	}
	if cfg, _ := loadWorkspaceConfig(); cfg.Apps["maria1"].Password != "secret-pw" {
		t.Fatal("the gateway's password must be the app's")
	}
	if err := ensureAppAccount("maria1", filepath.Join(WorkbenchDir, "maria1"), &trustantConfig{}); err != nil {
		t.Fatalf("no kubeconfig needed: %v", err)
	}
}

// Codex keeps the tool list it reads when it connects, right after sign-up: a
// new pod, with no tool cache and its init still running, must list them all.
// A call made that early waits for the server and is forwarded.
func TestHostedFreshPodListsAndServesAllTools(t *testing.T) {
	hostedTestEnv(t)
	mcpInit.state, mcpInit.running = mcpInitState{State: "initializing"}, true
	cfg, _ := mcpProxies.cfgPath("")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The fake server answers as the app's "openserverless" one.
	data, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{
		"openserverless": map[string]any{"type": "stdio", "command": exe, "args": []string{"-test.run=^$"},
			"env": map[string]string{"TRUSTANT_FAKE_MCP_SERVER": "1"}},
		"redis": map[string]any{"type": "stdio", "command": "/nonexistent/mcp-server"},
	}})
	if err := os.WriteFile(cfg, data, 0600); err != nil {
		t.Fatal(err)
	}
	saved := mcpProxies
	mcpProxies = &mcpProxyManager{cfgPath: saved.cfgPath, cachePath: saved.cachePath}
	t.Cleanup(func() {
		mcpProxies.syncs.Wait()
		mcpProxies.stopAll()
		for server, tools := range mcpProxies.loadCache() { // the server is shared by the tests
			for _, tool := range tools {
				mcpProxies.removeTools(proxyToolName(server, tool.Name))
			}
		}
		mcpProxies = saved
	})

	srv := httptest.NewServer(hostedHandler())
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "codex", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerTransport{testMCPToken}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed := map[string]bool{}
	for tool, err := range cs.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		listed[tool.Name] = true
	}
	for _, name := range []string{"app_status", "openserverless__action_new", "openserverless__action_add_postgresql",
		"postgres__execute_sql", "redis__get", "s3__s3_list_objects", "milvus__milvus_query"} {
		if !listed[name] {
			t.Errorf("%s is not listed before init ends", name)
		}
	}

	type answer struct {
		text string
		bad  bool
	}
	early := make(chan answer, 1)
	go func() {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "openserverless__action_new", Arguments: map[string]any{}})
		if err != nil {
			early <- answer{err.Error(), true}
			return
		}
		early <- answer{mcpResultText(res), res.IsError}
	}()
	select {
	case a := <-early:
		t.Fatalf("the call did not wait for init: %+v", a)
	case <-time.After(300 * time.Millisecond):
	}
	mcpInit.mu.Lock()
	mcpInit.running = false
	mcpInit.setLocked(mcpInitState{State: "ready"})
	mcpInit.mu.Unlock()
	// The fake server has no action_new: its own "unknown tool" shows that the
	// call reached it, under its original name.
	if a := <-early; !a.bad || !strings.Contains(a.text, "unknown tool") || !strings.Contains(a.text, "action_new") {
		t.Errorf("early call was not forwarded: %+v", a)
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "redis__get", Arguments: map[string]any{"key": "x"}})
	if err != nil || !res.IsError || !strings.Contains(mcpResultText(res), "not available") {
		t.Errorf("a server that failed must be an error: %+v %v", res, err)
	}
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "s3__s3_list_objects", Arguments: map[string]any{"bucket": "x"}})
	if err != nil || !res.IsError || !strings.Contains(mcpResultText(res), "has no s3") {
		t.Errorf("a server the app does not have: %+v %v", res, err)
	}
}

// mcptools.json must not fall behind the tools of the openserverless server.
func TestEmbeddedMCPToolsAreCurrent(t *testing.T) {
	var all map[string][]cachedMCPTool
	if err := json.Unmarshal(embeddedMCPTools, &all); err != nil {
		t.Fatal(err)
	}
	spec, err := os.ReadFile("mcp/spec.md")
	if err != nil {
		t.Skip("the mcp submodule is not checked out")
	}
	names := map[string]bool{}
	for _, tool := range all["openserverless"] {
		names[strings.ReplaceAll(tool.Name, "-", "_")] = true
	}
	for _, m := range regexp.MustCompile(`(?m)^# tool (\S+)`).FindAllStringSubmatch(string(spec), -1) {
		if !names[strings.ReplaceAll(m[1], "-", "_")] {
			t.Errorf("mcptools.json lacks %s: refresh it (spec/22-mcpserver.md)", m[1])
		}
	}
}

// The user edits the app's variables in the ENV tab: a save reaches the .env
// the functions are deployed with, redeploys them and keeps the password.
func TestHostedEnvSave(t *testing.T) {
	cs := hostedTestEnv(t)
	if err := storeHostedPassword(); err != nil {
		t.Fatal(err)
	}
	fn := filepath.Join(WorkbenchDir, hosted.App, "packages", "hello", "hi.py")
	if err := os.MkdirAll(filepath.Dir(fn), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fn, []byte("def main(args):\n  return {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	opsLog := fakeDeploy(t, goodDeploy)
	out, bad := callText(t, cs, "env_save", map[string]any{"vars": []map[string]any{{"name": "GREETING", "dev_value": "ciao"}}})
	if bad || !strings.Contains(out, "1 functions redeployed") {
		t.Fatalf("env_save: %s", out)
	}
	if log := strings.Join(opsLog(), "\n"); !strings.Contains(log, "ide deploy --packages") {
		t.Errorf("no redeploy: %s", log)
	}
	env := parseEnvFile(filepath.Join(WorkbenchDir, hosted.App, ".env"))
	if env["GREETING"] != "ciao" || env["OPS_PASSWORD"] != hosted.Password {
		t.Errorf(".env after the save: GREETING=%q, password kept: %v", env["GREETING"], env["OPS_PASSWORD"] == hosted.Password)
	}
}
