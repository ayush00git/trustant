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
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// The checker script and app_show agree on what is app data in the browser.
func TestBrowserStorage(t *testing.T) {
	for name, c := range map[string]struct {
		src  string
		line string // "" : accepted
	}{
		"todo in localStorage": {"const KEY = 'todo.v1';\nlocalStorage.setItem(KEY, JSON.stringify(tasks));\n", ":2"},
		"split over lines":     {"localStorage.setItem(\n  'tasks',\n  x)\n", ":1"},
		"sessionStorage draft": {"sessionStorage.setItem('draft', text);\n", ":1"},
		"property":             {"localStorage.theme = 'dark';\n", ":1"},
		"indexedDB":            {"const r = indexedDB.open('notes');\n", ":1"},
		"dexie":                {"import Dexie from 'dexie';\n", ":1"},
		"token":                {"localStorage.setItem('session_token', v);\nlocalStorage.setItem(TOKEN_KEY, v);\n", ""},
		"cached user":          {"localStorage.setItem('user', JSON.stringify(me));\n", ""},
		"comparison":           {"if (localStorage.theme === 'dark') x();\n", ""},
		"backend":              {"fetch('/api/my/v1/tasks');\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			putFile(t, filepath.Join(dir, "src", "App.tsx"), c.src)
			warned := browserStorageWarnings(dir)
			out, err := exec.Command("bash", "check_trustant_frontend.sh", dir).CombinedOutput()
			if c.line == "" {
				if len(warned) != 0 || err != nil {
					t.Fatalf("must be accepted: %v, %s", warned, out)
				}
				return
			}
			if len(warned) != 1 || !strings.HasPrefix(warned[0], "src/App.tsx"+c.line+" ") {
				t.Errorf("app_show: %v", warned)
			}
			if err == nil || !strings.Contains(string(out), "src/App.tsx"+c.line+":") || !strings.Contains(string(out), "PostgreSQL") {
				t.Errorf("checker: %s", out)
			}
		})
	}
}

func TestAppShowWarnsAboutBrowserStorage(t *testing.T) {
	_, dir := mcpTestEnv(t)
	var builds atomic.Int32
	fakeBuild(t, &builds)
	putFile(t, filepath.Join(dir, "src", "main.js"), "localStorage.setItem('tasks', x)")
	cs := connectTestMCP(t)
	if text, isErr := callText(t, cs, "app_show", nil); isErr || !strings.Contains(text, "src/main.js:1 keeps data in the browser") {
		t.Errorf("app_show: %s", text)
	}
}

// Every text an agent may start from requires a backend.
func TestInstructionsRequireBackend(t *testing.T) {
	for name, text := range map[string]string{
		"mcp": mcpInstructions(), "instructions": openserverlessInstructionsMd,
		"contract": openserverlessContractMd, "agents": appAgentsMd,
	} {
		flat := strings.Join(strings.Fields(text), " ")
		for _, want := range []string{"never build it as a frontend alone", "Use PostgreSQL", "IndexedDB", "Use Redis", "`localStorage`", "explicitly asks for an app without one"} {
			if !strings.Contains(strings.ReplaceAll(flat, "`", ""), strings.ReplaceAll(want, "`", "")) {
				t.Errorf("%s lacks %q", name, want)
			}
		}
	}
}
