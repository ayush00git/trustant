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
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func withAIEnv(t *testing.T, workspaceJSON string, s aiEnvSettings) {
	t.Helper()
	withPredefinedEnvWorkspace(t, workspaceJSON)
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	t.Setenv("HERMES_HOME", t.TempDir())
	orig := aiEnv
	t.Cleanup(func() { aiEnv = orig; aiEnvTestFailed.Store(false) })
	aiEnv = s
	aiEnvTestFailed.Store(false)
}

func mustApplyAIEnv(t *testing.T, want bool) *trustantConfig {
	t.Helper()
	applied, err := applyAIEnv()
	if err != nil || applied != want {
		t.Fatalf("applyAIEnv = %v, %v; want %v", applied, err, want)
	}
	cfg, err := loadWorkspaceConfig()
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

var testAIEnv = aiEnvSettings{BaseURL: "http://ai.example:8000/v1", APIKey: "k1", Model: "qwen-test"}

func TestAIEnvIsRemovedFromTheServerEnvironment(t *testing.T) {
	withAIEnv(t, "{}", aiEnvSettings{})
	t.Setenv("AI_BASE_URL", " http://ai.example:8000/v1/ ")
	t.Setenv("AI_API_KEY", "k1")
	t.Setenv("AI_CHAT_MODEL", "qwen-test")
	captureAIEnv()
	if aiEnv != testAIEnv {
		t.Fatalf("captured %+v", aiEnv)
	}
	for _, name := range aiSharedVariableNames {
		if _, found := os.LookupEnv(name); found {
			t.Errorf("%s is still in the environment subprocesses inherit", name)
		}
	}
}

func TestAIEnvConfiguresProviderPiAndSharedVariables(t *testing.T) {
	withAIEnv(t, `{"provider":"ollama","models":{"old":{}},"pi":{"default":"old"},"apps":{"demo":{}},"predefined_env":{"KEEP":"1"}}`, testAIEnv)
	cfg := mustApplyAIEnv(t, true)
	if !testAIEnv.activeIn(cfg) || cfg.Models["old"] != nil || cfg.Models["qwen-test"] == nil {
		t.Fatalf("unexpected configuration: %+v", cfg)
	}
	if cfg.Apps["demo"] == nil || cfg.PredefinedEnv["KEEP"] != "1" {
		t.Fatal("the rest of the workspace configuration was lost")
	}
	for name, want := range map[string]string{
		"AI_BASE_URL": testAIEnv.BaseURL, "AI_API_KEY": "k1", "AI_CHAT_MODEL": "qwen-test",
	} {
		if got := cfg.PredefinedEnv[name]; got != want {
			t.Errorf("shared %s = %q, want %q", name, got, want)
		}
	}
	settings, err := os.ReadFile(filepath.Join(os.Getenv("PI_CODING_AGENT_DIR"), "settings.json"))
	if err != nil || !strings.Contains(string(settings), "qwen-test") {
		t.Fatalf("Pi settings: %s, %v", settings, err)
	}
	if hash, _ := os.ReadFile(aiEnvHashPath()); strings.Contains(string(hash), "k1\n") || len(hash) != 65 {
		t.Fatalf("unexpected hash file %q", hash)
	}
}

func TestAIEnvNeedsAllThreeVariables(t *testing.T) {
	withAIEnv(t, "{}", aiEnvSettings{})
	if cfg := mustApplyAIEnv(t, false); cfg.Provider != "" {
		t.Fatal("configured without variables")
	}
	aiEnv = aiEnvSettings{BaseURL: testAIEnv.BaseURL, Model: "m"}
	if _, err := applyAIEnv(); err == nil || !strings.Contains(err.Error(), "AI_API_KEY") {
		t.Fatalf("the missing variable is not named: %v", err)
	}
	aiEnv = aiEnvSettings{BaseURL: "ai.example/v1", APIKey: "k", Model: "m"}
	if _, err := applyAIEnv(); err == nil {
		t.Fatal("accepted a base URL without a scheme")
	}
	if cfg, _ := loadWorkspaceConfig(); cfg.Provider != "" {
		t.Fatal("a rejected .env changed the configuration")
	}
}

func TestAIEnvKeepsTheUIChoiceUntilItChanges(t *testing.T) {
	withAIEnv(t, "{}", testAIEnv)
	cfg := mustApplyAIEnv(t, true)
	mustApplyAIEnv(t, false)

	cfg.Pi.Default = "other"
	cfg.Models["other"] = &ModelLimits{}
	if err := saveWorkspaceConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if got := mustApplyAIEnv(t, false); piDefaultModel(got) != "other" {
		t.Fatal("a restart replaced the choice made in the UI")
	}

	aiEnv.APIKey = "k2"
	cfg = mustApplyAIEnv(t, true)
	if !aiEnv.activeIn(cfg) || cfg.Models["other"] == nil {
		t.Fatalf("a changed .env was not applied over the same endpoint: %+v", cfg)
	}

	cfg.Provider = ""
	if err := saveWorkspaceConfig(cfg); err != nil {
		t.Fatal(err)
	}
	mustApplyAIEnv(t, true)
}

func TestSkipSplash(t *testing.T) {
	withAIEnv(t, "{}", testAIEnv)
	handler := skipSplash(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	check := func(when, path string, redirected bool) {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if got := rec.Code == http.StatusFound && rec.Header().Get("Location") == "/applist.html"; got != redirected {
			t.Errorf("%s: %s redirected = %v, want %v", when, path, got, redirected)
		}
	}
	check("not configured", "/", false)
	cfg := mustApplyAIEnv(t, true)
	check("configured", "/", true)
	check("configured", "/index.html", true)
	check("configured", "/index.html?choose=1", false)
	check("configured", "/applist.html", false)

	aiEnvTestFailed.Store(true)
	check("model test failed", "/", false)
	aiEnvTestFailed.Store(false)

	if err := os.WriteFile(initLockPath(), []byte("3"), 0600); err != nil {
		t.Fatal(err)
	}
	check("initializing", "/", false)
	os.Remove(initLockPath())

	cfg.Provider = "ollama"
	if err := saveWorkspaceConfig(cfg); err != nil {
		t.Fatal(err)
	}
	check("another provider chosen", "/", false)
}

// A rejected key shows the splash with the endpoint's error, not the Ollama
// Cloud sign-in, and a successful Retry restores the redirect.
func TestAIEnvModelTest(t *testing.T) {
	ok := false
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ok {
			http.Error(w, `{"error":"Unauthorized"}`, http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"OK"}}]}`)
	}))
	defer stub.Close()
	withAIEnv(t, "{}", aiEnvSettings{BaseURL: stub.URL + "/v1", APIKey: "bad", Model: "m"})
	mustApplyAIEnv(t, true)
	configure := func() string {
		rec := httptest.NewRecorder()
		handleConfigure(rec, httptest.NewRequest(http.MethodGet, "/api/configure", nil))
		return rec.Body.String()
	}

	checkAIEnv(false)
	if !aiEnvTestFailed.Load() {
		t.Fatal("a failed test was not recorded")
	}
	if out := configure(); strings.Contains(out, configureAuthRequiredPrefix) || !strings.Contains(out, "ERROR: Pi model test failed: Unauthorized") {
		t.Fatalf("unexpected output: %s", out)
	}
	ok = true
	if out := configure(); !strings.Contains(out, "DONE") || aiEnvTestFailed.Load() {
		t.Fatalf("a successful retry did not clear the failure: %s", out)
	}
}
