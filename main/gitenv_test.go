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
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setGitEnv(t *testing.T, user, email, token string) {
	t.Helper()
	old := gitEnv
	t.Cleanup(func() { gitEnv = old })
	t.Setenv("GIT_USER", user)
	t.Setenv("GIT_EMAIL", email)
	t.Setenv("GITHUB_TOKEN", token)
	captureGitEnv()
}

func TestGitEnvTokenLeavesTheServerEnvironment(t *testing.T) {
	setGitEnv(t, " Ada ", "ada@example.com", " ghp_secret ")
	if _, set := os.LookupEnv("GITHUB_TOKEN"); set {
		t.Error("GITHUB_TOKEN is still in the server environment")
	}
	if gitEnv != (gitEnvSettings{User: "Ada", Email: "ada@example.com", Token: "ghp_secret"}) {
		t.Errorf("captured %+v", gitEnv)
	}
	// Quotes around a value are not part of it.
	setGitEnv(t, `"Ada Lovelace"`, `'ada@example.com'`, `"ghp_secret"`)
	if gitEnv != (gitEnvSettings{User: "Ada Lovelace", Email: "ada@example.com", Token: "ghp_secret"}) {
		t.Errorf("quoted values captured as %+v", gitEnv)
	}
	// The values .env.dist ships are placeholders, not settings.
	setGitEnv(t, gitEnvUserPlaceholder, gitEnvEmailPlaceholder, gitEnvTokenPlaceholder)
	if gitEnv != (gitEnvSettings{}) {
		t.Errorf("placeholders were taken as values: %+v", gitEnv)
	}
	dist, err := os.ReadFile(".env.dist")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"GIT_USER=" + gitEnvUserPlaceholder, "GIT_EMAIL=" + gitEnvEmailPlaceholder, "GITHUB_TOKEN=" + gitEnvTokenPlaceholder} {
		if !strings.Contains(string(dist), line+"\n") {
			t.Errorf(".env.dist must ship %s", line)
		}
	}
}

func TestGitEnvUpdatesTheWorkspaceConfig(t *testing.T) {
	oldDir := WorkspaceDir
	WorkspaceDir = t.TempDir()
	t.Cleanup(func() { WorkspaceDir = oldDir })
	path := filepath.Join(WorkspaceDir, "trustant.json")
	saved := func() *GitConfig {
		t.Helper()
		cfg, err := loadWorkspaceConfig()
		if err != nil {
			t.Fatal(err)
		}
		return cfg.Git
	}

	// Nothing set: nothing written.
	setGitEnv(t, "", "", "")
	if changed, err := applyGitEnvConfig(); changed || err != nil {
		t.Fatalf("nothing set: changed=%v err=%v", changed, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("trustant.json written with nothing set")
	}

	// Both set: both written, the rest of the file kept.
	if err := saveWorkspaceConfig(&trustantConfig{Provider: "private", Git: &GitConfig{User: "Old", Email: "old@example.com"}}); err != nil {
		t.Fatal(err)
	}
	setGitEnv(t, "Ada", "ada@example.com", "")
	if changed, err := applyGitEnvConfig(); !changed || err != nil {
		t.Fatalf("both set: changed=%v err=%v", changed, err)
	}
	if g := saved(); g == nil || *g != (GitConfig{User: "Ada", Email: "ada@example.com"}) {
		t.Fatalf("saved %+v", g)
	}
	if cfg, _ := loadWorkspaceConfig(); cfg.Provider != "private" {
		t.Errorf("the provider was lost: %q", cfg.Provider)
	}

	// Unchanged: not written again.
	if changed, err := applyGitEnvConfig(); changed || err != nil {
		t.Fatalf("unchanged: changed=%v err=%v", changed, err)
	}

	// One field only: the other is kept.
	setGitEnv(t, "", "new@example.com", "")
	if changed, err := applyGitEnvConfig(); !changed || err != nil {
		t.Fatalf("email only: changed=%v err=%v", changed, err)
	}
	if g := saved(); g == nil || *g != (GitConfig{User: "Ada", Email: "new@example.com"}) {
		t.Fatalf("saved %+v", g)
	}
}

func TestGitEnvLogsInOnlyWhenNeeded(t *testing.T) {
	oldStatus, oldLogin := gitEnvStatus, gitEnvLogin
	t.Cleanup(func() { gitEnvStatus, gitEnvLogin = oldStatus, oldLogin })
	status := githubAccountStatus{Available: true}
	var got []string
	var loginErr error
	gitEnvStatus = func(context.Context) githubAccountStatus { return status }
	gitEnvLogin = func(_ context.Context, token string) (githubAccountStatus, error) {
		got = append(got, token)
		return githubAccountStatus{Authenticated: true, Login: "ada"}, loginErr
	}
	ctx := context.Background()

	setGitEnv(t, "", "", "")
	if line := loginGitEnv(ctx); line != "" || len(got) != 0 {
		t.Errorf("no token: %q %v", line, got)
	}

	setGitEnv(t, "", "", "ghp_secret")
	line := loginGitEnv(ctx)
	if len(got) != 1 || got[0] != "ghp_secret" || line != "GitHub: logged in as ada with GITHUB_TOKEN" {
		t.Errorf("login: %q %v", line, got)
	}

	loginErr = errors.New("rejected")
	if line := loginGitEnv(ctx); !strings.Contains(line, "failed: rejected") || strings.Contains(line, "ghp_secret") {
		t.Errorf("failure: %q", line)
	}

	// Already connected, or no gh: the token is not used.
	got, status = nil, githubAccountStatus{Available: true, Authenticated: true, Login: "bob"}
	if line := loginGitEnv(ctx); len(got) != 0 || !strings.Contains(line, "already connected as bob") {
		t.Errorf("connected: %q %v", line, got)
	}
	status = githubAccountStatus{Error: "GitHub CLI is not available"}
	if line := loginGitEnv(ctx); len(got) != 0 || !strings.Contains(line, "GitHub CLI is not available") {
		t.Errorf("no gh: %q %v", line, got)
	}
}
