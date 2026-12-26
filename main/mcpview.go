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

// The workbench view (spec/22-mcpserver.md §6a, issue #322): one MCP App,
// ui://trustant/workbench.html, with the tabs APP ENV API SQL CACHE
// VECTORDB WEB DATA CODE PUBLISH (Reload before PUBLISH). Every view tool (app_show, app_env, app_publish, db_*,
// bucket_*, app_api, app_code) opens it on its own tab. The shell
// (mcpview-workbench.html) loads each tab's page with the app-only view_page
// tool into a sandboxed srcdoc iframe and plays the MCP Apps host for it,
// relaying its tools/call to the real host.

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	mcpWorkbenchURI = "ui://trustant/workbench.html"
	// mcpViewKey names the tab in a view tool's result (structuredContent and _meta).
	mcpViewKey = "trustant/view"
)

//go:embed mcpview-workbench.html
var mcpViewWorkbench string

//go:embed mcpview-code.html
var mcpViewCode string

//go:embed mcpview-api.html
var mcpViewAPI string

// mcpViewTabs are the workbench tabs, in order, with the tool that opens each.
var mcpViewTabs = []struct{ ID, Title, Tool string }{
	{"app", "App", "app_show"},
	{"env", "Env", "app_env"},
	{"api", "API", "app_api"},
	{"postgres", "SQL", "db_postgres"},
	{"redis", "Cache", "db_redis"},
	{"milvus", "VectorDB", "db_milvus"},
	{"web", "Web", "bucket_web"},
	{"data", "Data", "bucket_data"},
	{"code", "Code", "app_code"},
	{"publish", "Publish", "app_publish"},
}

// mcpHiddenTabsMark is where the shell page lists the tabs it must not show.
const mcpHiddenTabsMark = "window.TRUSTANT_HIDDEN_TABS = [];"

// workbenchPage is the shell page. In hosted mode it has no PUBLISH tab:
// app_publish publishes by itself and the tab's tools are not registered.
func workbenchPage() string {
	if hosted.Enabled {
		return strings.Replace(mcpViewWorkbench, mcpHiddenTabsMark, `window.TRUSTANT_HIDDEN_TABS = ["publish"];`, 1)
	}
	return mcpViewWorkbench
}

// withView marks a view tool's result with the tab the workbench opens on.
// structuredContent always carries it (an error result gets a small one), so
// the shell finds it in ui/notifications/tool-result.
func withView(res *mcp.CallToolResult, tab string) *mcp.CallToolResult {
	if res.Meta == nil {
		res.Meta = mcp.Meta{}
	}
	res.Meta[mcpViewKey] = tab
	sc, ok := res.StructuredContent.(map[string]any)
	if !ok || sc == nil {
		sc = map[string]any{}
		if res.IsError {
			sc["error"] = mcpResultText(res)
		}
	}
	sc["view"] = tab
	res.StructuredContent = sc
	return res
}

func mcpResultText(res *mcp.CallToolResult) string {
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			return t.Text
		}
	}
	return ""
}

// viewPage is the HTML of one tab. The app tab is the current bundle (built
// if needed) or a placeholder whose shim swaps in the bundle once built.
func viewPage(ctx context.Context, id string) (string, error) {
	switch id {
	case "app":
		app := mcpApp()
		if st := mcpInit.snapshot(); st.State != "ready" {
			return string(placeholderPage(mcpAppLabel() + " is not ready yet (" + st.State + "): the view reloads by itself.")), nil
		}
		if b := mcpBundle.ensure(ctx, app); b.Version != "" {
			return string(b.HTML), nil
		} else if b.Err != "" {
			return string(placeholderPage("Building " + app + " failed: " + b.Err)), nil
		}
		return string(placeholderPage("Building " + app + "…")), nil
	case "publish":
		if hosted.Enabled {
			break // no such tab
		}
		return renderView(mcpViewPublish), nil
	case "code":
		return renderView(mcpViewCode), nil
	case "api":
		return renderView(mcpViewAPI), nil
	case "env":
		return renderView(mcpViewEnv), nil
	}
	if b, ok := browserByID(id); ok {
		return b.page(), nil
	}
	return "", fmt.Errorf("unknown view %q", id)
}

