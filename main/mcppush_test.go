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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakePushAPI serves /api/repo (list from the workspace dir, delete),
// /api/git/save and /api/publish/push, recording the calls in order.
type fakePushAPI struct {
	mu       sync.Mutex
	calls    []string
	saveFail bool
}

func (f *fakePushAPI) log(s string) {
	f.mu.Lock()
	f.calls = append(f.calls, s)
	f.mu.Unlock()
}

func (f *fakePushAPI) take() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := strings.Join(f.calls, " ")
	f.calls = nil
	return out
}

func installFakePushAPI(t *testing.T) *fakePushAPI {
	t.Helper()
	f := &fakePushAPI{}
	body := func(r *http.Request) map[string]string {
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		return b
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/repo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodDelete {
			name := body(r)["name"]
			f.log("delete:" + name + ":current=" + mcpApp())
			os.RemoveAll(filepath.Join(WorkspaceDir, "workspace", name))
			json.NewEncoder(w).Encode(map[string]string{"message": "deleted"})
			return
		}
		apps := []Application{}
		entries, _ := os.ReadDir(filepath.Join(WorkspaceDir, "workspace"))
		for _, e := range entries {
			apps = append(apps, Application{Name: e.Name(), Repo: "org/" + e.Name()})
		}
		json.NewEncoder(w).Encode(apps)
	})
	mux.HandleFunc("/api/git/save", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		f.log("save:" + b["name"] + ":" + b["message"])
		w.Header().Set("Content-Type", "application/json")
		if f.saveFail {
			json.NewEncoder(w).Encode(map[string]string{"error": "git add failed: boom"})
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"message": "nothing to save"})
	})
	mux.HandleFunc("/api/github/repos", func(w http.ResponseWriter, r *http.Request) {
		f.log(r.Method + "-repo:" + body(r)["repo"])
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"created": true})
	})
	mux.HandleFunc("/api/publish/push", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		f.log("push:" + b["name"] + ":" + b["repo"])
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"output": "pushed"})
	})
	saved := mcpAPIHandler
	mcpAPIHandler = mux
	t.Cleanup(func() { mcpAPIHandler = saved })
	return f
}

// There is always an app to work on: the last one cannot be deleted, and
// deleting the current one selects the next first.
func TestMCPAppDelete(t *testing.T) {
	app, _ := mcpTestEnv(t)
	f := installFakePushAPI(t)
	initSeams(t, func(context.Context, string, func(string)) error { return nil })
	ctx := context.Background()
	mk := func(name string) { os.MkdirAll(filepath.Join(WorkspaceDir, "workspace", name), 0755) }
	fails := func(name, next, want string) {
		t.Helper()
		if _, err := deleteMCPApp(ctx, name, next); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("delete %s next=%q: %v, want %q", name, next, err, want)
		}
	}

	fails(app, "", "only application")
	mk("my") // a name namePattern rejects does not count as another app
	fails(app, "my", "only application")
	fails("nosuchapp", "", "no app named")
	mk("secondapp")
	fails(app, "", "choose the app to use next")
	fails(app, app, "cannot be the next")
	fails(app, "nosuchapp", "cannot be the next")
	if got := f.take(); got != "" {
		t.Fatalf("a refused delete reached the API: %s", got)
	}

	out, err := deleteMCPApp(ctx, "secondapp", "")
	if err != nil || out["current"] != app || f.take() != "delete:secondapp:current="+app {
		t.Fatalf("delete of another app: %v %v", out, err)
	}

	mk("secondapp")
	out, err = deleteMCPApp(ctx, app, "secondapp")
	if err != nil || out["deleted"] != app || out["current"] != "secondapp" {
		t.Fatalf("delete of the current app: %v %v", out, err)
	}
	if got := f.take(); got != "delete:"+app+":current=secondapp" {
		t.Fatalf("the next app must be current before the delete: %s", got)
	}
	if s := waitInit(t, "ready"); s.App != "secondapp" || mcpAppExists(app) {
		t.Fatalf("after the delete: %+v", s)
	}
}

