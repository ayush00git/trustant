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

// mcppush.go is what the apps view does to one app besides choosing it
// (issue #283, spec/22-mcpserver.md §3b): delete it locally, and Git Push it
// to GitHub. Both are app-only tools: a delete is confirmed by the user in the
// view, and the GitHub token is typed there and never reaches the model.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type mcpAppDeleteArgs struct {
	Name string `json:"name" jsonschema:"the app to delete from this machine"`
	Next string `json:"next,omitempty" jsonschema:"the app that becomes current, required when deleting the current app"`
}

type mcpPushStateArgs struct {
	Name string `json:"name"`
}

type mcpGitHubTokenArgs struct {
	Token string `json:"token"`
}

type mcpPushArgs struct {
	Name    string `json:"name"`
	Repo    string `json:"repo" jsonschema:"the GitHub repository, as org/repo"`
	Message string `json:"message,omitempty" jsonschema:"commit message"`
	Create  bool   `json:"create,omitempty" jsonschema:"create the repository on GitHub, private, when it does not exist"`
}

type mcpEnvStateArgs struct {
	Name string `json:"name"`
}

type mcpEnvSetArgs struct {
	Name    string            `json:"name"`
	Choices map[string]string `json:"choices,omitempty" jsonschema:"variable -> the shared variable it takes its value from"`
	Values  map[string]string `json:"values,omitempty" jsonschema:"variable -> the value typed by the user"`
}

// mcpEnvState is the variables an app declares in .env.dist and how each one
// resolves (spec/19-import.md), for the view's form. It never carries a
// value: the form only needs to know which are pending and what they can
// be bound to.
func mcpEnvState(ctx context.Context, name string) (map[string]any, error) {
	if !mcpAppExists(name) {
		return nil, fmt.Errorf("there is no app named %q", name)
	}
	r, err := callAPI(ctx, nil, http.MethodGet, "/api/imports/"+name, nil, false)
	if err != nil {
		return nil, err
	}
	if r.failed() {
		return nil, errors.New(apiErrorText(r))
	}
	var got struct {
		Resolutions []ImportResolution `json:"resolutions"`
	}
	if err := json.Unmarshal(r.Body, &got); err != nil {
		return nil, fmt.Errorf("unexpected variable list: %w", err)
	}
	vars := make([]map[string]any, 0, len(got.Resolutions))
	pending := 0
	for _, v := range got.Resolutions {
		if v.Pending {
			pending++
		}
		matches := v.Matches
		if matches == nil {
			matches = []string{}
		}
		vars = append(vars, map[string]any{"name": v.Name, "pattern": v.Pattern, "matches": matches,
			"source": v.Source, "suggested": v.Suggested, "pending": v.Pending, "has_value": strings.TrimSpace(v.Value) != ""})
	}
	return map[string]any{"name": name, "variables": vars, "pending": pending}, nil
}

// setMCPEnv applies the form's answers (POST /api/imports/<app>, as the
// launch popup does) and, for the current app, runs init again: it failed, or
// would fail, on the variables just set.
func setMCPEnv(ctx context.Context, a mcpEnvSetArgs) (map[string]any, error) {
	if !mcpAppExists(a.Name) {
		return nil, fmt.Errorf("there is no app named %q", a.Name)
	}
	if len(a.Choices) == 0 && len(a.Values) == 0 {
		return nil, errors.New("there is nothing to set")
	}
	r, err := callAPI(ctx, nil, http.MethodPost, "/api/imports/"+a.Name, map[string]any{"choices": a.Choices, "values": a.Values}, false)
	if err != nil {
		return nil, err
	}
	if r.failed() {
		return nil, errors.New(apiErrorText(r))
	}
	if a.Name == mcpApp() {
		mcpInit.reset()
		mcpInit.start()
	}
	return mcpEnvState(ctx, a.Name)
}

const (
	mcpGitHubRepoPage  = 50
	mcpGitHubRepoPages = 4
)

// mcpMarkRepo marks a pushed repository as a Trustant application (test seam).
var mcpMarkRepo = markManagedGitHubRepository

