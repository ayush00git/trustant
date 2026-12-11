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

// Data browsers (spec/23-browsers.md, issue #286).
//
// Five single-file HTML views — PostgreSQL, Redis, Milvus, and the Web and
// Data S3 buckets — each served twice from the same page:
//
//   - as an MCP App (ui://trustant/<name>.html) by the /mcp server, where the
//     host relays the view's tools/call to the app-only tools below;
//   - as a workbench Chat tab, where app.html (js/viewhost.js) plays the MCP Apps
//     host and relays tools/call to POST /api/browse/call.
//
// Both paths end in browseCall, so a tool behaves the same in either host.
// Credentials never reach a view: each tool reads the app's service snapshot
// (saveBrowseServices) on the server.

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// browseServicesFile is the per-app snapshot of the service blocks of
	// ~/.ops/config.json, next to the app's private mcp.json.
	browseServicesFile = "services.json"
	// browseCallTimeout bounds one tool call end to end.
	browseCallTimeout = 30 * time.Second
	// browseBodyMax bounds a POST /api/browse/call body (an upload is the
	// largest: browseS3UploadMax of base64 plus the envelope).
	browseBodyMax = 16 << 20
	// browseTextMax: above this a result's text content is a summary, the data
	// travels only as structuredContent (both hosts read that first).
	browseTextMax = 64 << 10
	// browseViewCSP mirrors mcpAppMeta: the view is inline-only and talks to
	// its host through postMessage alone.
	browseViewCSP = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
		"img-src data: blob:; media-src data: blob:; frame-ancestors 'self'; " +
		// Opaque origin however it is opened, even top-level in the address bar.
		"sandbox allow-scripts allow-forms allow-popups allow-downloads"
	browseBucketMark = "__TRUSTANT_BUCKET__"
)

var errBrowseNotLaunched = errors.New("this app has no service configuration yet: launch it once (ops ide login records its services)")

//go:embed mcpview-postgres.html
var mcpViewPostgres string

//go:embed mcpview-redis.html
var mcpViewRedis string

//go:embed mcpview-milvus.html
var mcpViewMilvus string

//go:embed mcpview-bucket.html
var mcpViewBucket string

// browser is one of the five views.
type browser struct {
	ID    string // panel id and view name: postgres, redis, milvus, web, data
	Title string
	Tool  string // the model-visible tool that shows the view
	Desc  string
}

var browsers = []browser{
	{"postgres", "PostgreSQL", "db_postgres", "Browse the current app's PostgreSQL database: schemas, tables, rows and SQL queries."},
	{"redis", "Redis", "db_redis", "Browse the current app's Redis keys (limited to its key prefix) and their values."},
	{"milvus", "Milvus", "db_milvus", "Browse the current app's Milvus vector database: collections, schemas and entities."},
	{"web", "Web", "bucket_web", "Browse the current app's public web (static) S3 bucket: folders, files, previews."},
	{"data", "Data", "bucket_data", "Browse the current app's private data S3 bucket: folders, files, previews."},
}

func browserByID(id string) (browser, bool) {
	for _, b := range browsers {
		if b.ID == id {
			return b, true
		}
	}
	return browser{}, false
}

func (b browser) uri() string { return "ui://trustant/" + b.ID + ".html" }

// page is the view's HTML with the bridge inlined.
func (b browser) page() string {
	var src string
	switch b.ID {
	case "postgres":
		src = mcpViewPostgres
	case "redis":
		src = mcpViewRedis
	case "milvus":
		src = mcpViewMilvus
	default:
		src = strings.ReplaceAll(mcpViewBucket, browseBucketMark, b.ID)
	}
	return renderView(src)
}

// ---------------------------------------------------------------------------
// Per-app service snapshot
// ---------------------------------------------------------------------------

var browseServicesDirOverride string // tests

func browseServicesPath(app string) (string, error) {
	if !namePattern.MatchString(app) {
		return "", fmt.Errorf("invalid app name %q", app)
	}
	if browseServicesDirOverride != "" {
		return filepath.Join(browseServicesDirOverride, app, browseServicesFile), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "trustant", "runtime", app, browseServicesFile), nil
}

// saveBrowseServices records the app's service bindings right after its
// `ops ide login`. ~/.ops/config.json is global and rewritten by every login,
// so reading it later could give another app's database; this snapshot is the
// app's own. Mode 0600, like the private mcp.json beside it.
func saveBrowseServices(app string, cfg *opsConfig) error {
	path, err := browseServicesPath(app)
	if err != nil {
		return err
	}
	return writeJSONAtomic(path, cfg, 0600)
}

