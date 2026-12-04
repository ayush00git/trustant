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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// noCurrentApp makes the test env start without a current app.
func noCurrentApp(t *testing.T) {
	t.Helper()
	os.RemoveAll(filepath.Join(WorkspaceDir, "workspace", mcpDefaultApp))
	mcpCurrent = &mcpCurrentApp{}
	mcpInit = newMCPInitializer()
}

// fakeRepoAPI serves GET/POST /api/repo from the workspace dir: a POST makes
// the bare repo directory and answers missingEnv.
func fakeRepoAPI(t *testing.T, missingEnv []string) *[]map[string]any {
	t.Helper()
	var mu sync.Mutex
	posts := &[]map[string]any{}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/repo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			*posts = append(*posts, body)
			mu.Unlock()
			os.MkdirAll(filepath.Join(WorkspaceDir, "workspace", body["name"].(string)), 0755)
			json.NewEncoder(w).Encode(map[string]any{"missing_env": missingEnv})
			return
		}
		apps := []Application{}
		entries, _ := os.ReadDir(filepath.Join(WorkspaceDir, "workspace"))
		for _, e := range entries {
			apps = append(apps, Application{Name: e.Name(), Repo: "org/" + e.Name()})
		}
		json.NewEncoder(w).Encode(apps)
	})
	saved := mcpAPIHandler
	mcpAPIHandler = mux
	t.Cleanup(func() { mcpAPIHandler = saved })
	return posts
}

func fakeCatalog(t *testing.T) {
	t.Helper()
	saved := mcpLoadCatalog
	mcpLoadCatalog = func() ([]starter, map[string][]application, string) {
		return []starter{
				{Name: "React", Repo: "trustable-ai/trureact", Templates: "trustable-ai/trureact-templates"},
				{Name: "Python", Repo: "trustable-ai/trupy", Templates: "trustable-ai/templates"},
			}, map[string][]application{
				"Chat": {{Name: "chatbot", Title: "Chat Bot", Repo: "acme/chatbot"}},
			}, ""
	}
	t.Cleanup(func() { mcpLoadCatalog = saved })
}

