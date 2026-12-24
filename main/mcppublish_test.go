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
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakePublishAPI answers /api/license, /api/publish/provision and
// /api/publish/remote like the real handlers do, recording the bodies.
type fakePublishAPI struct {
	mu     sync.Mutex
	bodies map[string][]map[string]any
	// provision answers in order; the last one repeats.
	provision []map[string]any
	remote    map[string]any
}

func (f *fakePublishAPI) record(path string, r *http.Request) map[string]any {
	var body map[string]any
	json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bodies[path] = append(f.bodies[path], body)
	return body
}

func sse(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	for i := 0; i+1 < len(events); i += 2 {
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", events[i], events[i+1])
	}
}

func installFakePublishAPI(t *testing.T) *fakePublishAPI {
	t.Helper()
	f := &fakePublishAPI{bodies: map[string][]map[string]any{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/license", func(w http.ResponseWriter, r *http.Request) {
		f.record("/api/license", r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"Invalid license: bad signature"}`))
	})
	mux.HandleFunc("/api/publish/provision", func(w http.ResponseWriter, r *http.Request) {
		f.record("/api/publish/provision", r)
		f.mu.Lock()
		ans := f.provision[0]
		if len(f.provision) > 1 {
			f.provision = f.provision[1:]
		}
		f.mu.Unlock()
		data, _ := json.Marshal(ans)
		sse(w, "progress", `{"stage":1,"total":3,"message":"Creating user"}`, "done", string(data))
	})
	mux.HandleFunc("/api/publish/remote", func(w http.ResponseWriter, r *http.Request) {
		f.record("/api/publish/remote", r)
		data, _ := json.Marshal(f.remote)
		kind := "done"
		if f.remote["error"] != nil {
			kind = "error"
		}
		sse(w, "progress", `{"stage":6,"total":6,"message":"Deploying application"}`,
			"output", `{"line":"deployed web"}`, kind, string(data))
	})
	saved := mcpAPIHandler
	mcpAPIHandler = mux
	t.Cleanup(func() { mcpAPIHandler = saved })
	savedJob := mcpPublish
	mcpPublish = &mcpPublishJob{}
	t.Cleanup(func() { mcpPublish = savedJob })
	return f
}

func waitJob(t *testing.T) map[string]any {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; {
		s := mcpPublish.snapshot(true)
		if s["state"] != "running" {
			return s
		}
		if time.Now().After(end) {
			t.Fatalf("job still running: %v", s)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestMCPPublishProvisionFlow(t *testing.T) {
	app, _ := mcpTestEnv(t)
	f := installFakePublishAPI(t)
	f.provision = []map[string]any{
		{"needs_token": true, "host": "https://lic.example.com"},
		{"needs_token": true, "token_invalid": true, "host": "https://lic.example.com"},
		{"message": "created", "apihost": "https://lic.example.com", "user": app, "password": "s3cret", "exists": true},
	}
	cs := connectTestMCP(t)

	if out, isErr := callText(t, cs, "license_set", map[string]any{"license": "lic_bad"}); !isErr || !strings.Contains(out, "Invalid license") {
		t.Fatalf("license_set: %s", out)
	}

	callText(t, cs, "publish_provision", nil)
	if s := waitJob(t); s["result"].(map[string]any)["needs_token"] != true {
		t.Fatalf("no token stored: %v", s)
	}
	callText(t, cs, "publish_provision", map[string]any{"token": "badtoken"})
	if r := waitJob(t)["result"].(map[string]any); r["token_invalid"] != true {
		t.Fatalf("rejected token: %v", r)
	}
	callText(t, cs, "publish_provision", map[string]any{"token": "goodtoken", "user": "other01"})
	s := waitJob(t)
	r := s["result"].(map[string]any)
	if s["state"] != "done" || r["exists"] != true || r["password"] != nil {
		t.Fatalf("provisioned: %v", s)
	}
	if got := f.bodies["/api/publish/provision"]; len(got) != 3 || got[0]["token"] != nil || got[2]["token"] != "goodtoken" || got[2]["name"] != app || got[0]["user"] != nil || got[2]["user"] != "other01" {
		t.Fatalf("provision bodies: %v", got)
	}
	out, _ := callText(t, cs, "publish_status", nil)
	if strings.Contains(out, "s3cret") || strings.Contains(out, "goodtoken") {
		t.Fatalf("publish_status leaks a secret: %s", out)
	}
}

func TestMCPPublishRunFlow(t *testing.T) {
	app, _ := mcpTestEnv(t)
	f := installFakePublishAPI(t)
	cs := connectTestMCP(t)

	f.remote = map[string]any{"error": "License required: no license is installed", "output": "x"}
	callText(t, cs, "publish_run", nil)
	if s := waitJob(t); s["state"] != "failed" || !strings.HasPrefix(s["error"].(string), "License required") {
		t.Fatalf("license gate: %v", s)
	}

	f.remote = map[string]any{"message": "Published successfully", "output": "long output"}
	callText(t, cs, "publish_run", map[string]any{"apihost": "https://prod.example.com", "user": "u1", "password": "pw-secret"})
	s := waitJob(t)
	if s["state"] != "done" || s["stage"] != float64(6) {
		t.Fatalf("publish: %v", s)
	}
	if out := s["output"].([]string); len(out) != 1 || out[0] != "deployed web" {
		t.Fatalf("output: %v", s["output"])
	}
	if r := s["result"].(map[string]any); r["output"] != nil {
		t.Fatalf("the output stays out of the result: %v", r)
	}
	body := f.bodies["/api/publish/remote"][1]
	if body["name"] != app || body["password"] != "pw-secret" || body["apihost"] != "https://prod.example.com" {
		t.Fatalf("remote body: %v", body)
	}
	data, _ := json.Marshal(mcpPublish.snapshot(true))
	if strings.Contains(string(data), "pw-secret") {
		t.Fatal("the job keeps the password")
	}
	if out, isErr := callText(t, cs, "publish_state", nil); isErr || strings.Contains(out, "pw-secret") || !strings.Contains(out, `"license"`) {
		t.Fatalf("publish_state: %s", out)
	}
}

func TestMCPPublishJobRefusesConcurrentRuns(t *testing.T) {
	j := &mcpPublishJob{}
	release := make(chan struct{})
	if err := j.start("a", "publish", func(context.Context, *apiHooks) (*mcpAPIResult, error) {
		<-release
		return &mcpAPIResult{Status: 200, Body: json.RawMessage(`{}`)}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := j.start("a", "provision", nil); err == nil {
		t.Fatal("a second job must be refused while one runs")
	}
	close(release)
}

// TestMCPModelToolsTakeNoSecrets guards #268: the license, provisioning token
// and production password are typed in the publish view and reach app-only
// tools only, never a tool the model sees.
func TestMCPModelToolsTakeNoSecrets(t *testing.T) {
	mcpTestEnv(t)
	cs := connectTestMCP(t)
	for tool, err := range cs.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if ui, ok := tool.Meta["ui"].(map[string]any); ok {
			if vis, ok := ui["visibility"].([]any); ok && len(vis) == 1 && vis[0] == "app" {
				continue
			}
		}
		schema, _ := json.Marshal(tool.InputSchema)
		for _, secret := range []string{`"password"`, `"token"`, `"license"`} {
			if strings.Contains(string(schema), secret) {
				t.Errorf("model-visible tool %s takes %s", tool.Name, secret)
			}
		}
	}
}
