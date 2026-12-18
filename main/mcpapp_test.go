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
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func putFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestInlineBundle(t *testing.T) {
	dir := t.TempDir()
	dist, public := filepath.Join(dir, "dist"), filepath.Join(dir, "public")
	putFile(t, filepath.Join(dist, "index.html"), `<!doctype html><html><head>
<link rel="icon" href="./favicon.ico">
<script type="module" crossorigin src="./assets/index-1.js"></script>
<link rel="modulepreload" href="./assets/x.js">
<link rel="stylesheet" crossorigin href="./assets/index-2.css">
<script src="https://cdn.example/lib.js"></script>
</head><body><div id="root"></div></body></html>`)
	putFile(t, filepath.Join(dist, "assets", "index-1.js"), `const s="</script>";const img="/logo.png";const big="/big.bin";`)
	putFile(t, filepath.Join(dist, "assets", "index-2.css"), `body{background:url(/logo.png)}</style>`)
	putFile(t, filepath.Join(dist, "assets", "font.woff2"), "x")
	putFile(t, filepath.Join(public, "logo.png"), "\x89PNG\r\n\x1a\n")
	putFile(t, filepath.Join(public, "favicon.ico"), "ico")
	putFile(t, filepath.Join(public, "big.bin"), strings.Repeat("x", mcpAppPublicMax+1))

	html, warnings, err := inlineBundle(dist, public)
	if err != nil {
		t.Fatal(err)
	}
	page := string(html)
	for _, bad := range []string{"index-1.js", "index-2.css", "modulepreload", `"/logo.png"`, "url(/logo.png)", "./favicon.ico"} {
		if strings.Contains(page, bad) {
			t.Errorf("still references %s:\n%s", bad, page)
		}
	}
	for _, want := range []string{`<script type="module">const s="<\/script>"`, `<style>body{background:url(data:image/png;base64,`,
		`<\/style></style>`, `"data:image/png;base64,`, `src="https://cdn.example/lib.js"`, `"/big.bin"`} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %s:\n%s", want, page)
		}
	}
	joined := strings.Join(warnings, "|")
	if !strings.Contains(joined, "not inlined: assets/font.woff2") || !strings.Contains(joined, "public/big.bin is too large") ||
		strings.Contains(joined, "index-1.js") {
		t.Errorf("warnings %v", warnings)
	}
}

// The favicon and social-preview images are dropped, not inlined; the same
// file used by the app's code still is, and code that looks like such a tag stays.
func TestInlineBundleDropsHeadImages(t *testing.T) {
	dir := t.TempDir()
	dist, public := filepath.Join(dir, "dist"), filepath.Join(dir, "public")
	putFile(t, filepath.Join(dist, "index.html"), `<html><head><link rel="icon" type="image/x-icon" href="./logo.png" />
<meta property="og:image" content="./logo.png" /><meta name="twitter:image" content="./logo.png" />
<meta property="og:title" content="T" /><script type="module" src="./a.js"></script></head></html>`)
	putFile(t, filepath.Join(dist, "a.js"), `const img="/logo.png",tag='<link rel="icon" href="x">';`)
	putFile(t, filepath.Join(public, "logo.png"), "\x89PNG\r\n\x1a\n")
	html, _, err := inlineBundle(dist, public)
	if err != nil {
		t.Fatal(err)
	}
	page := string(html)
	if n := strings.Count(page, "data:image/png"); n != 1 {
		t.Errorf("logo inlined %d times, want 1:\n%s", n, page)
	}
	if strings.Contains(page, "og:image") || !strings.Contains(page, "og:title") || !strings.Contains(page, `'<link rel="icon" href="x">'`) {
		t.Error(page)
	}
}

func TestInjectShim(t *testing.T) {
	out := string(injectShim([]byte(`<html><head lang="x"><title>a</title></head></html>`), "v123"))
	if !strings.HasPrefix(out, `<html><head lang="x"><script>`) || !strings.Contains(out, `var VERSION = "v123"`) ||
		strings.Contains(out, mcpAppVersionMark) {
		t.Fatal(out[:200])
	}
	if out := string(injectShim([]byte("<p>x</p>"), "")); !strings.HasPrefix(out, "<script>") {
		t.Fatal(out[:50])
	}
}