func loadBrowseServices(app string) (*opsConfig, error) {
	path, err := browseServicesPath(app)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errBrowseNotLaunched
	}
	if err != nil {
		return nil, err
	}
	var cfg opsConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("unreadable service snapshot: %w", err)
	}
	return &cfg, nil
}

// browseServiceStatus says, per browser, whether its service is configured.
func browseServiceStatus(cfg *opsConfig, err error) map[string]any {
	out := map[string]any{}
	for _, b := range browsers {
		reason := ""
		switch {
		case err != nil:
			reason = err.Error()
		case b.ID == "postgres" && cfg.Postgres.URL == "":
			reason = "PostgreSQL is not enabled for this app"
		case b.ID == "redis":
			if cfg.Redis.Service == "" || cfg.Redis.Port == 0 {
				reason = "Redis is not enabled for this app"
			} else if perr := validRedisPrefix(cfg.Redis.Prefix); perr != nil {
				reason = perr.Error()
			}
		case b.ID == "milvus" && cfg.Milvus.Host == "":
			reason = "Milvus is not enabled for this app"
		case (b.ID == "web" || b.ID == "data") && cfg.S3.Host == "":
			reason = "S3 is not enabled for this app"
		case b.ID == "web" && cfg.S3.Bucket.Static == "":
			reason = "this app has no web bucket"
		case b.ID == "data" && cfg.S3.Bucket.Data == "":
			reason = "this app has no data bucket"
		}
		entry := map[string]any{"configured": reason == "", "title": b.Title}
		if reason != "" {
			entry["reason"] = reason
		}
		out[b.ID] = entry
	}
	return out
}

// ---------------------------------------------------------------------------
// Tool registry
// ---------------------------------------------------------------------------

// browseTool is one data tool. call decodes the JSON arguments itself, so the
// HTTP path and the MCP path (which gets typed arguments) share the handler.
type browseTool struct {
	name   string
	desc   string
	call   func(ctx context.Context, cfg *opsConfig, raw json.RawMessage) (map[string]any, error)
	addMCP func(s *mcp.Server)
}

var (
	browseToolsOnce sync.Once
	browseToolMap   map[string]*browseTool
	browseToolNames []string
)

// defineBrowseTool registers a data tool for both hosts. On /mcp it is
// app-only: the views call it, the model does not see it.
func defineBrowseTool[In any](name, desc string, run func(ctx context.Context, cfg *opsConfig, a In) (map[string]any, error)) {
	t := &browseTool{name: name, desc: desc}
	t.call = func(ctx context.Context, cfg *opsConfig, raw json.RawMessage) (map[string]any, error) {
		var a In
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &a); err != nil {
				return nil, fmt.Errorf("invalid arguments: %w", err)
			}
		}
		return run(ctx, cfg, a)
	}
	t.addMCP = func(s *mcp.Server) {
		mcp.AddTool(s, &mcp.Tool{Name: name, Description: desc, Meta: appOnly()},
			func(ctx context.Context, req *mcp.CallToolRequest, a In) (*mcp.CallToolResult, any, error) {
				raw, _ := json.Marshal(a)
				return browseResultToMCP(browseCall(ctx, mcpApp(), name, raw)), nil, nil
			})
	}
	browseToolMap[name] = t
	browseToolNames = append(browseToolNames, name)
}

func browseTools() map[string]*browseTool {
	browseToolsOnce.Do(func() {
		browseToolMap = map[string]*browseTool{}
		registerBrowseS3Tools()
		registerBrowseRedisTools()
		registerBrowseMilvusTools()
		registerBrowsePostgresTools()
		sort.Strings(browseToolNames)
	})
	return browseToolMap
}

// browseResult is a CallToolResult as JSON, the shape both hosts hand to the
// view's bridge.
type browseResult struct {
	Content           []map[string]string `json:"content"`
	StructuredContent map[string]any      `json:"structuredContent,omitempty"`
	IsError           bool                `json:"isError,omitempty"`
}

func browseErrorResult(err error) *browseResult {
	return &browseResult{Content: []map[string]string{{"type": "text", "text": err.Error()}}, IsError: true}
}

func browseOKResult(name string, out map[string]any) *browseResult {
	data, _ := json.MarshalIndent(out, "", "  ")
	text := string(data)
	if len(text) > browseTextMax {
		text = fmt.Sprintf("%s returned %d bytes of data (in structuredContent).", name, len(data))
	}
	return &browseResult{Content: []map[string]string{{"type": "text", "text": text}}, StructuredContent: out}
}

