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
	"log"
	"os"
	"strings"
)

// GIT_USER, GIT_EMAIL and GITHUB_TOKEN of main/.env (spec/362-git-env.md): the
// first two are written to the workspace configuration at every start, the
// token logs the managed GitHub account in. The token never stays in the
// server environment, where ops, the agents, the terminal and the user's app
// would inherit it.

// The values .env.dist ships are placeholders, not settings: a .env that still
// holds them must not replace an identity chosen in the Configure page.
const (
	gitEnvTokenPlaceholder = "replace-with-your-token"
	gitEnvUserPlaceholder  = "TrustantUser"
	gitEnvEmailPlaceholder = "noreply@example.com"
)

type gitEnvSettings struct {
	User, Email, Token string
}

var gitEnv gitEnvSettings

// Test seams.
var (
	gitEnvStatus = getManagedGitHubStatus
	gitEnvLogin  = loginManagedGitHubWithToken
)

func captureGitEnv() {
	value := func(name, placeholder string) string {
		v := strings.TrimSpace(os.Getenv(name))
		// loadEnv keeps the quotes of GIT_USER="Ada Lovelace".
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = strings.TrimSpace(v[1 : len(v)-1])
		}
		if v == placeholder {
			return ""
		}
		return v
	}
	gitEnv = gitEnvSettings{
		User:  value("GIT_USER", gitEnvUserPlaceholder),
		Email: value("GIT_EMAIL", gitEnvEmailPlaceholder),
		Token: value("GITHUB_TOKEN", gitEnvTokenPlaceholder),
	}
	os.Unsetenv("GITHUB_TOKEN")
}

// applyGitEnvConfig writes GIT_USER and GIT_EMAIL, each when set, to the
// workspace trustant.json. It reports whether the file was written.
func applyGitEnvConfig() (bool, error) {
	if gitEnv.User == "" && gitEnv.Email == "" {
		return false, nil
	}
	cfg, err := loadWorkspaceConfig()
	if err != nil {
		return false, err
	}
	git := GitConfig{}
	if cfg.Git != nil {
		git = *cfg.Git
	}
	before := git
	if gitEnv.User != "" {
		git.User = gitEnv.User
	}
	if gitEnv.Email != "" {
		git.Email = gitEnv.Email
	}
	if git == before {
		return false, nil
	}
	cfg.Git = &git
	return true, saveWorkspaceConfig(cfg)
}

// loginGitEnv logs the managed GitHub account in with GITHUB_TOKEN, unless one
// is already connected. It returns the line to log, "" when there is no token.
func loginGitEnv(ctx context.Context) string {
	if gitEnv.Token == "" {
		return ""
	}
	if status := gitEnvStatus(ctx); status.Authenticated {
		return "GitHub: already connected as " + status.Login + ", GITHUB_TOKEN not used"
	} else if !status.Available {
		return "GitHub: GITHUB_TOKEN not used: " + status.Error
	}
	status, err := gitEnvLogin(ctx, gitEnv.Token)
	if err != nil {
		return "GitHub: login with GITHUB_TOKEN failed: " + err.Error()
	}
	return "GitHub: logged in as " + status.Login + " with GITHUB_TOKEN"
}

// applyGitEnv is the preflight step. The login runs in the background: the
// network must not delay the start, and a failure is never fatal.
func applyGitEnv() {
	if changed, err := applyGitEnvConfig(); err != nil {
		log.Printf("Warning: GIT_USER/GIT_EMAIL not applied: %v", err)
	} else if changed {
		log.Printf("✓ git identity from .env: %s <%s>", gitEnv.User, gitEnv.Email)
	}
	if gitEnv.Token == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*managedGitHubCommandTimeout)
		defer cancel()
		log.Println(loginGitEnv(ctx))
	}()
}
