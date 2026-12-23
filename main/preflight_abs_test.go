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
	"path/filepath"
	"testing"
)

// A relative WORKSPACE_DIR/WORKBENCH_DIR (.env.dist: data/workspace) is made
// absolute at load, for the server and for its subprocesses.
func TestLoadEnvMakesDirsAbsolute(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := "WORKSPACE_DIR=data/workspace\nWORKBENCH_DIR=data/workbench\n" +
		"OLLAMA_ENDPOINT=http://localhost:11434\n" +
		"AIP_REGISTER_URL=http://localhost:8080/_register\nAIP_BASE_URL=http://localhost:8080/api/v2/\n"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0600); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"WORKSPACE_DIR", "WORKBENCH_DIR", "OLLAMA_ENDPOINT", "AIP_REGISTER_URL", "AIP_BASE_URL", "OPS_SKILLS"} {
		t.Setenv(k, os.Getenv(k))
	}
	// loadEnv sets every configuration variable: put them all back.
	ws, wb, ol, reg, base, skills, status, lic, regolo := WorkspaceDir, WorkbenchDir, OllamaEndpoint, AIPRegisterURL, AIPBaseURL, OpsSkills, StatusURL, EnableLicense, EnableRegolo
	t.Cleanup(func() {
		WorkspaceDir, WorkbenchDir, OllamaEndpoint, AIPRegisterURL, AIPBaseURL, OpsSkills, StatusURL, EnableLicense, EnableRegolo = ws, wb, ol, reg, base, skills, status, lic, regolo
	})
	t.Chdir(dir)

	if err := loadEnv(); err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string][2]string{
		"WORKSPACE_DIR": {WorkspaceDir, os.Getenv("WORKSPACE_DIR")},
		"WORKBENCH_DIR": {WorkbenchDir, os.Getenv("WORKBENCH_DIR")},
	} {
		want := filepath.Join(dir, "data", map[string]string{"WORKSPACE_DIR": "workspace", "WORKBENCH_DIR": "workbench"}[name])
		if got[0] != want || got[1] != want {
			t.Errorf("%s: variable %q, environment %q, want %q", name, got[0], got[1], want)
		}
	}
}