// browseCall runs one data tool for an app. Errors are tool errors (isError),
// as on MCP: the view shows them.
func browseCall(ctx context.Context, app, name string, raw json.RawMessage) *browseResult {
	tool, ok := browseTools()[name]
	if !ok {
		return browseErrorResult(fmt.Errorf("unknown browser tool %q", name))
	}
	if app == "" {
		return browseErrorResult(errors.New("no current app"))
	}
	cfg, err := loadBrowseServices(app)
	if err != nil {
		return browseErrorResult(err)
	}
	ctx, cancel := context.WithTimeout(ctx, browseCallTimeout)
	defer cancel()
	out, err := tool.call(ctx, cfg, raw)
	if err != nil {
		return browseErrorResult(err)
	}
	return browseOKResult(name, out)
}

func browseResultToMCP(r *browseResult) *mcp.CallToolResult {
	res := &mcp.CallToolResult{IsError: r.IsError}
	for _, c := range r.Content {
		res.Content = append(res.Content, &mcp.TextContent{Text: c["text"]})
	}
	if r.StructuredContent != nil {
		res.StructuredContent = r.StructuredContent
	}
	return res
}

// ---------------------------------------------------------------------------
// HTTP: the workbench host
// ---------------------------------------------------------------------------

// handleBrowse serves /api/browse/{status,view/<id>,call}.
func handleBrowse(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/browse/")
	switch {
	case rest == "status":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		app := r.URL.Query().Get("app")
		cfg, err := loadBrowseServices(app)
		writeJSONStatus(w, http.StatusOK, map[string]any{"app": app, "services": browseServiceStatus(cfg, err)})
	case strings.HasPrefix(rest, "view/"):
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		b, ok := browserByID(strings.TrimPrefix(rest, "view/"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", browseViewCSP)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = io.WriteString(w, b.page())
	case rest == "call":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			App       string          `json:"app"`
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, browseBodyMax)).Decode(&req); err != nil {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "invalid request: " + err.Error()})
			return
		}
		if _, ok := browseTools()[req.Name]; !ok {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("unknown browser tool %q", req.Name)})
			return
		}
		if !namePattern.MatchString(req.App) {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "invalid app name"})
			return
		}
		writeJSONStatus(w, http.StatusOK, browseCall(r.Context(), req.App, req.Name, req.Arguments))
	default:
		http.NotFound(w, r)
	}
}

// ---------------------------------------------------------------------------
// MCP: views and tools
// ---------------------------------------------------------------------------

// registerMCPBrowseTools adds, per browser, a model-visible tool that shows the
// view with a short summary, the view resource, and the app-only data tools.
func registerMCPBrowseTools(s *mcp.Server) {
	tools := browseTools()
	for _, name := range browseToolNames {
		tools[name].addMCP(s)
	}
	for _, b := range browsers {
		b := b
		mcp.AddTool(s, &mcp.Tool{Name: b.Tool, Description: b.Desc + " Shows an interactive browser to the user.", Meta: viewMeta(b.uri())},
			func(ctx context.Context, req *mcp.CallToolRequest, _ mcpNoArgs) (*mcp.CallToolResult, any, error) {
				return browseResultToMCP(browseSummary(ctx, mcpApp(), b)), nil, nil
			})
		s.AddResource(viewResource(b.uri(), b.ID+"-browser", "Trustant "+b.Title+" browser", b.Desc, b.page()))
	}
}

// browseSummary is the view tool's result: enough text for the model to know
// what the user is looking at, without dumping data.
func browseSummary(ctx context.Context, app string, b browser) *browseResult {
	cfg, err := loadBrowseServices(app)
	if err != nil {
		return browseErrorResult(err)
	}
	if st := browseServiceStatus(cfg, nil)[b.ID].(map[string]any); st["configured"] != true {
		return browseErrorResult(errors.New(st["reason"].(string)))
	}
	var r *browseResult
	switch b.ID {
	case "postgres":
		r = browseCall(ctx, app, "pg_schema", nil)
	case "redis":
		r = browseCall(ctx, app, "redis_scan", nil)
	case "milvus":
		r = browseCall(ctx, app, "milvus_collections", nil)
	default:
		raw, _ := json.Marshal(map[string]string{"bucket": b.ID})
		r = browseCall(ctx, app, "s3_list", raw)
	}
	if r.StructuredContent != nil {
		r.StructuredContent["app"] = app
		r.StructuredContent["browser"] = b.Title
	}
	return r
}