type mcpViewPageArgs struct {
	ID     string `json:"id" jsonschema:"the tab: app, env, publish, postgres, redis, milvus, web, data, api or code"`
	Offset *int   `json:"offset,omitempty" jsonschema:"byte offset of the piece to return; omitted: the whole page"`
}

// mcpPagePiece is the most of a page one view_page/app_bundle call returns
// when the caller asks for pieces (offset). An app's bundled page is 0.5-3 MB:
// as one tool result it may exceed what the host relays to a view (Claude
// Desktop showed a blank APP tab), so the views fetch it piece by piece.
var mcpPagePiece = 64 << 10

// pagePiece returns the piece of page at offset: the text (cut on a UTF-8
// boundary), next (the offset of the following piece, 0 after the last),
// total and version (a hash of the page: a piece of another version means
// the page changed meanwhile and the caller starts again).
func pagePiece(page string, offset int) *mcp.CallToolResult {
	if offset < 0 || offset > len(page) {
		return mcpError("offset %d outside the page (%d bytes)", offset, len(page))
	}
	end := offset + mcpPagePiece
	if end >= len(page) {
		end = len(page)
	} else {
		for end > offset && !utf8.RuneStart(page[end]) {
			end--
		}
	}
	next := end
	if end == len(page) {
		next = 0
	}
	sum := sha256.Sum256([]byte(page))
	return &mcp.CallToolResult{
		Content:           []mcp.Content{&mcp.TextContent{Text: page[offset:end]}},
		StructuredContent: map[string]any{"next": next, "total": len(page), "version": hex.EncodeToString(sum[:8])},
	}
}

func registerMCPWorkbenchView(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "view_page", Description: "The page of one workbench tab (for the workbench view).", Meta: appOnly()},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpViewPageArgs) (*mcp.CallToolResult, any, error) {
			page, err := viewPage(ctx, a.ID)
			if err != nil {
				return mcpError("%s", err), nil, nil
			}
			if a.Offset != nil {
				return pagePiece(page, *a.Offset), nil, nil
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: page}}}, nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "app_code",
		Description: "Show the current app's source files to the user in the CODE tab of the Trustant view, where they browse and edit them.",
		Meta:        viewMeta(mcpWorkbenchURI),
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ mcpNoArgs) (*mcp.CallToolResult, any, error) {
		if bad := mcpNotReady(ctx); bad != nil {
			return withView(bad, "code"), nil, nil
		}
		out := map[string]any{"app": mcpApp(), "shown": "the CODE tab is open: the user browses and edits the app's files there"}
		return withView(structuredResult(out), "code"), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "app_api",
		Description: "Show the current app's functions to the user in the API tab of the Trustant view, where they call one with key/value parameters (GET query or POST JSON) and see the response.",
		Meta:        viewMeta(mcpWorkbenchURI),
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ mcpNoArgs) (*mcp.CallToolResult, any, error) {
		if bad := mcpNotReady(ctx); bad != nil {
			return withView(bad, "api"), nil, nil
		}
		out := map[string]any{"app": mcpApp(), "functions": len(actionStatus()), "shown": "the API tab is open: the user calls the app's functions there"}
		return withView(structuredResult(out), "api"), nil, nil
	})

	s.AddResource(viewResource(mcpWorkbenchURI, "workbench-view", "Trustant",
		"The current app in tabs: the app itself, publishing, its PostgreSQL, Redis and Milvus data, its environment variables, its web and data buckets, its functions and its code (MCP App view of app_show, app_env, app_publish, db_*, bucket_*, app_api and app_code).",
		workbenchPage()))
}