// mcpGitHubRepos is the Trustant applications of the connected GitHub
// account, for "load an application you pushed": of the repositories it can
// see (the 200 most recently updated), those carrying the trustant-app topic,
// which Git Push sets.
func mcpGitHubRepos(ctx context.Context) map[string]any {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(mcpGitHubRepoPages+1)*managedGitHubCommandTimeout)
	defer cancel()
	gh := getManagedGitHubStatus(ctx)
	apps := []githubRepository{}
	out := map[string]any{"available": gh.Available, "authenticated": gh.Authenticated, "login": gh.Login, "topic": managedGitHubAppTopic}
	if gh.Authenticated {
		for page := 1; page <= mcpGitHubRepoPages; page++ {
			repos, err := listManagedGitHubRepositories(ctx, page, mcpGitHubRepoPage)
			if err != nil {
				out["warning"] = err.Error()
				break
			}
			for _, r := range repos {
				if r.trustantApp() {
					r.Topics = nil
					apps = append(apps, r)
				}
			}
			if len(repos) < mcpGitHubRepoPage {
				break
			}
		}
	}
	out["repositories"] = apps
	return out
}

// deleteMCPApp deletes name locally (DELETE /api/repo: its OpenWhisk user,
// repository, checkout and configuration; nothing on GitHub or in production).
// There is always an app to work on: the last usable app cannot be deleted,
// and deleting the current one makes next current first.
func deleteMCPApp(ctx context.Context, name, next string) (map[string]any, error) {
	if !mcpAppExists(name) {
		return nil, fmt.Errorf("there is no app named %q", name)
	}
	if job := mcpPublish.runningJob(); job != "" {
		return nil, fmt.Errorf("a %s is running: delete when it has finished", job)
	}
	apps, err := listMCPApps(ctx)
	if err != nil {
		return nil, err
	}
	others := map[string]bool{}
	for _, a := range apps {
		if a.Name != name && a.Invalid == "" {
			others[a.Name] = true
		}
	}
	if len(others) == 0 {
		return nil, fmt.Errorf("%s is the only application and at least one is required: create another one first", name)
	}
	if name == mcpApp() {
		if next == "" {
			return nil, fmt.Errorf("%s is the current app: choose the app to use next", name)
		}
		if !others[next] {
			return nil, fmt.Errorf("%q cannot be the next current app: choose another existing app", next)
		}
		// First, so its init, deploy login and MCP servers leave the checkout.
		if err := selectMCPApp(next); err != nil {
			return nil, err
		}
	}
	r, err := callAPI(ctx, nil, http.MethodDelete, "/api/repo", map[string]any{"name": name}, false)
	if err != nil {
		return nil, err
	}
	if r.failed() {
		return nil, errors.New(apiErrorText(r))
	}
	return map[string]any{"deleted": name, "current": mcpApp()}, nil
}

// mcpPushState is what the Git Push panel needs: the repository already
// configured and whether Trustant is logged in to GitHub. No secret.
func mcpPushState(ctx context.Context, name string) map[string]any {
	repo := ""
	if cfg, err := loadWorkspaceConfig(); err == nil && cfg.Apps[name] != nil {
		repo = cfg.Apps[name].Production["OPS_REPO"]
	}
	ctx, cancel := context.WithTimeout(ctx, managedGitHubCommandTimeout)
	defer cancel()
	gh := getManagedGitHubStatus(ctx)
	return map[string]any{"name": name, "repo": repo,
		"github": map[string]any{"available": gh.Available, "authenticated": gh.Authenticated, "login": gh.Login},
		"job":    mcpPublish.snapshot(true)}
}