func TestMCPAppPush(t *testing.T) {
	app, _ := mcpTestEnv(t) // has a checkout
	f := installFakePushAPI(t)
	var markErr error
	savedMark := mcpMarkRepo
	mcpMarkRepo = func(_ context.Context, repo string) error { f.log("mark:" + repo); return markErr }
	t.Cleanup(func() { mcpMarkRepo = savedMark })
	os.MkdirAll(filepath.Join(WorkspaceDir, "workspace", "barerepo"), 0755) // never checked out

	for _, bad := range []mcpPushArgs{{Name: "nosuchapp", Repo: "a/b"}, {Name: app, Repo: "norepo"}, {Name: app}} {
		if err := startMCPPush(bad); err == nil {
			t.Fatalf("%+v accepted", bad)
		}
	}
	if err := startMCPPush(mcpPushArgs{Name: app, Repo: " acme/shop "}); err != nil {
		t.Fatal(err)
	}
	if s := waitJob(t); s["state"] != "done" || s["kind"] != "push" || f.take() != "save:"+app+":Saved from MCP push:"+app+":acme/shop mark:acme/shop" {
		t.Fatalf("commit then push: %v", s)
	}
	if err := startMCPPush(mcpPushArgs{Name: "barerepo", Repo: "acme/bare", Message: "m"}); err != nil {
		t.Fatal(err)
	}
	if s := waitJob(t); s["state"] != "done" || f.take() != "push:barerepo:acme/bare mark:acme/bare" {
		t.Fatalf("no checkout, push only: %v", s)
	}
	// Not being allowed to set the topic is a warning: the push is done.
	markErr = errors.New("could not add the topic")
	startMCPPush(mcpPushArgs{Name: "barerepo", Repo: "acme/bare"})
	if s := waitJob(t); s["state"] != "done" || !strings.Contains(strings.Join(s["output"].([]string), " "), "warning: could not add the topic") {
		t.Fatalf("a failed mark must not fail the push: %v", s)
	}
	f.take()
	markErr = nil
	startMCPPush(mcpPushArgs{Name: "barerepo", Repo: "acme/fresh", Create: true})
	if s := waitJob(t); s["state"] != "done" || f.take() != "POST-repo:acme/fresh push:barerepo:acme/fresh mark:acme/fresh" {
		t.Fatalf("create, then push: %v", s)
	}
	f.saveFail = true
	startMCPPush(mcpPushArgs{Name: app, Repo: "acme/shop", Message: "wip"})
	if s := waitJob(t); s["state"] != "failed" || !strings.Contains(s["error"].(string), "git add failed") || f.take() != "save:"+app+":wip" {
		t.Fatalf("a failed commit must stop the push: %v", s)
	}
}

