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
	"os"
	"regexp"
	"strings"
	"testing"
)

// The workbench is two icon rails around a panel workspace (spec/3-app.md,
// issue #286). These are the ids the tutorial and the specs address; losing
// one silently breaks a tour step or a documented control.
func TestWorkbenchRailsAndPanels(t *testing.T) {
	body, err := os.ReadFile("web/app.html")
	if err != nil {
		t.Fatalf("read app.html: %s", err)
	}
	src := string(body)

	for _, id := range []string{
		// left rail, in order
		"leftRail", "panelsBtn", "panelsMenu", "terminalBtn",
		"configBtn", "configMenu", "utilsBtn", "utilsMenu", "tutorialBtn", "tutorialMenu",
		// right rail, in order
		"rightRail", "backBtn", "changesBtn", "changesCount", "changesMenu", "saveBtn",
		"changesRevert", "deviceToggle", "routeBtn", "reloadBtn",
		// workspace
		"workspace", "chatPanel", "leftFrame", "appPanel",
		"rightPane", "rightFrame", "terminalPane",
		// Responsive device preview
		"deviceBar", "deviceSelect", "deviceWidth", "deviceHeight", "deviceRotate", "deviceZoom", "deviceHandles",
		// Code tab of the Chat panel and its windows
		"codeView", "codeFilesBtn", "codeThemeBtn", "codeFiles", "newFileBtn", "filesTree", "codeDivider", "codeEditor",
		"codePath", "codeCopyBtn", "codeSaveBtn", "codeMessage", "codeGutter", "codeColors", "codeText",
		"newFileModal", "newFileName", "codeThemeModal", "codeThemeList",
	} {
		if !strings.Contains(src, `id="`+id+`"`) {
			t.Errorf("app.html lost id=%q", id)
		}
	}

	order := func(rail string, ids ...string) {
		start := strings.Index(src, `id="`+rail+`"`)
		last := start
		for _, id := range ids {
			at := strings.Index(src, `id="`+id+`"`)
			if at < last {
				t.Errorf("%s: %s is out of order", rail, id)
			}
			last = at
		}
	}
	order("leftRail", "panelsBtn", "terminalBtn", "configBtn", "utilsBtn", "tutorialBtn")
	order("rightRail", "backBtn", "changesBtn", "devDesktop", "devTablet", "devMobile", "devResponsive", "routeBtn", "reloadBtn")

	// The old top-bar controls are gone, not duplicated.
	for _, gone := range []string{
		`id="topBar"`, `id="sidebarToggleBtn"`, `id="gitStatus"`, `id="utilsRevert"`,
		`id="utilsReload"`, `id="utilsFiles"`, `id="filesModal"`, `id="divider"`,
		`id="filesBtn"`, `id="filesPanel"`, `id="fileWindow"`,
		"toolbar-collapse", "data-collapse",
	} {
		if strings.Contains(src, gone) {
			t.Errorf("app.html still contains %s", gone)
		}
	}

	// The browsers are tabs of the Chat panel, not panels (spec/3-app.md
	// "Chat tabs"): every one is declared in CHAT_TABS, after PANELS.
	for _, id := range []string{"chatTabs", "chatBody"} {
		if !strings.Contains(src, `id="`+id+`"`) {
			t.Errorf("app.html lacks #%s", id)
		}
	}
	tabs := strings.Index(src, "const CHAT_TABS = [")
	panels := strings.Index(src, "const PANELS = [")
	if tabs < 0 || panels < 0 || tabs < panels {
		t.Fatal("app.html must declare PANELS, then CHAT_TABS")
	}
	if strings.Contains(src[panels:tabs], "browser: true") {
		t.Error("a browser is still a panel")
	}
	for _, b := range []string{"'postgres'", "'redis'", "'milvus'", "'web'", "'data'"} {
		if !strings.Contains(src[tabs:], "id: "+b) {
			t.Errorf("CHAT_TABS lacks the %s browser", b)
		}
	}
	// layoutPanels() removes every .wb-divider of the workspace.
	if !strings.Contains(src, `id="codeDivider" class="code-divider"`) {
		t.Error("#codeDivider must not be a .wb-divider")
	}
	// The MCP workbench view's order: chat api sql cache vectordb web data code.
	last := -1
	for _, id := range []string{"chat", "api", "postgres", "redis", "milvus", "web", "data", "code"} {
		i := strings.Index(src[tabs:], "id: '"+id+"'")
		if i < last {
			t.Errorf("CHAT_TABS: %s out of order (chat api postgres redis milvus web data code)", id)
		}
		last = i
	}
	// Scripts that tests/*.test.mjs load on their own.
	for _, js := range []string{"code-highlight", "code-tab", "device-preview"} {
		if !strings.Contains(src, `<script src="js/`+js+`.js"></script>`) {
			t.Errorf("app.html must load js/%s.js", js)
		}
	}

	// Browser panels are hosted by viewhost.js, in a sandbox without
	// allow-same-origin.
	if !strings.Contains(src, `<script src="js/viewhost.js"></script>`) {
		t.Error("app.html must load js/viewhost.js")
	}
	host, err := os.ReadFile("web/js/viewhost.js")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(host), "allow-same-origin") && !strings.Contains(string(host), "Never allow-same-origin") {
		t.Error("the browser views must not run same-origin")
	}
	if !strings.Contains(string(host), "'allow-scripts allow-forms allow-popups allow-downloads'") {
		t.Error("viewhost.js sandbox changed")
	}
	// The panel works on the app the page loaded, never on the NAME cookie,
	// which another tab rewrites (PR #289 review).
	if strings.Contains(string(host), "cookie(") || !strings.Contains(string(host), "app: app,") {
		t.Error("viewhost.js must send the app passed to mount, not the NAME cookie")
	}
	if !strings.Contains(src, "TrustantViewHost.mount(view, t.id, appName)") {
		t.Error("app.html must pass its appName to TrustantViewHost.mount")
	}
}

