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
		"leftRail", "filesBtn", "panelsBtn", "panelsMenu", "terminalBtn",
		"configBtn", "configMenu", "utilsBtn", "utilsMenu", "tutorialBtn", "tutorialMenu",
		// right rail, in order
		"rightRail", "backBtn", "changesBtn", "changesCount", "changesMenu", "saveBtn",
		"changesRevert", "deviceToggle", "routeBtn", "reloadBtn",
		// workspace
		"filesPanel", "filesCloseBtn", "workspace", "chatPanel", "leftFrame", "appPanel",
		"rightPane", "rightFrame", "terminalPane",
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
	order("leftRail", "filesBtn", "panelsBtn", "terminalBtn", "configBtn", "utilsBtn", "tutorialBtn")
	order("rightRail", "backBtn", "changesBtn", "devDesktop", "devTablet", "devMobile", "routeBtn", "reloadBtn")

	// The old top-bar controls are gone, not duplicated.
	for _, gone := range []string{
		`id="topBar"`, `id="sidebarToggleBtn"`, `id="gitStatus"`, `id="utilsRevert"`,
		`id="utilsReload"`, `id="utilsFiles"`, `id="filesModal"`, `id="divider"`,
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