func TestGitHubTokenLogin(t *testing.T) {
	installFakeGitHubCLI(t)
	setManagedGitHubTestWorkspace(t)
	t.Setenv("TRUSTANT_GH_UNAUTH", "1")
	post := func(body string) (int, string) {
		rec := httptest.NewRecorder()
		handleGitHubToken(rec, httptest.NewRequest(http.MethodPost, "/api/github/token", bytes.NewBufferString(body)))
		return rec.Code, rec.Body.String()
	}
	for _, bad := range []string{`{}`, `{"token":"  "}`, `{"token":"a b"}`, `nojson`} {
		if code, _ := post(bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, code)
		}
	}
	// gh refuses the token: 401, and nothing is authenticated.
	t.Setenv("TRUSTANT_GH_LOGIN_EXIT", "1")
	if code, body := post(`{"token":"ghp_secretvalue"}`); code != http.StatusUnauthorized || strings.Contains(body, "ghp_secretvalue") {
		t.Fatalf("rejected token: %d %s", code, body)
	}
	if getManagedGitHubStatus(context.Background()).Authenticated {
		t.Fatal("a rejected token left an account")
	}
	os.Unsetenv("TRUSTANT_GH_LOGIN_EXIT")
	t.Setenv("TRUSTANT_GH_AUTH_MARKER", filepath.Join(t.TempDir(), "authed"))
	code, body := post(`{"token":"ghp_secretvalue"}`)
	if code != http.StatusOK || !strings.Contains(body, `"login":"alice"`) || strings.Contains(body, "ghp_secretvalue") {
		t.Fatalf("token login: %d %s", code, body)
	}
	_, _, gitConfig, _, _ := managedGitHubPaths()
	if cfg, _ := os.ReadFile(gitConfig); !strings.Contains(string(cfg), "auth git-credential") {
		t.Fatal("the credential helper was not set up")
	}
	// Creating a repository: an existing one is left alone, a missing one is
	// created, and only ever as private.
	repoLog := filepath.Join(t.TempDir(), "gh.log")
	t.Setenv("TRUSTANT_GH_LOG", repoLog)
	create := func(body string) (int, string) {
		rec := httptest.NewRecorder()
		handleGitHubRepos(rec, httptest.NewRequest(http.MethodPost, "/api/github/repos", bytes.NewBufferString(body)))
		return rec.Code, rec.Body.String()
	}
	if code, _ := create(`{"repo":"norepo"}`); code != http.StatusBadRequest {
		t.Fatalf("bad repo: %d", code)
	}
	if code, body := create(`{"repo":"alice/private-app"}`); code != http.StatusOK || !strings.Contains(body, `"created":false`) {
		t.Fatalf("existing repo: %d %s", code, body)
	}
	t.Setenv("TRUSTANT_GH_REPO_MISSING", filepath.Join(t.TempDir(), "created"))
	if code, body := create(`{"repo":"alice/private-app"}`); code != http.StatusOK || !strings.Contains(body, `"created":true`) {
		t.Fatalf("missing repo: %d %s", code, body)
	}
	if log, _ := os.ReadFile(repoLog); strings.TrimSpace(string(log)) != "repo create alice/private-app --private\nrepo edit alice/private-app --add-topic trustant-app" {
		t.Fatalf("gh repo create calls: %q", log)
	}
	// "My application" lists only the repositories marked with the topic.
	t.Setenv("TRUSTANT_GH_TOPICS", "1")
	listed, _ := json.Marshal(mcpGitHubRepos(context.Background()))
	if got := string(listed); !strings.Contains(got, "alice/shop") || strings.Contains(got, "alice/other") || strings.Contains(got, "alice/plain") || !strings.Contains(got, `"topic":"trustant-app"`) {
		t.Fatalf("github_repos: %s", got)
	}
	t.Setenv("TRUSTANT_GH_EDIT_FAIL", "1")
	if err := markManagedGitHubRepository(context.Background(), "alice/shop"); err == nil {
		t.Fatal("a refused topic was reported as set")
	}
	rec := httptest.NewRecorder()
	handleGitHubToken(rec, httptest.NewRequest(http.MethodGet, "/api/github/token", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", rec.Code)
	}
}

// trureact is always the first starter, so the form preselects it, also when
// the index lists it later or not at all.
func TestMCPCatalogDefaultStarterFirst(t *testing.T) {
	names := func(in []starter) string {
		var out []string
		for _, s := range defaultStarterFirst(in) {
			out = append(out, s.Repo)
		}
		return strings.Join(out, " ")
	}
	if got := names(nil); got != mcpDefaultStarter {
		t.Errorf("empty index: %s", got)
	}
	if got := names([]starter{{Repo: "a/py"}, {Repo: mcpDefaultStarter, Name: "Indexed"}, {Repo: "a/go"}}); got != mcpDefaultStarter+" a/py a/go" {
		t.Errorf("reordered: %s", got)
	}
	// truchat is not offered from MCP for now, and only truchat.
	if got := names([]starter{{Repo: "trustable-ai/truchat"}, {Repo: "trustable-ai/trupy"}}); got != mcpDefaultStarter+" trustable-ai/trupy" {
		t.Errorf("hidden starter: %s", got)
	}
	saved := mcpLoadCatalog
	mcpLoadCatalog = func() ([]starter, map[string][]application, string) {
		return []starter{{Name: "Chat", Repo: "trustable-ai/truchat"}}, nil, ""
	}
	if _, err := mcpCreateBody("chatapp1", "Chat", ""); err == nil {
		t.Error("app_create accepted the hidden starter")
	}
	mcpLoadCatalog = saved
	if s := defaultStarterFirst([]starter{{Repo: mcpDefaultStarter, Name: "Indexed"}}); len(s) != 1 || s[0].Name != "Indexed" {
		t.Errorf("the index entry must be kept: %+v", s)
	}
}