// Light and dark mode (spec/3-app.md "Theme", issue #286): the toggle sits at
// the end of the left rail, the theme is set before the first paint, and
// the chat and the browsers are told the theme rather than left to follow
// the OS.
func TestWorkbenchTheme(t *testing.T) {
	src := readWebFile(t, "web/app.html")
	css := readWebFile(t, "web/trustant-ui.css")
	host := readWebFile(t, "web/js/viewhost.js")

	left := strings.Index(src, `id="leftRail"`)
	theme := strings.Index(src, `id="themeBtn"`)
	tutorial := strings.Index(src, `id="tutorialBtn"`)
	end := strings.Index(src[left:], "</nav>") + left
	if left < 0 || theme < tutorial || theme > end {
		t.Error("#themeBtn must be the last button of #leftRail")
	}
	head := src[:strings.Index(src, "</head>")]
	if !strings.Contains(head, "localStorage.getItem('trustant-theme')") ||
		!strings.Contains(head, "document.documentElement.dataset.theme") {
		t.Error("the <head> must set data-theme from localStorage before the page paints")
	}
	if _, err := os.Stat("web/trustant-logo-dark.png"); err != nil {
		t.Errorf("the dark logo is missing: %s", err)
	}
	if !strings.Contains(src, `class="wb-logo-dark`) || !strings.Contains(src, `class="wb-logo-light`) {
		t.Error("the top strip must carry both logos")
	}
	// The chat: ?theme= for the first paint, then a message to its origin.
	if !strings.Contains(src, "${leftURL}/?theme=${currentTheme()}") ||
		!strings.Contains(src, "{ type: 'trustant-theme', theme: currentTheme() }, origin") {
		t.Error("app.html must pass the theme to the chat iframe")
	}
	// The tab strip follows the workbench theme, not the OS.
	tabs := css[strings.Index(css, ".wb-tabs {"):strings.Index(css, ".wb-tab {")]
	if strings.Contains(tabs, "prefers-color-scheme") {
		t.Error(".wb-tabs must not follow prefers-color-scheme")
	}
	for _, sel := range []string{`html[data-theme="light"] .wb-tabs`, `html[data-theme="dark"] .wb-tabs`, `html[data-theme="dark"] .nu-rail`, `html[data-theme="dark"] .device-bar`} {
		if !strings.Contains(css, sel) {
			t.Errorf("trustant-ui.css lacks %s", sel)
		}
	}
	// The browsers: theme in the URL, in hostContext, and on change.
	for _, want := range []string{"'?theme=' + theme", "theme: theme }", "ui/notifications/host-context-changed", "setTheme: setTheme"} {
		if !strings.Contains(host, want) {
			t.Errorf("viewhost.js lacks %q", want)
		}
	}
	if !strings.Contains(src, "window.TrustantViewHost.setTheme(t)") {
		t.Error("app.html must forward the theme to the view host")
	}
}

// Every theme offered by the Code tab has its colours, all of them, and no
// block is left without a theme (spec/11-files.md "Themes").
func TestCodeTabThemes(t *testing.T) {
	js := readWebFile(t, "web/js/code-tab.js")
	css := readWebFile(t, "web/trustant-ui.css")

	ids := regexp.MustCompile(`\{ id: '([a-z-]+)', label: '[^']+' \}`).FindAllStringSubmatch(js, -1)
	if len(ids) != 7 || strings.Count(css, "\n[data-code-theme=") != len(ids) {
		t.Fatalf("%d themes in code-tab.js, %d in trustant-ui.css, want 7", len(ids), strings.Count(css, "\n[data-code-theme="))
	}
	used := map[string]bool{}
	for _, m := range regexp.MustCompile(`var\((--ct-[a-z-]+)\)`).FindAllStringSubmatch(css, -1) {
		used[m[1]] = true
	}
	for _, id := range ids {
		_, block, found := strings.Cut(css, `[data-code-theme="`+id[1]+`"] {`)
		if !found {
			t.Errorf("trustant-ui.css lacks the theme %s", id[1])
			continue
		}
		block, _, _ = strings.Cut(block, "}")
		for name := range used {
			if !strings.Contains(block, name+":") {
				t.Errorf("the theme %s lacks %s", id[1], name)
			}
		}
	}
}
