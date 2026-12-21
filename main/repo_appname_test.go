package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An app name whose OpenServerless user already exists belongs to another
// app, possibly of another Trustant on the same cluster: Add App refuses it
// before creating or cloning anything (issue #270).
func TestPostRepoRefusesExistingWhiskUser(t *testing.T) {
	workspace, _ := testSetWorkspaceDirs(t)
	opsLog := fakeAddAppTools(t)

	orig := whiskUserExists
	t.Cleanup(func() { whiskUserExists = orig })
	whiskUserExists = func(name string) bool { return name == "takenapp" }

	rec := postRepo(`{"name":"takenapp","repo":"someone/starter"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "already in use") {
		t.Fatalf("body = %q", rec.Body.String())
	}
	if log, _ := os.ReadFile(opsLog); len(log) > 0 {
		t.Fatalf("ops was called: %s", log)
	}
	if _, err := os.Stat(filepath.Join(workspace, "workspace", "takenapp")); !os.IsNotExist(err) {
		t.Fatalf("workspace folder created: %v", err)
	}
}

// A free name gets a new user, which a failed clone removes again.
func TestPostRepoFreeNameCreatesUser(t *testing.T) {
	testSetWorkspaceDirs(t)
	opsLog := fakeAddAppTools(t)

	orig := whiskUserExists
	t.Cleanup(func() { whiskUserExists = orig })
	whiskUserExists = func(string) bool { return false }

	rec := postRepo(`{"name":"freeapp","repo":"someone/starter"}`)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "Failed to clone") {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	log, _ := os.ReadFile(opsLog)
	if !strings.Contains(string(log), "admin adduser freeapp ") || !strings.Contains(string(log), "admin deleteuser freeapp") {
		t.Fatalf("ops calls:\n%s", log)
	}
}

func postRepo(body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	handlePostRepo(rec, httptest.NewRequest(http.MethodPost, "/api/repo", strings.NewReader(body)))
	return rec
}

// fakeAddAppTools puts fake ops, gh and git first in PATH: ops logs its
// arguments, gh and git fail (no managed GitHub account, no network clone).
// It returns the ops log.
func fakeAddAppTools(t *testing.T) string {
	t.Helper()
	binDir := t.TempDir()
	opsLog := filepath.Join(t.TempDir(), "ops.log")
	files := map[string]string{
		"ops": "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$OPS_LOG\"\n",
		"gh":  "#!/bin/sh\nexit 1\n",
		"git": "#!/bin/sh\necho fake git: no network >&2\nexit 128\n",
	}
	for name, script := range files {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("OPS_LOG", opsLog)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return opsLog
}

// A wiped workspace on a cluster that still has the mcpapp user: init must
// remove that user and create mcpapp again, not fail on the taken name.
func TestMCPAppIsRecreatedOverALeftoverUser(t *testing.T) {
	testSetWorkspaceDirs(t)
	fakeAddAppTools(t)

	origExists, origDelete := whiskUserExists, deleteWhiskUser
	mcpCurrent.mu.Lock()
	origName, origLoaded := mcpCurrent.name, mcpCurrent.loaded
	mcpCurrent.name, mcpCurrent.loaded = "", true
	mcpCurrent.mu.Unlock()
	t.Cleanup(func() {
		whiskUserExists, deleteWhiskUser = origExists, origDelete
		mcpCurrent.mu.Lock()
		mcpCurrent.name, mcpCurrent.loaded = origName, origLoaded
		mcpCurrent.mu.Unlock()
	})
	leftover := true
	whiskUserExists = func(name string) bool { return name == mcpDefaultApp && leftover }
	var deleted []string
	deleteWhiskUser = func(_ context.Context, name string) error {
		deleted = append(deleted, name)
		leftover = false
		return nil
	}

	_, err := ensureMCPCurrentApp(context.Background(), func(string, string) {}, func() bool { return true })
	if len(deleted) != 1 || deleted[0] != mcpDefaultApp {
		t.Fatalf("deleted users = %v, want [%s]", deleted, mcpDefaultApp)
	}
	if err != nil && strings.Contains(err.Error(), "already in use") {
		t.Fatalf("creation still refused the name: %s", err)
	}
	t.Logf("creation after the cleanup: err=%v", err)
}
