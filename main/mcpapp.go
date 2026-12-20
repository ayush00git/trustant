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

// The frontend as an MCP App (spec/22-mcpserver.md §6): app_show bundles
// the current app's frontend into one HTML file, served as the ui:// resource an MCP App
// host (Claude) renders; the injected shim routes the app's fetch() through
// app_fetch, which calls the deployed functions directly (no Vite), and
// reloads the view when the bundle version changes.

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	mcpAppMIME         = "text/html;profile=mcp-app"
	mcpAppDir          = ".trustant/mcpapp"
	mcpAppConfig       = ".trustant/vite.mcpapp.config.mjs"
	mcpAppBuildTimeout = 5 * time.Minute
	mcpAppPublicMax    = 2 << 20  // one public/ file inlined at most
	mcpAppPublicTotal  = 10 << 20 // all public/ files inlined at most
	mcpAppFetchMax     = 8 << 20
	mcpAppReminder     = "Frontend changed: call app_show to update the view."
	mcpAppVersionMark  = "__TRUSTANT_BUNDLE_VERSION__"
)

//go:embed mcpapp-shim.js
var mcpAppShim string

//go:embed mcpapp-vite.config.mjs
var mcpAppViteConfig string

// Test seams.
var (
	mcpAppPollInterval = 2 * time.Second
	mcpAppSettle       = time.Second
	mcpAppRunBuild     = runViteBuild
)

// appBundle is the last bundle built for one app. A failed build is kept too,
// so an unchanged tree does not rebuild just to fail again.
type appBundle struct {
	App      string
	Version  string // sha256 prefix of the bundle without the shim
	HTML     []byte
	Sources  time.Time // newest source mtime the build saw
	Err      string
	Warnings []string
	Took     time.Duration
}

type appBundler struct {
	build sync.Mutex // one build at a time
	mu    sync.Mutex
	cur   *appBundle
	bg    bool // a background build is running

	watchMu  sync.Mutex
	watching bool
	quit     chan struct{} // closed by stop
	wg       sync.WaitGroup
}

// stop ends the watcher and waits for background builds (tests).
func (b *appBundler) stop() {
	b.watchMu.Lock()
	if b.quit == nil {
		b.quit = make(chan struct{})
	}
	select {
	case <-b.quit:
	default:
		close(b.quit)
	}
	b.watchMu.Unlock()
	b.wg.Wait()
}

func (b *appBundler) stopped() <-chan struct{} {
	b.watchMu.Lock()
	defer b.watchMu.Unlock()
	if b.quit == nil {
		b.quit = make(chan struct{})
	}
	return b.quit
}

var mcpBundle = &appBundler{}

func (b *appBundler) snapshot() *appBundle {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cur
}

// stale reports whether app's sources are newer than its bundle (or there is
// none) and the newest source time.
func (b *appBundler) stale(app string) (bool, time.Time) {
	newest := newestSource(filepath.Join(WorkbenchDir, app))
	cur := b.snapshot()
	return cur == nil || cur.App != app || newest.After(cur.Sources), newest
}

// ensure returns an up-to-date bundle of app, building it when stale.
func (b *appBundler) ensure(ctx context.Context, app string) *appBundle {
	b.build.Lock()
	defer b.build.Unlock()
	stale, newest := b.stale(app)
	if !stale {
		return b.snapshot()
	}
	start := time.Now()
	next := &appBundle{App: app, Sources: newest}
	html, warnings, err := buildAppBundle(ctx, filepath.Join(WorkbenchDir, app))
	next.Took = time.Since(start).Round(time.Millisecond)
	if err != nil {
		next.Err = err.Error()
		if ctx.Err() != nil { // interrupted, not failed: try again next time
			next.Sources = time.Time{}
		}
	} else {
		sum := sha256.Sum256(html)
		next.Version = hex.EncodeToString(sum[:8])
		next.HTML = injectShim(html, next.Version)
		next.Warnings = warnings
		os.WriteFile(filepath.Join(WorkbenchDir, app, mcpAppDir, "app.html"), next.HTML, 0644)
	}
	b.mu.Lock()
	prev := b.cur
	if next.Err != "" && prev != nil && prev.App == app && prev.Version != "" {
		// Keep showing the last good bundle; report the failure alongside.
		kept := *prev
		kept.Err, kept.Sources, kept.Took = next.Err, next.Sources, next.Took
		next = &kept
	}
	b.cur = next
	b.mu.Unlock()
	if next.Version != "" && (prev == nil || prev.Version != next.Version) {
		notifyAppBundle(ctx)
	}
	return next
}

