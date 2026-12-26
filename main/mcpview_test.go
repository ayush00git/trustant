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
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestMCPWorkbenchViewTools: every view tool opens the one workbench view, and
// the old per-view resources are gone.
func TestMCPWorkbenchViewTools(t *testing.T) {
	mcpTestEnv(t)
	cs := connectTestMCP(t)
	tools := map[string]*mcp.Tool{}
	for tl, err := range cs.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		tools[tl.Name] = tl
	}
	for _, tab := range mcpViewTabs {
		tl := tools[tab.Tool]
		if tl == nil {
			t.Fatalf("missing view tool %s", tab.Tool)
		}
		ui, _ := tl.Meta["ui"].(map[string]any)
		if ui == nil || ui["resourceUri"] != mcpWorkbenchURI || tl.Meta["ui/resourceUri"] != mcpWorkbenchURI {
			t.Errorf("%s must open %s: %v", tab.Tool, mcpWorkbenchURI, tl.Meta)
		}
	}
	ui, _ := tools["view_page"].Meta["ui"].(map[string]any)
	if vis, _ := ui["visibility"].([]any); len(vis) != 1 || vis[0] != "app" {
		t.Errorf("view_page must be app-only: %v", tools["view_page"].Meta)
	}

	var uris []string
	for r, err := range cs.Resources(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(r.URI, "ui://") {
			uris = append(uris, r.URI)
		}
	}
	if strings.Join(uris, ",") != mcpAppsURI+","+mcpWorkbenchURI && strings.Join(uris, ",") != mcpWorkbenchURI+","+mcpAppsURI {
		t.Errorf("ui resources must be the apps and workbench views only: %v", uris)
	}
	res, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: mcpWorkbenchURI})
	if err != nil {
		t.Fatal(err)
	}
	page := res.Contents[0].Text
	if !strings.Contains(page, "window.TV") || strings.Contains(page, mcpViewBridgeMark) {
		t.Error("workbench view without the bridge")
	}
	if !strings.Contains(page, mcpHiddenTabsMark) {
		t.Error("the normal view must hide no tab")
	}
	// The shell's tab list is mcpViewTabs, in order.
	var got []string
	for _, m := range regexp.MustCompile(`\{ id: "(\w+)", title: "[^"]+", tool: "(\w+)" \}`).FindAllStringSubmatch(page, -1) {
		got = append(got, m[1]+":"+m[2])
	}
	var want []string
	for _, tab := range mcpViewTabs {
		want = append(want, tab.ID+":"+tab.Tool)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("shell tabs %v, want %v", got, want)
	}
}

// TestMCPWorkbenchViewResults: a view tool's result names its tab, also when
// it is an error (the view still opens there and shows it).
func TestMCPWorkbenchViewResults(t *testing.T) {
	app, _ := mcpTestEnv(t)
	browseTestServices(t, app, &opsConfig{}) // no services: db_postgres answers an error
	cs := connectTestMCP(t)
	for tool, want := range map[string]string{"app_code": "code", "app_api": "api", "db_postgres": "postgres", "app_publish": "publish"} {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool})
		if err != nil {
			t.Fatal(err)
		}
		sc, _ := res.StructuredContent.(map[string]any)
		if sc["view"] != want || res.Meta[mcpViewKey] != want {
			t.Errorf("%s: view %v / %v, want %s", tool, sc["view"], res.Meta[mcpViewKey], want)
		}
		if tool == "db_postgres" && (!res.IsError || sc["error"] == nil) {
			t.Errorf("db_postgres without services must be an error carrying its text: %v", sc)
		}
	}
}

func TestMCPViewPage(t *testing.T) {
	mcpTestEnv(t)
	cs := connectTestMCP(t)
	for _, id := range []string{"publish", "postgres", "redis", "milvus", "web", "data", "api", "code"} {
		page, isErr := callText(t, cs, "view_page", map[string]any{"id": id})
		if isErr || !strings.Contains(page, "window.TV") || strings.Contains(page, mcpViewBridgeMark) {
			t.Errorf("view_page %s: %.200s", id, page)
		}
	}
	if text, isErr := callText(t, cs, "view_page", map[string]any{"id": "nope"}); !isErr || !strings.Contains(text, "unknown view") {
		t.Errorf("unknown view: %s", text)
	}
}

func TestWithView(t *testing.T) {
	res := withView(mcpError("boom"), "app")
	sc := res.StructuredContent.(map[string]any)
	if sc["view"] != "app" || sc["error"] != "boom" || res.Meta[mcpViewKey] != "app" {
		t.Errorf("%v %v", sc, res.Meta)
	}
	res = withView(structuredResult(map[string]any{"x": 1}), "data")
	if sc := res.StructuredContent.(map[string]any); sc["x"] != 1 || sc["view"] != "data" {
		t.Errorf("%v", sc)
	}
}

func TestPagePiece(t *testing.T) {
	defer func(n int) { mcpPagePiece = n }(mcpPagePiece)
	mcpPagePiece = 4
	page := "abcàèìxyz" // multi-byte runes across the piece boundaries
	var got strings.Builder
	offset := 0
	for i := 0; i < 20; i++ {
		res := pagePiece(page, offset)
		text := res.Content[0].(*mcp.TextContent).Text
		if !utf8.ValidString(text) {
			t.Fatalf("piece at %d cuts a rune: %q", offset, text)
		}
		got.WriteString(text)
		sc := res.StructuredContent.(map[string]any)
		if sc["total"] != len(page) || sc["version"] == "" {
			t.Fatalf("piece meta %v", sc)
		}
		if sc["next"] == 0 {
			break
		}
		offset = sc["next"].(int)
	}
	if got.String() != page {
		t.Errorf("pieces join to %q", got.String())
	}
	if res := pagePiece(page, len(page)+1); !res.IsError {
		t.Error("offset past the end must fail")
	}
}