// fakeBuild stands in for vite build: it writes dist/index.html from the
// app's src/main.js, or fails when that file says so.
func fakeBuild(t *testing.T, builds *atomic.Int32) {
	saved := mcpAppRunBuild
	mcpAppRunBuild = func(ctx context.Context, root string) ([]byte, error) {
		builds.Add(1)
		if _, err := os.Stat(filepath.Join(root, mcpAppConfig)); err != nil {
			t.Error("wrapper config not written")
		}
		src, err := os.ReadFile(filepath.Join(root, "src", "main.js"))
		if err != nil {
			return nil, err
		}
		if strings.Contains(string(src), "syntax error") {
			return []byte("line1\nERROR: syntax error"), errors.New("exit status 1")
		}
		dist := filepath.Join(root, mcpAppDir, "dist")
		os.MkdirAll(filepath.Join(dist, "assets"), 0755)
		os.WriteFile(filepath.Join(dist, "assets", "a.js"), src, 0644)
		return nil, os.WriteFile(filepath.Join(dist, "index.html"), []byte(`<html><head><script type="module" src="./assets/a.js"></script></head></html>`), 0644)
	}
	savedBundle := mcpBundle
	mcpBundle = &appBundler{}
	t.Cleanup(func() { mcpBundle.stop(); mcpAppRunBuild, mcpBundle = saved, savedBundle })
}

// touch makes path newer than anything built so far.
func touch(t *testing.T, path, content string) {
	t.Helper()
	time.Sleep(20 * time.Millisecond) // strictly newer than anything before
	putFile(t, path, content)
	now := time.Now()
	os.Chtimes(path, now, now)
}

func TestAppBundleEnsure(t *testing.T) {
	app, dir := mcpTestEnv(t)
	var builds atomic.Int32
	fakeBuild(t, &builds)
	putFile(t, filepath.Join(dir, "src", "main.js"), "console.log(1)")

	ctx := context.Background()
	b1 := mcpBundle.ensure(ctx, app)
	if b1.Version == "" || b1.Err != "" || !strings.Contains(string(b1.HTML), "console.log(1)") || builds.Load() != 1 {
		t.Fatalf("%+v builds=%d", b1, builds.Load())
	}
	if data, _ := os.ReadFile(filepath.Join(dir, mcpAppDir, "app.html")); string(data) != string(b1.HTML) {
		t.Error("app.html not written")
	}
	if b := mcpBundle.ensure(ctx, app); b.Version != b1.Version || builds.Load() != 1 {
		t.Fatalf("unchanged tree rebuilt: %d", builds.Load())
	}
	// Output and runtime state do not make it stale.
	touch(t, filepath.Join(dir, "dist", "x"), "x")
	touch(t, filepath.Join(dir, "node_modules", ".vite", "deps"), "x")
	touch(t, filepath.Join(dir, "node_modules", "react", "node_modules", "x", "y.js"), "x")
	os.Chtimes(filepath.Join(dir, "node_modules"), time.Now(), time.Now())
	nm := filepath.Join(dir, "node_modules", "react")
	os.Chtimes(nm, time.Unix(0, 0), time.Unix(0, 0))
	if stale, _ := mcpBundle.stale(app); stale {
		t.Fatal("dist / node_modules/.vite / nested files made it stale")
	}
	// A dependency install does.
	touch(t, filepath.Join(dir, "node_modules", ".package-lock.json"), "{}")
	if stale, _ := mcpBundle.stale(app); !stale {
		t.Fatal(".package-lock.json ignored")
	}
	b2 := mcpBundle.ensure(ctx, app)
	if b2.Version != b1.Version || builds.Load() != 2 {
		t.Fatalf("same output must keep the version: %s %s", b1.Version, b2.Version)
	}

	touch(t, filepath.Join(dir, "src", "main.js"), "console.log(2)")
	b3 := mcpBundle.ensure(ctx, app)
	if b3.Version == b1.Version || !strings.Contains(string(b3.HTML), "console.log(2)") {
		t.Fatal("source change not rebuilt")
	}

	touch(t, filepath.Join(dir, "src", "main.js"), "syntax error")
	b4 := mcpBundle.ensure(ctx, app)
	if b4.Version != b3.Version || !strings.Contains(b4.Err, "ERROR: syntax error") {
		t.Fatalf("a failed build must keep the last good bundle and report: %+v", b4.Err)
	}
	if n := builds.Load(); mcpBundle.ensure(ctx, app) != nil && builds.Load() != n {
		t.Fatal("an unchanged failing tree must not rebuild")
	}
}

func TestMCPAppAffects(t *testing.T) {
	for path, want := range map[string]bool{"src/App.tsx": true, "package.json": true, "node_modules/x/index.js": true,
		"index.html": true, "dist/a.js": false, ".trustant/x": false, "packages/hello/x.py": false, ".git/HEAD": false} {
		if mcpAppAffects(path) != want {
			t.Errorf("%s: want %v", path, want)
		}
	}
	if !strings.HasSuffix(withAppReminder("wrote x", "src/a.ts"), mcpAppReminder) || withAppReminder("wrote x", "packages/a") != "wrote x" {
		t.Error("reminder")
	}
}