// refreshInBackground starts a build of a stale bundle without waiting for it.
func (b *appBundler) refreshInBackground(app string) {
	if stale, _ := b.stale(app); !stale {
		return
	}
	b.mu.Lock()
	if b.bg {
		b.mu.Unlock()
		return
	}
	b.bg = true
	b.mu.Unlock()
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		defer func() { b.mu.Lock(); b.bg = false; b.mu.Unlock() }()
		ctx, cancel := context.WithTimeout(context.Background(), mcpAppBuildTimeout)
		defer cancel()
		b.ensure(ctx, app)
	}()
}

// watch rebuilds a shown bundle when its sources change, while any MCP session
// is connected. Started by a resources/subscribe on the app view.
func (b *appBundler) watch() {
	b.watchMu.Lock()
	if b.watching {
		b.watchMu.Unlock()
		return
	}
	b.watching = true
	b.watchMu.Unlock()
	quit, poll, settle := b.stopped(), mcpAppPollInterval, mcpAppSettle
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		defer func() { b.watchMu.Lock(); b.watching = false; b.watchMu.Unlock() }()
		for {
			select {
			case <-quit:
				return
			case <-time.After(poll):
			}
			if !mcpSessionsOpen() {
				return
			}
			cur := b.snapshot()
			app := mcpApp()
			if app == "" || cur == nil || cur.App != app || mcpInit.snapshot().State != "ready" {
				continue // nothing shown yet
			}
			if stale, newest := b.stale(app); stale && time.Since(newest) >= settle {
				b.refreshInBackground(app)
			}
		}
	}()
}

func mcpSessionsOpen() bool {
	if mcpServer == nil {
		return false
	}
	for range mcpServer.Sessions() {
		return true
	}
	return false
}

func notifyAppBundle(ctx context.Context) {
	if mcpServer != nil {
		mcpServer.ResourceUpdated(context.WithoutCancel(ctx), &mcp.ResourceUpdatedNotificationParams{URI: mcpWorkbenchURI})
	}
}

// ---------------------------------------------------------------------------
// Staleness
// ---------------------------------------------------------------------------

// mcpAppSkipped are never walked: outputs, VCS and runtime state. node_modules
// is only skipped below the app root; at the root it is checked shallowly.
var mcpAppSkipped = map[string]bool{".git": true, ".trustant": true, "dist": true, ".acp-data": true, "node_modules": true}

// newestSource is the newest mtime of anything that can change the bundle.
// node_modules is too large to walk: an install shows in .package-lock.json
// and in the mtime of the top-level entries it replaces.
func newestSource(root string) time.Time {
	var newest time.Time
	see := func(t time.Time) {
		if t.After(newest) {
			newest = t
		}
	}
	functions := filepath.Join(root, "packages") // deployed on write, never bundled
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == root {
			return nil // its mtime moves when the build creates .trustant/
		}
		if d.IsDir() && (mcpAppSkipped[d.Name()] || path == functions) {
			return fs.SkipDir
		}
		if info, err := d.Info(); err == nil {
			see(info.ModTime())
		}
		return nil
	})
	nm := filepath.Join(root, "node_modules")
	if info, err := os.Stat(filepath.Join(nm, ".package-lock.json")); err == nil {
		see(info.ModTime())
	}
	if entries, err := os.ReadDir(nm); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue // .vite, .cache: written by the dev server itself
			}
			if info, err := e.Info(); err == nil {
				see(info.ModTime())
			}
		}
	}
	return newest
}

// mcpAppAffects reports whether a files_* change at rel can change the bundle.
func mcpAppAffects(rel string) bool {
	clean := filepath.ToSlash(filepath.Clean(rel))
	first := strings.SplitN(clean, "/", 2)[0]
	switch first {
	case "dist", ".trustant", ".git", "packages", ".acp-data":
		return false
	}
	return true
}

