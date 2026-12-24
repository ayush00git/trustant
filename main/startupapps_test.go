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
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func startupAppsDirs(t *testing.T, workbench, workspace []string) {
	t.Helper()
	oldWS, oldWB := WorkspaceDir, WorkbenchDir
	WorkspaceDir, WorkbenchDir = t.TempDir(), t.TempDir()
	t.Cleanup(func() { WorkspaceDir, WorkbenchDir = oldWS, oldWB })
	for _, n := range workspace {
		if err := os.MkdirAll(filepath.Join(WorkspaceDir, "workspace", n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range workbench {
		if err := os.MkdirAll(filepath.Join(WorkbenchDir, n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkbenchAppsAreWorkspaceApps(t *testing.T) {
	startupAppsDirs(t, []string{"zetaapp", "alphaapp", "goneapp", ".cache"}, []string{"alphaapp", "zetaapp", "unlaunched1"})
	if err := os.WriteFile(filepath.Join(WorkbenchDir, "current"), []byte("alphaapp"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, want := workbenchApps(), []string{"alphaapp", "zetaapp"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("workbenchApps() = %v, want %v", got, want)
	}
}

func TestEnsureWorkbenchAccountsGoesOnAfterAFailure(t *testing.T) {
	startupAppsDirs(t, []string{"alphaapp", "betaapp"}, []string{"alphaapp", "betaapp"})
	old := ensureStartupAccount
	t.Cleanup(func() { ensureStartupAccount = old })
	var seen []string
	ensureStartupAccount = func(app, root string, _ *trustantConfig) error {
		seen = append(seen, app+"@"+filepath.Base(root))
		if app == "alphaapp" {
			return errors.New("no cluster")
		}
		return nil
	}
	if failed := ensureWorkbenchAccounts(); failed != 1 {
		t.Errorf("failed = %d, want 1", failed)
	}
	if want := []string{"alphaapp@alphaapp", "betaapp@betaapp"}; !reflect.DeepEqual(seen, want) {
		t.Errorf("checked %v, want %v", seen, want)
	}
}

func TestEnvPasswordStale(t *testing.T) {
	dir := t.TempDir()
	if envPasswordStale(dir, "secret") {
		t.Error("no .env: nothing to update")
	}
	env := filepath.Join(dir, ".env")
	for content, want := range map[string]bool{
		"OPS_USER=a\nOPS_PASSWORD=secret\n": false,
		"OPS_USER=a\nOPS_PASSWORD=other\n":  true,
		"OPS_USER=a\n":                      true,
	} {
		if err := os.WriteFile(env, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := envPasswordStale(dir, "secret"); got != want {
			t.Errorf("envPasswordStale(%q) = %v, want %v", content, got, want)
		}
	}
}
