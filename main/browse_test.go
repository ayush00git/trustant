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
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// browseTestServices points the service snapshots at a temp dir and records
// cfg for app.
func browseTestServices(t *testing.T, app string, cfg *opsConfig) {
	t.Helper()
	saved := browseServicesDirOverride
	browseServicesDirOverride = t.TempDir()
	t.Cleanup(func() { browseServicesDirOverride = saved })
	if cfg != nil {
		if err := saveBrowseServices(app, cfg); err != nil {
			t.Fatal(err)
		}
	}
}

func browseReq(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	w := httptest.NewRecorder()
	handleBrowse(w, httptest.NewRequest(method, path, r))
	return w
}

func TestBrowseSnapshotIsPrivateAndPerApp(t *testing.T) {
	cfg := &opsConfig{}
	cfg.Postgres.URL = "postgres://u:p@db/x"
	browseTestServices(t, "alphaapp", cfg)
	path, _ := browseServicesPath("alphaapp")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("snapshot must exist with mode 0600: %v %v", info, err)
	}
	if got, err := loadBrowseServices("alphaapp"); err != nil || got.Postgres.URL != cfg.Postgres.URL {
		t.Fatalf("load: %v %v", got, err)
	}
	if _, err := loadBrowseServices("betaapp"); err != errBrowseNotLaunched {
		t.Fatalf("an app never launched must say so, got %v", err)
	}
	if _, err := browseServicesPath("../x"); err == nil {
		t.Fatal("an invalid app name must be refused")
	}
}