// ---------------------------------------------------------------------------
// Building and inlining
// ---------------------------------------------------------------------------

func runViteBuild(ctx context.Context, root string) ([]byte, error) {
	// An MCP agent has no shell: a package it added to package.json is
	// installed here (no-op while node_modules is fresh).
	if err := ensureFreshNodeModules(ctx, root); err != nil {
		return nil, err
	}
	vite := filepath.Join(root, "node_modules", ".bin", "vite")
	if _, err := os.Stat(vite); err != nil {
		return nil, fmt.Errorf("vite is not installed in the app (node_modules/.bin/vite): npm install failed during init?")
	}
	cmd := exec.CommandContext(ctx, vite, "build", "--config", mcpAppConfig, "--mode", "development")
	cmd.Dir = root
	return cmd.CombinedOutput()
}

// buildAppBundle runs the wrapper build and inlines its output into one page.
func buildAppBundle(ctx context.Context, root string) ([]byte, []string, error) {
	if err := os.MkdirAll(filepath.Join(root, mcpAppDir), 0755); err != nil {
		return nil, nil, err
	}
	if err := os.WriteFile(filepath.Join(root, mcpAppConfig), []byte(mcpAppViteConfig), 0644); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, mcpAppBuildTimeout)
	defer cancel()
	out, err := mcpAppRunBuild(ctx, root)
	if err != nil {
		return nil, nil, fmt.Errorf("vite build failed: %v\n%s", err, tailLines(string(out), 40))
	}
	return inlineBundle(filepath.Join(root, mcpAppDir, "dist"), filepath.Join(root, "public"))
}

func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

var (
	scriptSrcTag  = regexp.MustCompile(`(?is)<script\b([^>]*)\bsrc=["']([^"']+)["']([^>]*)>\s*</script>`)
	stylesheetTag = regexp.MustCompile(`(?is)<link\b[^>]*\brel=["']stylesheet["'][^>]*>`)
	// headOnlyImage: the favicon, the web manifest and the social-preview images.
	// An MCP App view shows none of them, and inlined they can outweigh the app.
	headOnlyImage = regexp.MustCompile(`(?is)<link\b[^>]*\brel=["'](?:shortcut icon|icon|mask-icon|apple-touch-icon(?:-precomposed)?|manifest)["'][^>]*>|` +
		`<meta\b[^>]*\b(?:property|name)=["'](?:og|twitter):image[^"']*["'][^>]*>`)
	modulePreload  = regexp.MustCompile(`(?is)<link\b[^>]*\brel=["']modulepreload["'][^>]*>`)
	hrefAttr       = regexp.MustCompile(`(?is)\bhref=["']([^"']+)["']`)
	typeModuleAttr = regexp.MustCompile(`(?i)\btype=["']module["']`)
	headOpen       = regexp.MustCompile(`(?i)<head\b[^>]*>`)
	closeScript    = regexp.MustCompile(`(?i)</script`)
	closeStyle     = regexp.MustCompile(`(?i)</style`)
)

// localAsset maps a reference in the built index.html to a file in dist, or ""
// for anything external.
func localAsset(dist, ref string) string {
	if strings.HasPrefix(ref, "//") || strings.Contains(ref, ":") {
		return ""
	}
	ref = strings.SplitN(strings.SplitN(ref, "?", 2)[0], "#", 2)[0]
	rel := strings.TrimPrefix(strings.TrimPrefix(ref, "./"), "/")
	p := filepath.Join(dist, filepath.FromSlash(rel))
	if !withinRoot(dist, p) {
		return ""
	}
	return p
}

