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
	"encoding/json"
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
	t.Cleanup(func() { aiEnv = orig })
	aiEnv = s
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

func getAIEnvDefaults(t *testing.T) (defaults map[string]string, present bool) {
	t.Helper()
	rec := httptest.NewRecorder()
	handleConfiguration(rec, httptest.NewRequest(http.MethodGet, "/api/configuration", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/configuration: %d %s", rec.Code, rec.Body.String())
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	raw, present := payload["ai_env"]
	if present {
		if err := json.Unmarshal(raw, &defaults); err != nil {
			t.Fatal(err)
		}
	}
	return defaults, present
}

// The variables are offered to the Private AI form, each on its own, and
// never configure a provider.
func TestAIEnvIsOnlyADefaultOfThePrivateAIForm(t *testing.T) {
	withAIEnv(t, "{}", aiEnvSettings{})
	if _, present := getAIEnvDefaults(t); present {
		t.Fatal("ai_env present without variables")
	}

	aiEnv = aiEnvSettings{BaseURL: testAIEnv.BaseURL}
	if got, _ := getAIEnvDefaults(t); len(got) != 1 || got["base_url"] != testAIEnv.BaseURL {
		t.Fatalf("one variable set: ai_env = %v", got)
	}

	aiEnv = testAIEnv
	got, _ := getAIEnvDefaults(t)
	if got["base_url"] != testAIEnv.BaseURL || got["api_key"] != "k1" || got["chat_model"] != "qwen-test" {
		t.Fatalf("ai_env = %v", got)
	}
	if cfg, err := loadWorkspaceConfig(); err != nil || cfg.Provider != "" || cfg.BaseURL != "" {
		t.Fatalf("the variables configured a provider: %+v, %v", cfg, err)
	}
}

func TestAIEnvIsNotStoredByPost(t *testing.T) {
	withAIEnv(t, "{}", testAIEnv)
	body := `{"provider":"ollama","models":{"m":{}},"pi":{"default":"m"},"ai_env":{"base_url":"http://stored.example/v1","api_key":"stored"}}`
	rec := httptest.NewRecorder()
	handleConfiguration(rec, httptest.NewRequest(http.MethodPost, "/api/configuration", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/configuration: %d %s", rec.Code, rec.Body.String())
	}
	stored, err := os.ReadFile(filepath.Join(os.Getenv("WORKSPACE_DIR"), "trustant.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored), "ai_env") || strings.Contains(string(stored), "stored.example") {
		t.Fatalf("ai_env was stored in the workspace configuration: %s", stored)
	}
}

func TestStaleAIEnvHashIsRemoved(t *testing.T) {
	withAIEnv(t, "{}", testAIEnv)
	path := stateDir("ai-env.sha256")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("abc\n"), 0600); err != nil {
		t.Fatal(err)
	}
	removeAIEnvHash()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the hash file is still there: %v", err)
	}
	removeAIEnvHash() // missing file: no error, no panic
}

// The splash is served as it is, with or without the variables: nothing
// redirects / to the app list.
func TestMainDoesNotSkipTheSplash(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "skipSplash") {
		t.Fatal("main.go wraps the static files in skipSplash again")
	}
}

// A rejected key of a Private AI endpoint is reported as such, not as a
// missing Ollama Cloud sign-in, and a retry with a working endpoint succeeds.
func TestPrivateAIRejectedKeyIsAnError(t *testing.T) {
	ok := false
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ok {
			http.Error(w, `{"error":"Unauthorized"}`, http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"OK"}}]}`)
	}))
	defer stub.Close()
	withAIEnv(t, fmt.Sprintf(`{"provider":"private","base_url":%q,"api_key":"bad","models":{"m":{"maxToken":131072,"maxOutput":32768}},"pi":{"default":"m"}}`, stub.URL+"/v1"), aiEnvSettings{})
	configure := func() string {
		rec := httptest.NewRecorder()
		handleConfigure(rec, httptest.NewRequest(http.MethodGet, "/api/configure", nil))
		return rec.Body.String()
	}
	if out := configure(); strings.Contains(out, configureAuthRequiredPrefix) || !strings.Contains(out, "ERROR: Pi model test failed: Unauthorized") {
		t.Fatalf("unexpected output: %s", out)
	}
	ok = true
	if out := configure(); !strings.Contains(out, "DONE") {
		t.Fatalf("the retry did not succeed: %s", out)
	}
}