func TestAppFetch(t *testing.T) {
	_, dir := mcpTestEnv(t)
	var gotHost, gotBody, gotCT, gotAE string
	ops := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHost, gotCT, gotAE = r.Host, r.Header.Get("Content-Type"), r.Header.Get("X-Accept-Encoding")
		b, _ := io.ReadAll(r.Body)
		gotBody = r.Method + " " + r.URL.RequestURI() + " " + string(b)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Add("X-Multi", "a")
		w.Header().Add("X-Multi", "b")
		w.WriteHeader(201)
		w.Write([]byte{0, 1, 2, 255})
	}))
	defer ops.Close()
	putFile(t, filepath.Join(dir, ".env"), "OPS_HOST="+ops.URL+"\n")

	out, err := appFetch(context.Background(), mcpFetchArgs{Method: "post", Path: "/api/my/hello/world?x=1",
		Headers: map[string]string{"Content-Type": "application/json", "Host": "evil", "Content-Length": "99"},
		Body:    base64.StdEncoding.EncodeToString([]byte(`{"a":1}`))})
	if err != nil {
		t.Fatal(err)
	}
	if gotBody != `POST /api/my/hello/world?x=1 {"a":1}` || gotCT != "application/json" || gotHost != strings.TrimPrefix(ops.URL, "http://") || gotAE != "" {
		t.Errorf("request %q host %q ct %q", gotBody, gotHost, gotCT)
	}
	h := out["headers"].(map[string]string)
	if out["status"] != 201 || out["statusText"] != "Created" || h["x-multi"] != "a, b" || h["content-type"] != "application/json" ||
		out["body"] != base64.StdEncoding.EncodeToString([]byte{0, 1, 2, 255}) {
		t.Errorf("%+v", out)
	}
	// Not an API path: 404, nothing sent.
	gotBody = ""
	if out, err := appFetch(context.Background(), mcpFetchArgs{Path: "/index.html"}); err != nil || out["status"] != 404 || gotBody != "" {
		t.Errorf("non-API path: %v %v %q", out, err, gotBody)
	}
	for _, bad := range []string{"api", "//evil.example/x", "http://evil.example/"} {
		if _, err := appFetch(context.Background(), mcpFetchArgs{Path: bad}); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if _, err := appFetch(context.Background(), mcpFetchArgs{Path: "/api/my/x", Body: "%%%"}); err == nil {
		t.Error("bad base64 accepted")
	}
}

func TestOpsHost(t *testing.T) {
	_, dir := mcpTestEnv(t)
	env := filepath.Join(dir, ".env")
	for content, want := range map[string]string{
		"OPS_APIHOST=http://miniops.me\nOPS_USER=mcpapp\n":                 "http://mcpapp.miniops.me",
		"OPS_APIHOST=https://api.example.com\n":                            "https://mcpapp.api.example.com",
		"OPS_APIHOST=http://miniops.me\nOPSDEV_HOST=http://dev.example/\n": "http://dev.example",
		"OPSDEV_HOST=http://dev.example\nOPS_HOST=http://prod.example\n":   "http://prod.example",
	} {
		putFile(t, env, content)
		if got, err := opsHost(); err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", content, got, err, want)
		}
	}
	putFile(t, env, "X=1\n")
	if _, err := opsHost(); err == nil {
		t.Error("no OPS_APIHOST must be an error")
	}
}