// inlineBundle puts the built script and stylesheet into index.html and turns
// references to public/ files into data: URIs.
func inlineBundle(dist, public string) ([]byte, []string, error) {
	page, err := os.ReadFile(filepath.Join(dist, "index.html"))
	if err != nil {
		return nil, nil, fmt.Errorf("the build produced no index.html: %v", err)
	}
	used := map[string]bool{"index.html": true}
	var firstErr error
	// Before any code is inlined, so only the page's own tags are dropped.
	head := headOnlyImage.ReplaceAllString(string(page), "")
	html := scriptSrcTag.ReplaceAllStringFunc(head, func(tag string) string {
		m := scriptSrcTag.FindStringSubmatch(tag)
		p := localAsset(dist, m[2])
		if p == "" {
			return tag
		}
		code, err := os.ReadFile(p)
		if err != nil {
			firstErr = err
			return tag
		}
		used[relSlash(dist, p)] = true
		open := "<script>"
		if typeModuleAttr.MatchString(m[1] + m[3]) {
			open = `<script type="module">`
		}
		return open + closeScript.ReplaceAllString(string(code), `<\/script`) + "</script>"
	})
	html = stylesheetTag.ReplaceAllStringFunc(html, func(tag string) string {
		h := hrefAttr.FindStringSubmatch(tag)
		if h == nil {
			return tag
		}
		p := localAsset(dist, h[1])
		if p == "" {
			return tag
		}
		css, err := os.ReadFile(p)
		if err != nil {
			firstErr = err
			return tag
		}
		used[relSlash(dist, p)] = true
		return "<style>" + closeStyle.ReplaceAllString(string(css), `<\/style`) + "</style>"
	})
	html = modulePreload.ReplaceAllString(html, "")
	if firstErr != nil {
		return nil, nil, firstErr
	}
	var warnings []string
	filepath.WalkDir(dist, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !used[relSlash(dist, path)] {
			warnings = append(warnings, "not inlined: "+relSlash(dist, path))
		}
		return nil
	})
	html, more := inlinePublic(html, public)
	return []byte(html), append(warnings, more...), nil
}

func relSlash(root, p string) string {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return p
	}
	return filepath.ToSlash(rel)
}

