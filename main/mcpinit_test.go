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
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// initSeams replaces the create and steps of init.
func initSeams(t *testing.T, create func(context.Context) error, steps func(context.Context, func(string)) error) {
	t.Helper()
	savedCreate, savedSteps := mcpInitCreate, mcpInitSteps
	mcpInitCreate, mcpInitSteps = create, steps
	t.Cleanup(func() { mcpInitCreate, mcpInitSteps = savedCreate, savedSteps })
}

func TestMCPInitCreatesOnceThenReady(t *testing.T) {
	mcpTestEnv(t)
	mcpInit = newMCPInitializer()
	var creates, steps atomic.Int32
	initSeams(t, func(context.Context) error {
		creates.Add(1)
		return os.MkdirAll(filepath.Join(WorkspaceDir, "workspace", mcpAppName), 0755)
	}, func(_ context.Context, progress func(string)) error {
		steps.Add(1)
		progress("working")
		return nil
	})
	ctx := context.Background()
	if err := mcpInit.ready(ctx); err != nil {
		t.Fatal(err)
	}
	if s := mcpInit.snapshot(); s.State != "ready" || creates.Load() != 1 || steps.Load() != 1 {
		t.Fatalf("%+v creates=%d steps=%d", s, creates.Load(), steps.Load())
	}
	// Ready: no new run. A restart (new initializer) keeps the existing app.
	mcpInit.ready(ctx)
	mcpInit = newMCPInitializer()
	mcpInit.ready(ctx)
	if creates.Load() != 1 || steps.Load() != 2 {
		t.Fatalf("creates=%d steps=%d: an existing mcpapp is kept, the steps rerun", creates.Load(), steps.Load())
	}
}

func TestMCPInitFailureIsRetried(t *testing.T) {
	mcpTestEnv(t)
	mcpInit = newMCPInitializer()
	os.MkdirAll(filepath.Join(WorkspaceDir, "workspace", mcpAppName), 0755)
	var fail atomic.Bool
	fail.Store(true)
	initSeams(t, nil, func(context.Context, func(string)) error {
		if fail.Load() {
			return errors.New("Missing required environment variables: API_KEY")
		}
		return nil
	})
	cs := connectTestMCP(t)
	if out, isErr := callText(t, cs, "files_list", nil); !isErr || !strings.Contains(out, "API_KEY") {
		t.Fatalf("a failed init must be the tool error: %s", out)
	}
	if s := mcpInit.snapshot(); s.State != "failed" {
		t.Fatalf("%+v", s)
	}
	fail.Store(false)
	if out, isErr := callText(t, cs, "files_list", nil); isErr {
		t.Fatalf("the next call must retry init: %s", out)
	}
}

func TestMCPInitAPI(t *testing.T) {
	mcpTestEnv(t)
	mcpInit = newMCPInitializer()
	os.MkdirAll(filepath.Join(WorkspaceDir, "workspace", mcpAppName), 0755)
	release := make(chan struct{})
	initSeams(t, nil, func(context.Context, func(string)) error { <-release; return nil })

	do := func(method, auth string) (int, mcpInitState) {
		req := httptest.NewRequest(method, "/api/v1/init", nil)
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		rec := httptest.NewRecorder()
		handleMCPInit(rec, req)
		var s mcpInitState
		json.Unmarshal(rec.Body.Bytes(), &s)
		return rec.Code, s
	}
	if code, _ := do(http.MethodPost, ""); code != http.StatusUnauthorized {
		t.Fatalf("no bearer: %d", code)
	}
	if code, s := do(http.MethodGet, testMCPToken); code != 200 || s.State != "idle" {
		t.Fatalf("GET before start: %d %+v", code, s)
	}
	if code, s := do(http.MethodPost, testMCPToken); code != http.StatusAccepted || s.State != "initializing" {
		t.Fatalf("POST: %d %+v", code, s)
	}
	do(http.MethodPost, testMCPToken) // joins
	close(release)
	for end := time.Now().Add(5 * time.Second); mcpInit.snapshot().State != "ready"; {
		if time.Now().After(end) {
			t.Fatalf("not ready: %+v", mcpInit.snapshot())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !publicAuthPath("/api/v1/init") {
		t.Fatal("/api/v1/init must bypass the session middleware (bearer-authenticated)")
	}
}

// TestMCPInitStartsNoRuntime guards spec/22-mcpserver.md §3: init never checks
// the Pi model, starts TruACP or the Vite dev server, or makes mcpapp current.
func TestMCPInitStartsNoRuntime(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "mcpinit.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	forbidden := map[string]bool{"piDefaultModel": true, "terminateLeftoverProcesses": true, "writeCurrentApp": true,
		"writePgid": true, "notebookRuntimeEnvironment": true, "writeTrustantPiRuntimeManifest": true,
		"setupServiceToolingFromConfig": true, "handleLaunchGet": true}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Ident:
			if forbidden[x.Name] || x.Name == "truacpPort" || x.Name == "opsdevelPort" {
				t.Errorf("mcpinit.go uses %s (%s)", x.Name, fset.Position(x.Pos()))
			}
		case *ast.BasicLit:
			if strings.Contains(x.Value, "truacp") || strings.Contains(x.Value, `"devel"`) {
				t.Errorf("mcpinit.go mentions %s (%s)", x.Value, fset.Position(x.Pos()))
			}
		}
		return true
	})
}