func TestBrowseStatus(t *testing.T) {
	cfg := &opsConfig{}
	cfg.Postgres.URL = "postgres://u:p@db/x"
	cfg.S3.Host = "s3"
	cfg.S3.Bucket.Static = "web-bucket"
	cfg.Redis.Service, cfg.Redis.Port, cfg.Redis.Prefix = "redis", 6379, "bad*"
	browseTestServices(t, "alphaapp", cfg)

	w := browseReq(t, http.MethodGet, "/api/browse/status?app=alphaapp", "")
	var out struct {
		Services map[string]struct {
			Configured bool   `json:"configured"`
			Reason     string `json:"reason"`
		} `json:"services"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"postgres": true, "web": true, "data": false, "redis": false, "milvus": false}
	for id, ok := range want {
		if out.Services[id].Configured != ok {
			t.Errorf("%s configured=%v, want %v (%s)", id, out.Services[id].Configured, ok, out.Services[id].Reason)
		}
	}
	if !strings.Contains(out.Services["redis"].Reason, "prefix") {
		t.Errorf("a bad Redis prefix must disable the browser: %q", out.Services["redis"].Reason)
	}

	w = browseReq(t, http.MethodGet, "/api/browse/status?app=neverapp", "")
	if !strings.Contains(w.Body.String(), "launch it once") {
		t.Fatalf("status of an unlaunched app: %s", w.Body.String())
	}
}

func TestBrowseViewRoute(t *testing.T) {
	for _, b := range browsers {
		w := browseReq(t, http.MethodGet, "/api/browse/view/"+b.ID, "")
		if w.Code != 200 {
			t.Fatalf("%s: %d", b.ID, w.Code)
		}
		body := w.Body.String()
		if w.Header().Get("Content-Security-Policy") != browseViewCSP || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: missing CSP/no-store headers", b.ID)
		}
		if strings.Contains(body, mcpViewBridgeMark) || !strings.Contains(body, "window.TV") {
			t.Errorf("%s: the bridge must be inlined", b.ID)
		}
		if strings.Contains(body, browseBucketMark) {
			t.Errorf("%s: bucket placeholder left in the page", b.ID)
		}
	}
	if !strings.Contains(browseReq(t, http.MethodGet, "/api/browse/view/web", "").Body.String(), `data-bucket="web"`) {
		t.Error("the web view must be bound to the web bucket")
	}
	if !strings.Contains(browseReq(t, http.MethodGet, "/api/browse/view/data", "").Body.String(), `data-bucket="data"`) {
		t.Error("the data view must be bound to the data bucket")
	}
	if w := browseReq(t, http.MethodGet, "/api/browse/view/mongo", ""); w.Code != 404 {
		t.Errorf("unknown view: %d", w.Code)
	}
	if w := browseReq(t, http.MethodPost, "/api/browse/view/web", ""); w.Code != 405 {
		t.Errorf("POST view: %d", w.Code)
	}
	if w := browseReq(t, http.MethodGet, "/api/browse/nothing", ""); w.Code != 404 {
		t.Errorf("unknown route: %d", w.Code)
	}
}

func TestBrowseCallRoute(t *testing.T) {
	browseTestServices(t, "alphaapp", &opsConfig{})
	if w := browseReq(t, http.MethodGet, "/api/browse/call", ""); w.Code != 405 {
		t.Errorf("GET call: %d", w.Code)
	}
	if w := browseReq(t, http.MethodPost, "/api/browse/call", `{"app":"alphaapp","name":"rm_rf"}`); w.Code != 400 {
		t.Errorf("unknown tool: %d", w.Code)
	}
	if w := browseReq(t, http.MethodPost, "/api/browse/call", `{"app":"../x","name":"pg_schema"}`); w.Code != 400 {
		t.Errorf("invalid app: %d", w.Code)
	}
	if w := browseReq(t, http.MethodPost, "/api/browse/call", `nope`); w.Code != 400 {
		t.Errorf("bad JSON: %d", w.Code)
	}
	// A service error is a tool error (200, isError), shown by the view.
	w := browseReq(t, http.MethodPost, "/api/browse/call", `{"app":"alphaapp","name":"pg_schema","arguments":{}}`)
	var res browseResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != 200 || !res.IsError ||
		!strings.Contains(res.Content[0]["text"], "not enabled") {
		t.Fatalf("not-configured call: %d %s", w.Code, w.Body.String())
	}
	w = browseReq(t, http.MethodPost, "/api/browse/call", `{"app":"gammaapp","name":"pg_schema"}`)
	if !strings.Contains(w.Body.String(), "launch it once") {
		t.Fatalf("unlaunched app: %s", w.Body.String())
	}
}

func TestBrowseOKResultSummarizesLargeText(t *testing.T) {
	small := browseOKResult("x", map[string]any{"a": 1})
	if !strings.Contains(small.Content[0]["text"], `"a": 1`) || small.StructuredContent["a"] != 1 {
		t.Fatalf("small: %+v", small)
	}
	big := browseOKResult("x", map[string]any{"a": strings.Repeat("z", browseTextMax)})
	if len(big.Content[0]["text"]) > 200 || big.StructuredContent == nil {
		t.Fatalf("a large result keeps its data in structuredContent only: %d bytes of text", len(big.Content[0]["text"]))
	}
}

func TestBrowseToolsRegistered(t *testing.T) {
	want := []string{"s3_list", "s3_preview", "s3_download", "s3_upload", "s3_delete",
		"redis_info", "redis_scan", "redis_get", "redis_set", "redis_del", "redis_expire",
		"milvus_collections", "milvus_describe", "milvus_query", "milvus_delete",
		"pg_schema", "pg_columns", "pg_rows", "pg_query"}
	tools := browseTools()
	for _, n := range want {
		if tools[n] == nil {
			t.Errorf("missing browser tool %s", n)
		}
	}
	if len(tools) != len(want) {
		t.Errorf("unexpected browser tools: %d, want %d", len(tools), len(want))
	}
}

func TestMCPBrowseViewsAndAppOnlyTools(t *testing.T) {
	app, _ := mcpTestEnv(t)
	browseTestServices(t, app, &opsConfig{})
	cs := connectTestMCP(t)

	tools := map[string]*mcp.Tool{}
	for tool, err := range cs.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		tools[tool.Name] = tool
	}
	for _, b := range browsers {
		tool := tools[b.Tool]
		if tool == nil {
			t.Fatalf("missing view tool %s", b.Tool)
		}
		ui, _ := tool.Meta["ui"].(map[string]any)
		if ui == nil || ui["resourceUri"] != mcpWorkbenchURI {
			t.Errorf("%s must open the workbench view: %v", b.Tool, tool.Meta)
		}
		// Its page is a tab of the workbench view, served by view_page.
		page, isErr := callText(t, cs, "view_page", map[string]any{"id": b.ID})
		if isErr || !strings.Contains(page, "window.TV") || strings.Contains(page, mcpViewBridgeMark) {
			t.Errorf("view_page %s: %.200s", b.ID, page)
		}
	}
	for name := range browseTools() {
		tool := tools[name]
		if tool == nil {
			t.Errorf("data tool %s not registered on /mcp", name)
			continue
		}
		ui, _ := tool.Meta["ui"].(map[string]any)
		vis, _ := ui["visibility"].([]any)
		if len(vis) != 1 || vis[0] != "app" {
			t.Errorf("data tool %s must be app-only: %v", name, tool.Meta)
		}
	}
	// No service configured: the view tool says why, as a tool error.
	if out, isErr := callText(t, cs, "db_postgres", nil); !isErr || !strings.Contains(out, "not enabled") {
		t.Errorf("db_postgres without PostgreSQL: %q %v", out, isErr)
	}
	// The data tools reach the same handlers through MCP.
	if out, isErr := callText(t, cs, "s3_list", map[string]any{"bucket": "web"}); !isErr || !strings.Contains(out, "S3 is not enabled") {
		t.Errorf("s3_list without S3: %q %v", out, isErr)
	}
}

func TestPostgresArgsValidatedBeforeConnecting(t *testing.T) {
	cfg := &opsConfig{} // no URL: a connection attempt would fail with "not enabled"
	ctx := context.Background()
	if _, err := pgRows(ctx, cfg, pgRowsArgs{Schema: "", Table: "t"}); err == nil || strings.Contains(err.Error(), "not enabled") {
		t.Errorf("empty schema: %v", err)
	}
	if _, err := pgRows(ctx, cfg, pgRowsArgs{Schema: "s", Table: "t", Order: strings.Repeat("x", 64)}); err == nil || strings.Contains(err.Error(), "not enabled") {
		t.Errorf("long order column: %v", err)
	}
	if _, err := pgColumns(ctx, cfg, pgTableArgs{Schema: "s", Table: "a\x00b"}); err == nil || strings.Contains(err.Error(), "not enabled") {
		t.Errorf("NUL in identifier: %v", err)
	}
	if _, err := pgQuery(ctx, cfg, pgQueryArgs{SQL: " ; "}); err == nil || !strings.Contains(err.Error(), "required") {
		t.Errorf("empty SQL: %v", err)
	}
	if _, err := pgSchema(ctx, cfg, mcpNoArgs{}); err == nil || !strings.Contains(err.Error(), "not enabled") {
		t.Errorf("no PostgreSQL: %v", err)
	}
}

// TestPostgresIntegration runs against a real database when TRUSTANT_TEST_PG
// holds a URL (e.g. postgres://postgres:pw@localhost/postgres).
func TestPostgresIntegration(t *testing.T) {
	dsn := os.Getenv("TRUSTANT_TEST_PG")
	if dsn == "" {
		t.Skip("TRUSTANT_TEST_PG not set")
	}
	cfg := &opsConfig{}
	cfg.Postgres.URL = dsn
	ctx := context.Background()
	if _, err := pgQuery(ctx, cfg, pgQueryArgs{SQL: "CREATE TABLE IF NOT EXISTS trustant_browse_t (id int primary key, v text)", Write: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pgQuery(ctx, cfg, pgQueryArgs{SQL: "DROP TABLE trustant_browse_t", Write: true}) })
	if _, err := pgQuery(ctx, cfg, pgQueryArgs{SQL: "INSERT INTO trustant_browse_t VALUES (1, 'a')"}); err == nil || !strings.Contains(err.Error(), "Allow writes") {
		t.Fatalf("a write without write must be refused: %v", err)
	}
	if _, err := pgQuery(ctx, cfg, pgQueryArgs{SQL: "SET TRANSACTION READ WRITE"}); err == nil {
		t.Fatal("the read-only transaction must not be escapable")
	}
	if _, err := pgQuery(ctx, cfg, pgQueryArgs{SQL: "COMMIT; INSERT INTO trustant_browse_t VALUES (2, 'b')"}); err == nil {
		t.Fatal("multiple statements must be refused")
	}
	if _, err := pgQuery(ctx, cfg, pgQueryArgs{SQL: "INSERT INTO trustant_browse_t VALUES (1, 'a') ON CONFLICT DO NOTHING", Write: true}); err != nil {
		t.Fatal(err)
	}
	res, err := pgRows(ctx, cfg, pgRowsArgs{Schema: "public", Table: "trustant_browse_t", Order: "id"})
	if err != nil || len(res["rows"].([][]any)) != 1 {
		t.Fatalf("rows: %v %v", res, err)
	}
	cols, err := pgColumns(ctx, cfg, pgTableArgs{Schema: "public", Table: "trustant_browse_t"})
	if err != nil || cols["columns"].([]map[string]any)[0]["primary_key"] != true {
		t.Fatalf("columns: %v %v", cols, err)
	}
}

// The browsers follow the host's theme (MCP Apps hostContext.theme), from the
// workbench and from other MCP clients alike (spec/23-browsers.md).
func TestBrowseViewsFollowHostTheme(t *testing.T) {
	bridge, err := os.ReadFile("mcpview-bridge.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"applyHostContext(r && r.hostContext)", `"ui/notifications/host-context-changed"`, `get("theme")`, `setAttribute("data-theme", t)`} {
		if !strings.Contains(string(bridge), want) {
			t.Errorf("mcpview-bridge.js lacks %q", want)
		}
	}
	for _, b := range browsers {
		page := b.page()
		for _, sel := range []string{`html[data-theme="light"]`, `html[data-theme="dark"]`} {
			if !strings.Contains(page, sel) {
				t.Errorf("%s view has no %s palette", b.ID, sel)
			}
		}
		if strings.Contains(page, "background:#eff6ff") || strings.Contains(page, "background:#fef2f2") {
			t.Errorf("%s view still hard-codes a light-only colour", b.ID)
		}
		// A filled button keeps its fill on hover: the generic pale hover
		// background would leave its white label unreadable.
		if strings.Contains(page, "button:hover:not(:disabled) { background:var(--soft)") {
			t.Errorf("%s view: the hover background also hits primary/danger buttons", b.ID)
		}
	}
}

// TestBrowseAPITab: the API tab of the Chat panel lists and calls the
// functions of the app it was opened for, not of the MCP current app.
func TestBrowseAPITab(t *testing.T) {
	mcpTestEnv(t)
	var got string
	ops := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.RequestURI() + " " + r.Header.Get("X-Trace") + " " + string(b)
		w.Write([]byte(`{"ok":true}`))
	}))
	defer ops.Close()
	other := filepath.Join(WorkbenchDir, "otherapp")
	putFile(t, filepath.Join(other, ".env"), "OPS_HOST="+ops.URL+"\n")
	putFile(t, filepath.Join(other, "packages", "api", "hello.js"), "function main(){}\n")

	if w := browseReq(t, http.MethodGet, "/api/browse/view/api", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "window.TV") ||
		w.Header().Get("Content-Security-Policy") != browseViewCSP {
		t.Fatalf("view/api: %d %.200s", w.Code, w.Body.String())
	}
	w := browseReq(t, http.MethodGet, "/api/browse/status?app=otherapp", "")
	if !strings.Contains(w.Body.String(), `"api":{"configured":true`) {
		t.Errorf("status without api: %s", w.Body.String())
	}

	w = browseReq(t, http.MethodPost, "/api/browse/call", `{"app":"otherapp","name":"action_list"}`)
	var res browseResult
	json.Unmarshal(w.Body.Bytes(), &res)
	acts, _ := res.StructuredContent["actions"].([]any)
	if res.IsError || len(acts) != 1 {
		t.Fatalf("action_list: %s", w.Body.String())
	}
	a := acts[0].(map[string]any)
	if a["action"] != "api/hello" || a["url"] != ops.URL+"/api/my/api/hello" || a["deployed"] != nil {
		t.Errorf("action %v", a)
	}

	body := base64.StdEncoding.EncodeToString([]byte(`{"n":1}`))
	w = browseReq(t, http.MethodPost, "/api/browse/call", `{"app":"otherapp","name":"app_fetch","arguments":{"method":"POST","path":"/api/my/api/hello/x?y=1","headers":{"X-Trace":"t1"},"body":"`+body+`"}}`)
	res = browseResult{}
	json.Unmarshal(w.Body.Bytes(), &res)
	if res.IsError || res.StructuredContent["status"] != float64(200) || got != `POST /api/my/api/hello/x?y=1 t1 {"n":1}` {
		t.Errorf("app_fetch: %s / %q", w.Body.String(), got)
	}

	w = browseReq(t, http.MethodPost, "/api/browse/call", `{"app":"missingapp","name":"action_list"}`)
	res = browseResult{}
	json.Unmarshal(w.Body.Bytes(), &res)
	if !res.IsError {
		t.Errorf("an app not checked out must be an error: %s", w.Body.String())
	}
}