// app_create loads a repository the user pushed: cloned as it is.
func TestMCPAppCreateFromRepo(t *testing.T) {
	mcpTestEnv(t)
	posts := fakeRepoAPI(t, []string{"STRIPE_KEY"})
	fakeCatalog(t)
	initSeams(t, func(context.Context, string, func(string)) error { return nil })
	ctx := context.Background()
	for _, bad := range []mcpCreateArgs{{Name: "shopapp", Repo: "norepo"}, {Name: "shopapp", Repo: "a/b", Starter: "React"}} {
		if _, err := createMCPApp(ctx, nil, bad); err == nil {
			t.Fatalf("%+v accepted", bad)
		}
	}
	out, err := createMCPApp(ctx, nil, mcpCreateArgs{Name: "shopapp", Repo: " alice/shop "})
	if err != nil || out["current"] != "shopapp" || out["repo"] != "alice/shop" || out["missing_env"] == nil {
		t.Fatalf("%v %v", out, err)
	}
	if p := *posts; len(p) != 1 || p[0]["repo"] != "alice/shop" || p[0]["templates"] != nil {
		t.Fatalf("POST /api/repo bodies: %v", p)
	}
}

// The variables form: the state never carries a value, and setting the
// variables of the current app runs its init again.
func TestMCPAppEnv(t *testing.T) {
	app, _ := mcpTestEnv(t)
	var posted map[string]any
	pending := true
	mux := http.NewServeMux()
	mux.HandleFunc("/api/imports/"+app, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			json.NewDecoder(r.Body).Decode(&posted)
			pending = false
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"resolutions": []ImportResolution{
			{Name: "STRIPE_KEY", Pending: pending, Value: "sk_live_secret"},
			{Name: "DB_URL", Pattern: "*__POSTGRES_URL", Matches: []string{"SUITE__POSTGRES_URL"}, Suggested: "SUITE__POSTGRES_URL", Pending: pending},
		}})
	})
	saved := mcpAPIHandler
	mcpAPIHandler = mux
	t.Cleanup(func() { mcpAPIHandler = saved })
	var inits int
	var mu sync.Mutex
	initSeams(t, func(context.Context, string, func(string)) error { mu.Lock(); inits++; mu.Unlock(); return nil })
	ctx := context.Background()

	st, err := mcpEnvState(ctx, app)
	data, _ := json.Marshal(st)
	if err != nil || st["pending"] != 2 || strings.Contains(string(data), "sk_live_secret") || !strings.Contains(string(data), "SUITE__POSTGRES_URL") {
		t.Fatalf("state: %s %v", data, err)
	}
	if _, err := setMCPEnv(ctx, mcpEnvSetArgs{Name: app}); err == nil {
		t.Fatal("an empty set was accepted")
	}
	st, err = setMCPEnv(ctx, mcpEnvSetArgs{Name: app, Choices: map[string]string{"DB_URL": "SUITE__POSTGRES_URL"}, Values: map[string]string{"STRIPE_KEY": "sk_1"}})
	if err != nil || st["pending"] != 0 {
		t.Fatalf("set: %v %v", st, err)
	}
	if posted["values"].(map[string]any)["STRIPE_KEY"] != "sk_1" || posted["choices"].(map[string]any)["DB_URL"] != "SUITE__POSTGRES_URL" {
		t.Fatalf("posted: %v", posted)
	}
	waitInit(t, "ready")
	mu.Lock()
	defer mu.Unlock()
	if inits != 1 {
		t.Fatalf("init ran %d times after the variables were set, want 1", inits)
	}
}