// inlinePublic replaces quoted "/file", "./file" and url(/file) references to
// files of public/ (copied verbatim by Vite, so never inlined by the build)
// with data: URIs, longest paths first.
func inlinePublic(html, public string) (string, []string) {
	var files []string
	filepath.WalkDir(public, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, relSlash(public, path))
		}
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return len(files[i]) > len(files[j]) })
	var warnings []string
	total := 0
	for _, rel := range files {
		refs := []string{"/" + rel, "./" + rel}
		found := false
		for _, r := range refs {
			for _, q := range []string{`"`, `'`, "`", "(", "url("} {
				if strings.Contains(html, q+r) {
					found = true
				}
			}
		}
		if !found {
			continue
		}
		data, err := os.ReadFile(filepath.Join(public, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		if len(data) > mcpAppPublicMax || total+len(data) > mcpAppPublicTotal {
			warnings = append(warnings, "public/"+rel+" is too large to inline")
			continue
		}
		total += len(data)
		uri := dataURI(rel, data)
		var pairs []string
		for _, r := range refs {
			for _, q := range [][2]string{{`"`, `"`}, {`'`, `'`}, {"`", "`"}, {"(", ")"}} {
				pairs = append(pairs, q[0]+r+q[1], q[0]+uri+q[1])
			}
		}
		html = strings.NewReplacer(pairs...).Replace(html)
	}
	return html, warnings
}

func dataURI(name string, data []byte) string {
	typ := mime.TypeByExtension(filepath.Ext(name))
	if typ == "" {
		typ = http.DetectContentType(data)
	}
	return "data:" + strings.ReplaceAll(typ, " ", "") + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// injectShim puts the shim, carrying version, first in <head>.
func injectShim(html []byte, version string) []byte {
	shim := "<script>" + strings.Replace(mcpAppShim, mcpAppVersionMark, version, 1) + "</script>"
	if loc := headOpen.FindIndex(html); loc != nil {
		var out bytes.Buffer
		out.Write(html[:loc[1]])
		out.WriteString(shim)
		out.Write(html[loc[1]:])
		return out.Bytes()
	}
	return append([]byte(shim), html...)
}

// placeholderPage is shown when there is no bundle yet; its shim reloads it as
// soon as one is built.
func placeholderPage(msg string) []byte {
	page := `<!doctype html><html><head><meta charset="utf-8"><title>Trustant</title></head>` +
		`<body style="font:14px system-ui,sans-serif;padding:24px;color:#374151"><p>` +
		html.EscapeString(msg) + `</p></body></html>`
	return injectShim([]byte(page), "")
}

// ---------------------------------------------------------------------------
// Data kept in the browser
// ---------------------------------------------------------------------------

// The same patterns as check_trustant_frontend.sh and react-mcp's
// validateReactStorage: a write to localStorage/sessionStorage that does not
// name the login (token, session, cached user), or a browser database.
var (
	browserStorageWrite = regexp.MustCompile(`\b(?:local|session)Storage\s*(?:\??\.\s*setItem\s*\(([^()]*)|\.\s*(\w+)\s*=[^=>]|\[([^\]]*)\]\s*=[^=>])`)
	browserLoginData    = regexp.MustCompile(`(?i)token|session|auth|jwt|["'\x60](?:current_?)?(?:user|profile)["'\x60]`)
	browserDatabase     = regexp.MustCompile(`\bindexedDB\s*\.\s*open\s*\(|from\s+["'](?:idb|idb-keyval|dexie|localforage)["']`)
)

const browserStorageAdvice = "keeps data in the browser: store it on the backend. Create functions (openserverless__action_new) " +
	"that use PostgreSQL for what the user creates or edits and Redis for preferences, drafts and cached values, and call them with fetch(). " +
	"Only the login token stays in the browser. Ignore this only if the user asked for an app without a backend."

// browserStorageWarnings lists where the frontend of the app at root keeps
// data in the browser. app_show returns them, for agents with no shell.
func browserStorageWarnings(root string) []string {
	var out []string
	filepath.WalkDir(filepath.Join(root, "src"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == "node_modules" {
				return fs.SkipDir
			}
			return nil
		}
		switch filepath.Ext(path) {
		case ".js", ".jsx", ".ts", ".tsx":
		default:
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		at := -1
		for _, m := range browserStorageWrite.FindAllSubmatchIndex(data, -1) {
			key := ""
			for i := 2; i < len(m); i += 2 {
				if m[i] >= 0 {
					key = string(data[m[i]:m[i+1]])
				}
			}
			if !browserLoginData.MatchString(key) {
				at = m[0]
				break
			}
		}
		if m := browserDatabase.FindIndex(data); m != nil && (at < 0 || m[0] < at) {
			at = m[0]
		}
		if at >= 0 { // one per file is enough
			rel, _ := filepath.Rel(root, path)
			out = append(out, fmt.Sprintf("%s:%d %s", filepath.ToSlash(rel), 1+bytes.Count(data[:at], []byte("\n")), browserStorageAdvice))
		}
		return nil
	})
	return out
}

// ---------------------------------------------------------------------------
// app_fetch
// ---------------------------------------------------------------------------

type mcpFetchArgs struct {
	Method  string            `json:"method,omitempty" jsonschema:"HTTP method (default GET)"`
	Path    string            `json:"path" jsonschema:"path and query, starting with /api/my/"`
	Headers map[string]string `json:"headers,omitempty" jsonschema:"request headers"`
	Body    string            `json:"body,omitempty" jsonschema:"request body, base64"`
}

const mcpAppFetchBodyMax = 10 << 20

// fetchSkipped are hop-by-hop or transport headers net/http sets itself.
// Accept-Encoding is dropped so the transport decompresses the answer.
var fetchSkipped = map[string]bool{"host": true, "connection": true, "content-length": true, "accept-encoding": true,
	"transfer-encoding": true, "content-encoding": true, "keep-alive": true, "upgrade": true, "te": true, "trailer": true,
	"proxy-connection": true, "proxy-authorization": true}

// appFetch sends one request of the app view to the app's deployed functions,
// as the app's vite.config.ts proxy does with no Vite running: /api/my/... goes
// to OPS_HOST (opsHost), with that host as Host (changeOrigin). Any other path
// is a 404, since the page itself is already inlined.
func appFetch(ctx context.Context, a mcpFetchArgs) (map[string]any, error) {
	return appFetchFor(ctx, mcpApp(), a)
}

// appFetchFor is appFetch for any app of the workbench (the Chat panel's API tab).
func appFetchFor(ctx context.Context, app string, a mcpFetchArgs) (map[string]any, error) {
	if !strings.HasPrefix(a.Path, "/") || strings.HasPrefix(a.Path, "//") {
		return nil, fmt.Errorf("path must start with a single /: %q", a.Path)
	}
	method := strings.ToUpper(a.Method)
	if method == "" {
		method = http.MethodGet
	}
	body, err := base64.StdEncoding.DecodeString(a.Body)
	if err != nil {
		return nil, fmt.Errorf("body is not base64: %v", err)
	}
	if len(body) > mcpAppFetchBodyMax {
		return nil, fmt.Errorf("request body larger than %d bytes", mcpAppFetchBodyMax)
	}
	rel, err := url.Parse(a.Path)
	if err != nil || rel.Host != "" || rel.Scheme != "" {
		return nil, fmt.Errorf("invalid path %q", a.Path)
	}
	// Clean first: /api/my/../x would pass the prefix check and resolve to /x.
	if clean := pathpkg.Clean(rel.Path); clean != strings.TrimSuffix(rel.Path, "/") {
		if strings.HasSuffix(rel.Path, "/") && clean != "/" {
			clean += "/"
		}
		rel.Path, rel.RawPath = clean, ""
	}
	if rel.Path != "/api/my" && !strings.HasPrefix(rel.Path, "/api/my/") {
		return map[string]any{"status": http.StatusNotFound, "statusText": "Not Found",
			"headers": map[string]string{"content-type": "text/plain"},
			"body":    base64.StdEncoding.EncodeToString([]byte("not an API path: only /api/my/... is served"))}, nil
	}
	host, err := opsHostFor(app)
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(host + "/")
	if err != nil {
		return nil, fmt.Errorf("invalid OPS_HOST %q", host)
	}
	target := base.ResolveReference(rel)
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), reader)
	if err != nil {
		return nil, err
	}
	for k, v := range a.Headers {
		if !fetchSkipped[strings.ToLower(k)] {
			req.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s is not answering: %v", host, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, mcpAppFetchMax+1))
	if err != nil {
		return nil, err
	}
	if len(data) > mcpAppFetchMax {
		return nil, fmt.Errorf("response larger than %d bytes", mcpAppFetchMax)
	}
	headers := map[string]string{}
	for k, v := range resp.Header {
		if !fetchSkipped[strings.ToLower(k)] {
			headers[strings.ToLower(k)] = strings.Join(v, ", ")
		}
	}
	return map[string]any{
		"status":     resp.StatusCode,
		"statusText": strings.TrimSpace(strings.TrimPrefix(resp.Status, fmt.Sprint(resp.StatusCode))),
		"headers":    headers,
		"body":       base64.StdEncoding.EncodeToString(data),
	}, nil
}

// ---------------------------------------------------------------------------
// Registration
// ---------------------------------------------------------------------------

// withAppReminder tells the agent to show the new version after a change that
// can alter the bundle.
func withAppReminder(msg, rel string) string {
	if mcpAppAffects(rel) {
		return msg + "\n" + mcpAppReminder
	}
	return msg
}

// mcpAppMeta declares the view's CSP: everything is inlined, so images, fonts
// and media arrive as data: (or blob:) URIs. Hosts build img-src/font-src from
// resourceDomains and default to 'none' without it (MCP Inspector 2.x does).
func mcpAppMeta() mcp.Meta {
	return mcp.Meta{"ui": map[string]any{"csp": map[string]any{"resourceDomains": []string{"data:", "blob:"}}}}
}

func appOnly() mcp.Meta { return mcp.Meta{"ui": map[string]any{"visibility": []string{"app"}}} }

func structuredResult(v map[string]any) *mcp.CallToolResult {
	res := mcpText(v)
	res.StructuredContent = v
	return res
}

func bundleStatus(app string) map[string]any {
	stale, _ := mcpBundle.stale(app)
	out := map[string]any{"version": "", "stale": stale}
	if cur := mcpBundle.snapshot(); cur != nil && cur.App == app {
		out["version"] = cur.Version
		if cur.Err != "" {
			out["error"] = cur.Err
		}
	}
	return out
}

type mcpBundleArgs struct {
	Offset *int `json:"offset,omitempty" jsonschema:"byte offset of the piece to return; omitted: the whole page"`
}

func registerMCPAppTools(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "app_show",
		Description: "Show the current app's frontend to the user in the APP tab of the Trustant view. Builds the frontend into one HTML file " +
			"(vite build, everything inlined); the page's fetch() calls to /api/my/... reach the deployed functions through the app_fetch tool. " +
			"Call it again after every change to the frontend (sources, package.json, dependencies) to show the new version. " +
			"Returns the bundle version and size, or the build error.",
		Meta: viewMeta(mcpWorkbenchURI),
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ mcpNoArgs) (*mcp.CallToolResult, any, error) {
		if bad := mcpNotReady(ctx); bad != nil {
			return withView(bad, "app"), nil, nil
		}
		app := mcpApp()
		b := mcpBundle.ensure(ctx, app)
		if b.Version == "" {
			return withView(mcpError("building %s failed:\n%s", app, b.Err), "app"), nil, nil
		}
		out := map[string]any{"app": app, "version": b.Version, "bytes": len(b.HTML), "build_time": b.Took.String(),
			"shown": "the app is displayed in the MCP App view; it reloads by itself when the bundle changes"}
		if w := append(append([]string{}, b.Warnings...), browserStorageWarnings(filepath.Join(WorkbenchDir, app))...); len(w) > 0 {
			out["warnings"] = w
		}
		if b.Err != "" {
			res := mcpText(map[string]any{"app": app, "error": "the latest build failed; showing the previous version " + b.Version, "build_error": b.Err})
			res.IsError = true
			return withView(res, "app"), nil, nil
		}
		return withView(mcpText(out), "app"), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{Name: "app_version", Description: "Version of the current app's bundle (for the app view's live reload).", Meta: appOnly()},
		func(ctx context.Context, req *mcp.CallToolRequest, _ mcpNoArgs) (*mcp.CallToolResult, any, error) {
			// Polled every 2 s by the view: never waits for init.
			app := mcpApp()
			if mcpInit.snapshot().State != "ready" {
				return structuredResult(map[string]any{"app": app, "version": "", "stale": true}), nil, nil
			}
			mcpBundle.refreshInBackground(app)
			out := bundleStatus(app)
			out["app"] = app
			return structuredResult(out), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "app_bundle", Description: "the current app's bundled page (for the app view's live reload).", Meta: appOnly()},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpBundleArgs) (*mcp.CallToolResult, any, error) {
			app := mcpApp()
			cur := mcpBundle.snapshot()
			if cur == nil || cur.App != app || cur.Version == "" {
				return mcpError("no bundle for %s: call app_show", app), nil, nil
			}
			if a.Offset != nil {
				return pagePiece(string(cur.HTML), *a.Offset), nil, nil
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(cur.HTML)}}}, nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "app_fetch", Description: "Send an HTTP request of the app view to the current app's deployed functions, /api/my/... only (its fetch() replacement).", Meta: appOnly()},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpFetchArgs) (*mcp.CallToolResult, any, error) {
			out, err := appFetch(ctx, a)
			if err != nil {
				return mcpError("%s", err), nil, nil
			}
			return structuredResult(out), nil, nil
		})
}

// mcpAppSubscribe starts the bundle watcher when a client subscribes to the
// workbench view (its APP tab); other resources never change, so their
// subscriptions are no-ops.
func mcpAppSubscribe(_ context.Context, req *mcp.SubscribeRequest) error {
	if req.Params != nil && req.Params.URI == mcpWorkbenchURI {
		mcpBundle.watch()
	}
	return nil
}

func mcpAppUnsubscribe(context.Context, *mcp.UnsubscribeRequest) error { return nil }

func init() {
	if !strings.Contains(mcpAppShim, mcpAppVersionMark) {
		log.Fatal("mcpapp-shim.js lost its version mark")
	}
}
