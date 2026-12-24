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
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// envTestPassword puts a password on the app, as a launch does.
func envTestPassword(t *testing.T, app, password string) {
	t.Helper()
	ws, err := loadWorkspaceConfig()
	if err != nil {
		t.Fatal(err)
	}
	if ws.Apps == nil {
		ws.Apps = map[string]*AppConfig{}
	}
	ws.Apps[app] = &AppConfig{Password: password}
	if err := saveWorkspaceConfig(ws); err != nil {
		t.Fatal(err)
	}
}

func envRow(t *testing.T, out map[string]any, name string) map[string]any {
	t.Helper()
	for _, r := range out["vars"].([]map[string]any) {
		if r["name"] == name {
			return r
		}
	}
	return nil
}

// The Env tab edits the app's own variables only: fixed rows stay, and the
// password never reaches the view (spec/353-env-tab.md).
func TestEnvViewGetAndSave(t *testing.T) {
	app, _ := mcpTestEnv(t)
	envTestPassword(t, app, "s3cr3t-pw")

	if err := envViewSave(app, []envSaveVar{{Name: " API_KEY ", DevValue: "dev-1", ProdValue: "prod-1"}, {Name: "ONLY_DEV", DevValue: "x"}}); err != nil {
		t.Fatal(err)
	}
	out, err := envViewGet(app)
	if err != nil {
		t.Fatal(err)
	}
	if r := envRow(t, out, "API_KEY"); r == nil || r["dev_value"] != "dev-1" || r["prod_value"] != "prod-1" || r["locked"] != nil {
		t.Errorf("API_KEY: %v", r)
	}
	if r := envRow(t, out, "OPS_USER"); r == nil || r["locked"] != true || r["dev_value"] != app {
		t.Errorf("OPS_USER must be a locked row: %v", r)
	}
	pw := envRow(t, out, envHiddenName)
	if pw == nil || pw["hidden"] != true || pw["dev_value"] != "" || pw["prod_value"] != "" {
		t.Errorf("%s must be hidden: %v", envHiddenName, pw)
	}
	if data, _ := json.Marshal(out); strings.Contains(string(data), "s3cr3t-pw") {
		t.Errorf("the password reached the view: %s", data)
	}

	// A row left out is deleted; the others and the password stay.
	if err := envViewSave(app, []envSaveVar{{Name: "ONLY_DEV", DevValue: "y"}}); err != nil {
		t.Fatal(err)
	}
	out, _ = envViewGet(app)
	if envRow(t, out, "API_KEY") != nil || envRow(t, out, "ONLY_DEV")["dev_value"] != "y" {
		t.Errorf("after the second save: %v", out["vars"])
	}
	if ws, _ := loadWorkspaceConfig(); ws.Apps[app].Password != "s3cr3t-pw" {
		t.Errorf("the password was lost: %q", ws.Apps[app].Password)
	}

	for name, vars := range map[string][]envSaveVar{
		"not a variable name": {{Name: "1BAD", DevValue: "x"}},
		"there already":       {{Name: "OPS_USER", DevValue: "x"}},
		"already (":           {{Name: "TWICE", DevValue: "x"}, {Name: "TWICE", DevValue: "y"}},
		"has no value":        {{Name: "EMPTY"}},
	} {
		if err := envViewSave(app, vars); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%v: want an error with %q, got %v", vars, name, err)
		}
	}
	if err := envViewSave("nosuchapp", nil); err == nil {
		t.Error("an unknown app must be refused")
	}
}

// The workbench serves the Env tab like the API tab, and a save asks the page
// to redeploy.
func TestBrowseEnvTab(t *testing.T) {
	app, _ := mcpTestEnv(t)
	if w := browseReq(t, http.MethodGet, "/api/browse/view/env", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "window.TV") ||
		!strings.Contains(w.Body.String(), `TV.call("env_save"`) || w.Header().Get("Content-Security-Policy") != browseViewCSP {
		t.Fatalf("view/env: %d %.200s", w.Code, w.Body.String())
	}
	if w := browseReq(t, http.MethodGet, "/api/browse/status?app="+app, ""); !strings.Contains(w.Body.String(), `"env":{"configured":true`) {
		t.Errorf("status without env: %s", w.Body.String())
	}
	w := browseReq(t, http.MethodPost, "/api/browse/call", `{"app":"`+app+`","name":"env_save","arguments":{"vars":[{"name":"GREETING","dev_value":"ciao"}]}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"redeploy":true`) || strings.Contains(w.Body.String(), `"isError":true`) {
		t.Fatalf("env_save: %d %s", w.Code, w.Body.String())
	}
	w = browseReq(t, http.MethodPost, "/api/browse/call", `{"app":"`+app+`","name":"env_get"}`)
	if !strings.Contains(w.Body.String(), `"name":"GREETING"`) || !strings.Contains(w.Body.String(), `"dev_value":"ciao"`) {
		t.Errorf("env_get: %s", w.Body.String())
	}
	w = browseReq(t, http.MethodPost, "/api/browse/call", `{"app":"`+app+`","name":"env_save","arguments":{"vars":[{"name":"bad name","dev_value":"x"}]}}`)
	if !strings.Contains(w.Body.String(), `"isError":true`) {
		t.Errorf("a bad name must be a tool error: %s", w.Body.String())
	}
}

// On /mcp the model opens the tab and sees names only; the values travel in
// app-only tools.
func TestMCPEnvTools(t *testing.T) {
	app, _ := mcpTestEnv(t)
	if err := envViewSave(app, []envSaveVar{{Name: "API_KEY", DevValue: "sk-very-secret"}}); err != nil {
		t.Fatal(err)
	}
	cs := connectTestMCP(t)
	for tl, err := range cs.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if tl.Name != "env_get" && tl.Name != "env_save" {
			continue
		}
		ui, _ := tl.Meta["ui"].(map[string]any)
		if vis, _ := ui["visibility"].([]any); len(vis) != 1 || vis[0] != "app" {
			t.Errorf("%s must be app-only: %v", tl.Name, tl.Meta)
		}
	}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "app_env"})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(res)
	if !strings.Contains(string(data), "API_KEY") || strings.Contains(string(data), "sk-very-secret") || res.Meta[mcpViewKey] != "env" {
		t.Errorf("app_env must name the variables, give no value and open the env tab: %s", data)
	}
	if out, _ := callText(t, cs, "view_page", map[string]any{"id": "env"}); !strings.Contains(out, `TV.call("env_get"`) {
		t.Errorf("view_page env: %.200s", out)
	}
	// No function in the app: saved, nothing to redeploy, no ops call.
	out, isErr := callText(t, cs, "env_save", map[string]any{"vars": []map[string]any{{"name": "API_KEY", "dev_value": "sk-2"}}})
	if isErr || !strings.Contains(out, "no functions to redeploy") {
		t.Errorf("env_save: %s", out)
	}
	if got, _ := callText(t, cs, "env_get", nil); !strings.Contains(got, "sk-2") {
		t.Errorf("env_get after the save: %s", got)
	}
}