func waitInit(t *testing.T, state string) mcpInitState {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; {
		s := mcpInit.snapshot()
		if s.State == state {
			return s
		}
		if time.Now().After(end) {
			t.Fatalf("init never reached %s: %+v", state, s)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// With no current app and no mcpapp, the first tool call creates mcpapp from
// the default starter, makes it current and waits for its init: there is
// always an app, so its MCP servers run.
func TestMCPNoCurrentAppCreatesMCPApp(t *testing.T) {
	mcpTestEnv(t)
	noCurrentApp(t)
	posts := fakeRepoAPI(t, nil)
	fakeCatalog(t)
	var ran []string
	var mu sync.Mutex
	initSeams(t, func(_ context.Context, app string, _ func(string)) error {
		mu.Lock()
		ran = append(ran, app)
		mu.Unlock()
		return nil
	})
	cs := connectTestMCP(t)
	if out, isErr := callText(t, cs, "files_list", nil); isErr {
		t.Fatalf("files_list: %s", out)
	}
	if len(*posts) != 1 || (*posts)[0]["name"] != mcpDefaultApp || (*posts)[0]["repo"] != "trustable-ai/trureact" ||
		(*posts)[0]["templates"] != "trustable-ai/trureact-templates" {
		t.Fatalf("POST /api/repo: %v", *posts)
	}
	if got := mcpApp(); got != mcpDefaultApp {
		t.Fatalf("current app %q", got)
	}
	if cfg, _ := loadWorkspaceConfig(); cfg.MCP == nil || cfg.MCP.CurrentApp != mcpDefaultApp {
		t.Fatalf("not persisted: %+v", cfg.MCP)
	}
	mu.Lock()
	if len(ran) != 1 || ran[0] != mcpDefaultApp {
		t.Fatalf("init steps ran for %v", ran)
	}
	mu.Unlock()
	if s := mcpInit.snapshot(); s.State != "ready" || s.App != mcpDefaultApp {
		t.Fatalf("%+v", s)
	}
	// Created once: the next init only checks it.
	mcpInit = newMCPInitializer()
	mcpInit.ready(context.Background())
	if len(*posts) != 1 {
		t.Fatalf("created again: %v", *posts)
	}
}

// An existing mcpapp is selected, not created again.
func TestMCPNoCurrentAppSelectsExistingMCPApp(t *testing.T) {
	mcpTestEnv(t)
	noCurrentApp(t)
	os.MkdirAll(filepath.Join(WorkspaceDir, "workspace", mcpDefaultApp), 0755)
	posts := fakeRepoAPI(t, nil)
	initSeams(t, func(context.Context, string, func(string)) error { return nil })
	if err := mcpInit.ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(*posts) != 0 || mcpApp() != mcpDefaultApp {
		t.Fatalf("posts %v current %q", *posts, mcpApp())
	}
}

// A current app deleted in the UI falls back to mcpapp.
func TestMCPDeletedCurrentAppFallsBack(t *testing.T) {
	mcpTestEnv(t)
	fakeRepoAPI(t, nil)
	fakeCatalog(t)
	initSeams(t, func(context.Context, string, func(string)) error { return nil })
	os.MkdirAll(filepath.Join(WorkspaceDir, "workspace", "otherapp"), 0755)
	if err := selectMCPApp("otherapp"); err != nil {
		t.Fatal(err)
	}
	waitInit(t, "ready")
	os.RemoveAll(filepath.Join(WorkspaceDir, "workspace", "otherapp"))
	mcpInit = newMCPInitializer()
	if err := mcpInit.ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := mcpApp(); got != mcpDefaultApp {
		t.Fatalf("current app %q, want the fallback", got)
	}
}

// A failed creation is the tool error, and the next call tries again.
func TestMCPCreateFailureIsRetried(t *testing.T) {
	mcpTestEnv(t)
	noCurrentApp(t)
	fakeCatalog(t)
	initSeams(t, func(context.Context, string, func(string)) error { return nil })
	fail := true
	mux := http.NewServeMux()
	mux.HandleFunc("/api/repo", func(w http.ResponseWriter, r *http.Request) {
		if fail {
			http.Error(w, "cannot clone trustable-ai/trureact", http.StatusBadGateway)
			return
		}
		os.MkdirAll(filepath.Join(WorkspaceDir, "workspace", mcpDefaultApp), 0755)
		w.Write([]byte("{}"))
	})
	saved := mcpAPIHandler
	mcpAPIHandler = mux
	t.Cleanup(func() { mcpAPIHandler = saved })
	cs := connectTestMCP(t)
	if out, isErr := callText(t, cs, "files_list", nil); !isErr || !strings.Contains(out, "cannot create mcpapp") {
		t.Fatalf("files_list: %q %v", out, isErr)
	}
	fail = false
	if out, isErr := callText(t, cs, "files_list", nil); isErr {
		t.Fatalf("the next call must retry: %s", out)
	}
	if mcpApp() != mcpDefaultApp {
		t.Fatalf("current %q", mcpApp())
	}
}

func TestMCPCurrentAppMigrationAndPersistence(t *testing.T) {
	mcpTestEnv(t)
	mcpCurrent = &mcpCurrentApp{}
	if got := mcpApp(); got != mcpDefaultApp {
		t.Fatalf("an existing mcpapp is the current app by default, got %q", got)
	}
	initSeams(t, func(context.Context, string, func(string)) error { return nil })
	os.MkdirAll(filepath.Join(WorkspaceDir, "workspace", "otherapp"), 0755)
	if err := selectMCPApp("missing1"); err == nil {
		t.Fatal("selecting a missing app must fail")
	}
	if err := selectMCPApp("otherapp"); err != nil {
		t.Fatal(err)
	}
	waitInit(t, "ready") // no init goroutine outlives the test
	cfg, _ := loadWorkspaceConfig()
	if cfg.MCP == nil || cfg.MCP.CurrentApp != "otherapp" {
		t.Fatalf("not persisted: %+v", cfg.MCP)
	}
	mcpCurrent = &mcpCurrentApp{} // a restart reads it back
	if got := mcpApp(); got != "otherapp" {
		t.Fatalf("after restart: %q", got)
	}
}

func TestMCPSelectSwitchesInit(t *testing.T) {
	mcpTestEnv(t)
	var mu sync.Mutex
	var ran []string
	initSeams(t, func(_ context.Context, app string, _ func(string)) error {
		mu.Lock()
		ran = append(ran, app)
		mu.Unlock()
		return nil
	})
	if s := mcpInit.snapshot(); s.State != "ready" || s.App != mcpDefaultApp {
		t.Fatalf("%+v", s)
	}
	os.MkdirAll(filepath.Join(WorkspaceDir, "workspace", "secondapp"), 0755)
	if err := selectMCPApp("secondapp"); err != nil {
		t.Fatal(err)
	}
	if s := waitInit(t, "ready"); s.App != "secondapp" {
		t.Fatalf("%+v", s)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ran) != 1 || ran[0] != "secondapp" {
		t.Fatalf("init ran for %v", ran)
	}
	if mcpAppRoot() != filepath.Join(WorkbenchDir, "secondapp") {
		t.Fatalf("root %s", mcpAppRoot())
	}
}

func TestMCPCreateBody(t *testing.T) {
	fakeCatalog(t)
	cases := []struct {
		starter, template, repo, templates, err string
	}{
		{"", "", "trustable-ai/trureact", "trustable-ai/trureact-templates", ""},
		{"python", "", "trustable-ai/trupy", "trustable-ai/templates", ""},
		{"trustable-ai/trupy", "", "trustable-ai/trupy", "trustable-ai/templates", ""},
		{"", "Chat Bot", "acme/chatbot", "", ""},
		{"", "acme/chatbot", "acme/chatbot", "", ""},
		{"nope", "", "", "", "no starter"},
		{"", "nope", "", "", "no template"},
		{"python", "chatbot", "", "", "not both"},
	}
	for _, c := range cases {
		body, err := mcpCreateBody("someapp", c.starter, c.template)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%+v: want error %q, got %v", c, c.err, err)
			}
			continue
		}
		if err != nil || body["repo"] != c.repo {
			t.Errorf("%+v: %v %v", c, body, err)
		}
		if got, _ := body["templates"].(string); got != c.templates {
			t.Errorf("%+v: templates %q", c, got)
		}
	}
}

func TestMCPAppCreateMakesItCurrent(t *testing.T) {
	mcpTestEnv(t)
	noCurrentApp(t)
	fakeCatalog(t)
	posts := fakeRepoAPI(t, []string{"API_KEY"})
	initSeams(t, func(context.Context, string, func(string)) error { return nil })
	cs := connectTestMCP(t)
	if out, isErr := callText(t, cs, "app_create", map[string]any{"name": "bad"}); !isErr || !strings.Contains(out, "6-20") {
		t.Fatalf("invalid name: %s", out)
	}
	out, isErr := callText(t, cs, "app_create", map[string]any{"name": "todoapp", "template": "chatbot"})
	if isErr || !strings.Contains(out, "API_KEY") || !strings.Contains(out, `"current": "todoapp"`) {
		t.Fatalf("app_create: %s", out)
	}
	if len(*posts) != 1 || (*posts)[0]["repo"] != "acme/chatbot" || (*posts)[0]["templates"] != nil {
		t.Fatalf("POST /api/repo: %v", *posts)
	}
	if mcpApp() != "todoapp" {
		t.Fatalf("current %q", mcpApp())
	}
	waitInit(t, "ready")
	if out, isErr := callText(t, cs, "app_create", map[string]any{"name": "todoapp"}); !isErr || !strings.Contains(out, "already exists") {
		t.Fatalf("duplicate: %s", out)
	}
	out, _ = callText(t, cs, "apps_list", nil)
	var list struct {
		Apps    []mcpAppEntry `json:"apps"`
		Current string        `json:"current"`
	}
	json.Unmarshal([]byte(out), &list)
	if list.Current != "todoapp" || len(list.Apps) != 1 || !list.Apps[0].Current {
		t.Fatalf("apps_list: %s", out)
	}
}

func TestMCPViewsAreServed(t *testing.T) {
	mcpTestEnv(t)
	cs := connectTestMCP(t)
	for _, uri := range []string{mcpAppsURI, mcpPublishURI} {
		res, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: uri})
		if err != nil {
			t.Fatalf("%s: %s", uri, err)
		}
		c := res.Contents[0]
		if c.MIMEType != mcpAppMIME || strings.Contains(c.Text, mcpViewBridgeMark) || !strings.Contains(c.Text, "window.TV") {
			t.Errorf("%s: mime %s, bridge inlined %v", uri, c.MIMEType, strings.Contains(c.Text, "window.TV"))
		}
		if c.Meta == nil {
			t.Errorf("%s: no CSP meta", uri)
		}
	}
	for tool, uri := range map[string]string{"apps_list": mcpAppsURI, "app_publish": mcpPublishURI} {
		for tl, err := range cs.Tools(context.Background(), nil) {
			if err != nil {
				t.Fatal(err)
			}
			if tl.Name == tool {
				ui, _ := tl.Meta["ui"].(map[string]any)
				if ui == nil || ui["resourceUri"] != uri {
					t.Errorf("%s must open %s: %v", tool, uri, tl.Meta)
				}
			}
		}
	}
}

// TestMCPSelectInvalidName: an app an older version created with a name
// namePattern now rejects (myapp, #252) is refused with the reason, not as
// missing.
func TestMCPSelectInvalidName(t *testing.T) {
	mcpTestEnv(t)
	os.MkdirAll(filepath.Join(WorkspaceDir, "workspace", "myapp"), 0755)
	err := selectMCPApp("myapp")
	if err == nil || !strings.Contains(err.Error(), "name is not valid") {
		t.Fatalf("%v", err)
	}
}