func TestMCPAppToolsAndResource(t *testing.T) {
	_, dir := mcpTestEnv(t)
	var builds atomic.Int32
	fakeBuild(t, &builds)
	putFile(t, filepath.Join(dir, "src", "main.js"), "console.log('hi')")
	cs := connectTestMCP(t)
	ctx := context.Background()

	if !strings.Contains(cs.InitializeResult().Instructions, "app_show") || !cs.InitializeResult().Capabilities.Resources.Subscribe {
		t.Fatal("instructions or subscribe capability")
	}
	metas := map[string]mcp.Meta{}
	for tool, err := range cs.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		metas[tool.Name] = tool.Meta
	}
	ui, _ := metas["app_show"]["ui"].(map[string]any)
	if ui["resourceUri"] != mcpWorkbenchURI || metas["app_show"]["ui/resourceUri"] != mcpWorkbenchURI {
		t.Errorf("app_show meta %v", metas["app_show"])
	}
	for _, name := range []string{"app_fetch", "app_version", "app_bundle", "view_page"} {
		ui, _ := metas[name]["ui"].(map[string]any)
		if v, _ := json.Marshal(ui["visibility"]); string(v) != `["app"]` {
			t.Errorf("%s visibility %s", name, v)
		}
	}

	if text, isErr := callText(t, cs, "app_bundle", nil); !isErr || !strings.Contains(text, "call app_show") {
		t.Errorf("bundle before show: %s", text)
	}
	text, isErr := callText(t, cs, "app_show", nil)
	if isErr || !strings.Contains(text, `"version"`) {
		t.Fatalf("app_show: %s", text)
	}
	page, isErr := callText(t, cs, "view_page", map[string]any{"id": "app"})
	if isErr || !strings.Contains(page, "console.log('hi')") || !strings.Contains(page, "ui/initialize") {
		t.Fatalf("view_page app: %.300s", page)
	}
	if text, _ := callText(t, cs, "app_bundle", nil); text != page {
		t.Error("app_bundle differs from the APP tab")
	}
	// In pieces (offset/next), as the views load it, the same page.
	defer func(n int) { mcpPagePiece = n }(mcpPagePiece)
	mcpPagePiece = 100
	for tool, args := range map[string]map[string]any{"view_page": {"id": "app"}, "app_bundle": nil} {
		if got := piecesOf(t, cs, tool, args); got != page {
			t.Errorf("%s in pieces: %d bytes, want %d", tool, len(got), len(page))
		}
	}
	ver, _ := callText(t, cs, "app_version", nil)
	if !strings.Contains(ver, mcpBundle.snapshot().Version) || !strings.Contains(ver, `"stale": false`) {
		t.Errorf("app_version %s", ver)
	}
	if text, _ := callText(t, cs, "files_write", map[string]any{"path": "src/main.js", "content": "x"}); !strings.Contains(text, mcpAppReminder) {
		t.Errorf("files_write: %s", text)
	}
	if text, _ := callText(t, cs, "app_status", nil); !strings.Contains(text, `"stale": true`) {
		t.Errorf("app_status: %s", text)
	}
}

func TestMCPAppResourceUpdated(t *testing.T) {
	app, dir := mcpTestEnv(t)
	var builds atomic.Int32
	fakeBuild(t, &builds)
	savedPoll, savedSettle := mcpAppPollInterval, mcpAppSettle
	mcpAppPollInterval, mcpAppSettle = 50*time.Millisecond, 0
	t.Cleanup(func() { mcpAppPollInterval, mcpAppSettle = savedPoll, savedSettle })
	t.Cleanup(mcpBundle.stop) // runs first: no watcher reads the globals being restored
	putFile(t, filepath.Join(dir, "src", "main.js"), "v1")

	srv := httptest.NewServer(http.HandlerFunc(handleMCP))
	t.Cleanup(srv.Close)
	updated := make(chan string, 4)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, &mcp.ClientOptions{
		ResourceUpdatedHandler: func(_ context.Context, r *mcp.ResourceUpdatedNotificationRequest) { updated <- r.Params.URI },
	})
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: srv.URL, HTTPClient: &http.Client{Transport: bearerTransport{testMCPToken}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	if err := cs.Subscribe(context.Background(), &mcp.SubscribeParams{URI: mcpWorkbenchURI}); err != nil {
		t.Fatal(err)
	}
	mcpBundle.ensure(context.Background(), app)
	select {
	case <-updated: // first version
	case <-time.After(5 * time.Second):
		t.Fatal("no resources/updated for the first bundle")
	}
	// The watcher rebuilds after an edit made outside the MCP tools.
	touch(t, filepath.Join(dir, "src", "main.js"), "v2")
	select {
	case u := <-updated:
		if u != mcpWorkbenchURI {
			t.Fatal(u)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watcher did not rebuild")
	}
	if !strings.Contains(string(mcpBundle.snapshot().HTML), "v2") {
		t.Fatal("not rebuilt")
	}
}

// piecesOf joins a page fetched piece by piece with offset/next.
func piecesOf(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) string {
	t.Helper()
	var b strings.Builder
	offset, calls := 0, 0
	for {
		a := map[string]any{"offset": offset}
		for k, v := range args {
			a[k] = v
		}
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: a})
		if err != nil || res.IsError {
			t.Fatalf("%s offset %d: %v %v", tool, offset, err, res)
		}
		b.WriteString(res.Content[0].(*mcp.TextContent).Text)
		sc, _ := res.StructuredContent.(map[string]any)
		next, _ := sc["next"].(float64)
		if calls++; next == 0 || calls > 10000 {
			return b.String()
		}
		offset = int(next)
	}
}