// startMCPPush runs the Git Push job: commit all the changes of the checkout
// into the app's repository (the UI's Save), create the GitHub repository
// (private) when asked and missing, then push it to GitHub.
func startMCPPush(a mcpPushArgs) error {
	if !mcpAppExists(a.Name) {
		return fmt.Errorf("there is no app named %q", a.Name)
	}
	repo := strings.TrimSpace(a.Repo)
	if !repoPattern.MatchString(repo) {
		return errors.New("the repository must be in the format org/repo")
	}
	msg := strings.TrimSpace(a.Message)
	if msg == "" {
		msg = "Saved from MCP"
	}
	return mcpPublish.start(a.Name, "push", func(ctx context.Context, hooks *apiHooks) (*mcpAPIResult, error) {
		// An app never checked out has nothing to commit: its repository is
		// pushed as it is.
		if info, err := os.Stat(filepath.Join(WorkbenchDir, a.Name)); err == nil && info.IsDir() {
			hooks.progress(1, 3, "Committing all the changes...")
			r, err := callAPI(ctx, nil, http.MethodPost, "/api/git/save", map[string]any{"name": a.Name, "message": msg}, false)
			if err != nil || r.failed() {
				return r, err
			}
		}
		if a.Create {
			// Always private; an existing repository is left as it is.
			hooks.progress(2, 3, "Creating github.com/"+repo+" (private) if it does not exist...")
			r, err := callAPI(ctx, nil, http.MethodPost, "/api/github/repos", map[string]any{"repo": repo}, false)
			if err != nil || r.failed() {
				return r, err
			}
		}
		hooks.progress(3, 3, "Pushing to github.com/"+repo+"...")
		r, err := callAPIHooked(ctx, nil, http.MethodPost, "/api/publish/push", map[string]any{"name": a.Name, "repo": repo}, true, hooks)
		if err == nil && !r.failed() {
			// The topic is what lists it under "My application". Not being
			// allowed to set it does not undo a push that worked.
			mctx, cancel := context.WithTimeout(ctx, managedGitHubCommandTimeout)
			if merr := mcpMarkRepo(mctx, repo); merr != nil {
				hooks.output("warning: " + merr.Error() + "; add the topic on GitHub to list it under My application")
			}
			cancel()
		}
		return r, err
	})
}

func registerMCPPushTools(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "app_delete", Description: "Delete an app from this machine (for the apps view).", Meta: appOnly()},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpAppDeleteArgs) (*mcp.CallToolResult, any, error) {
			out, err := deleteMCPApp(ctx, a.Name, a.Next)
			if err != nil {
				return mcpError("%s", err), nil, nil
			}
			return structuredResult(out), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "push_state", Description: "GitHub repository and login state of an app (for the apps view).", Meta: appOnly()},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpPushStateArgs) (*mcp.CallToolResult, any, error) {
			if !mcpAppExists(a.Name) {
				return mcpError("there is no app named %q", a.Name), nil, nil
			}
			return structuredResult(mcpPushState(ctx, a.Name)), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "github_token_set", Description: "Log Trustant in to GitHub with a personal access token (for the apps view).", Meta: appOnly()},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpGitHubTokenArgs) (*mcp.CallToolResult, any, error) {
			r, err := callAPI(ctx, nil, http.MethodPost, "/api/github/token", map[string]any{"token": a.Token}, false)
			if err != nil {
				return nil, nil, err
			}
			if r.failed() {
				return mcpError("%s", apiErrorText(r)), nil, nil
			}
			gh := getManagedGitHubStatus(ctx)
			return structuredResult(map[string]any{"authenticated": gh.Authenticated, "login": gh.Login}), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "github_repos", Description: "The repositories of the connected GitHub account (for the apps view).", Meta: appOnly()},
		func(ctx context.Context, req *mcp.CallToolRequest, _ mcpNoArgs) (*mcp.CallToolResult, any, error) {
			return structuredResult(mcpGitHubRepos(ctx)), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "app_env_state", Description: "The variables an app needs to initialize and which are still missing (for the apps view).", Meta: appOnly()},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpEnvStateArgs) (*mcp.CallToolResult, any, error) {
			out, err := mcpEnvState(ctx, a.Name)
			if err != nil {
				return mcpError("%s", err), nil, nil
			}
			return structuredResult(out), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "app_env_set", Description: "Set the variables an app needs to initialize (for the apps view).", Meta: appOnly()},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpEnvSetArgs) (*mcp.CallToolResult, any, error) {
			out, err := setMCPEnv(ctx, a)
			if err != nil {
				return mcpError("%s", err), nil, nil
			}
			return structuredResult(out), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "app_push", Description: "Start committing an app's changes and pushing it to its GitHub repository (for the apps view).", Meta: appOnly()},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpPushArgs) (*mcp.CallToolResult, any, error) {
			if err := startMCPPush(a); err != nil {
				return mcpError("%s", err), nil, nil
			}
			return structuredResult(mcpPublish.snapshot(true)), nil, nil
		})
}
