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

// mcpapps.go is the MCP server's current app (spec/22-mcpserver.md §3a): the
// app every file, action and view tool works on, chosen or created by the
// user in the apps view (ui://trustant/apps.html) and persisted in the
// workspace trustant.json as mcp.current_app.

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// mcpDefaultApp is the current app when none was chosen, or the chosen
	// one was deleted: selected if it exists, created otherwise, so there is
	// always an app and its MCP servers run.
	mcpDefaultApp = "mcpapp"
	mcpAppsURI    = "ui://trustant/apps.html"
	// mcpDefaultStarter is used by app_create without a starter or template.
	mcpDefaultStarter          = "trustable-ai/trureact"
	mcpDefaultStarterTemplates = "trustable-ai/trureact-templates"
	mcpViewBridgeMark          = "<!--TRUSTANT-BRIDGE-->"
)

//go:embed mcpview-bridge.js
var mcpViewBridge string

//go:embed mcpview-apps.html
var mcpViewApps string

// mcpWorkspaceConfig is the "mcp" section of the workspace trustant.json.
type mcpWorkspaceConfig struct {
	CurrentApp string `json:"current_app,omitempty"`
}

type mcpCurrentApp struct {
	mu     sync.Mutex
	loaded bool
	name   string
}

var mcpCurrent = &mcpCurrentApp{}

// mcpApp is the current app, or "" until init made sure of one
// (ensureMCPCurrentApp).
func mcpApp() string {
	c := mcpCurrent
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.loaded {
		c.name, c.loaded = loadMCPCurrentApp(), true
	}
	return c.name
}

// mcpAppExists reports whether name is an app of this workspace.
func mcpAppExists(name string) bool {
	if !namePattern.MatchString(name) {
		return false
	}
	info, err := os.Stat(filepath.Join(WorkspaceDir, "workspace", name))
	return err == nil && info.IsDir()
}

func loadMCPCurrentApp() string {
	if hosted.Enabled {
		if mcpAppExists(hosted.App) {
			return hosted.App
		}
		return ""
	}
	if cfg, err := loadWorkspaceConfig(); err == nil && cfg.MCP != nil && mcpAppExists(cfg.MCP.CurrentApp) {
		return cfg.MCP.CurrentApp
	}
	if mcpAppExists(mcpDefaultApp) {
		return mcpDefaultApp
	}
	return ""
}

// setMCPCurrentApp persists name as the current app and caches it, and
// returns the previous one.
func setMCPCurrentApp(name string) (string, error) {
	cfg, err := loadWorkspaceConfig()
	if err != nil {
		return "", fmt.Errorf("failed to load the configuration: %w", err)
	}
	if cfg.MCP == nil {
		cfg.MCP = &mcpWorkspaceConfig{}
	}
	if cfg.MCP.CurrentApp != name {
		cfg.MCP.CurrentApp = name
		if err := saveWorkspaceConfig(cfg); err != nil {
			return "", fmt.Errorf("failed to save the configuration: %w", err)
		}
	}
	mcpCurrent.mu.Lock()
	prev := mcpCurrent.name
	mcpCurrent.name, mcpCurrent.loaded = name, true
	mcpCurrent.mu.Unlock()
	return prev, nil
}

// deleteWhiskUser removes an OpenServerless user; a var so tests need no ops.
var deleteWhiskUser = func(ctx context.Context, name string) error {
	if out, err := exec.CommandContext(ctx, "ops", "admin", "deleteuser", name).CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ensureMCPCurrentApp makes sure there is a current app, so the MCP server
// always has one to log in to and its proxied MCP servers run: the stored one
// if it still exists, else mcpapp, selected if it exists and created from the
// default starter otherwise. current reports whether this init run still
// counts (an app_select may take over); when it no longer does, nothing is
// persisted and "" is returned.
func ensureMCPCurrentApp(ctx context.Context, progress func(state, msg string), current func() bool) (string, error) {
	if app := mcpApp(); app != "" && mcpAppExists(app) {
		return app, nil
	}
	def := defaultMCPApp()
	if hosted.Enabled {
		if !mcpAppExists(def) {
			progress("creating", "creating "+def+" from "+mcpDefaultStarter)
			if err := createHostedApp(ctx); err != nil {
				return "", fmt.Errorf("cannot create %s: %w", def, err)
			}
		}
	} else if !mcpAppExists(def) {
		// A user left behind by an mcpapp that is gone (a wiped workspace, a
		// rebuilt VM on the same cluster) would make the creation refuse the
		// name: nothing owns it any more, so it is removed first (issue #331).
		if whiskUserExists(def) {
			progress("creating", "removing the leftover "+def+" user")
			if err := deleteWhiskUser(ctx, def); err != nil {
				return "", fmt.Errorf("cannot remove the leftover %s user: %w", def, err)
			}
		}
		progress("creating", "creating "+def+" from "+mcpDefaultStarter)
		body, err := mcpCreateBody(def, "", "")
		if err != nil {
			return "", err
		}
		r, err := callAPI(ctx, nil, http.MethodPost, "/api/repo", body, false)
		if err != nil {
			return "", fmt.Errorf("cannot create %s: %w", def, err)
		}
		if r.failed() || !mcpAppExists(def) {
			return "", fmt.Errorf("cannot create %s: %s", def, apiErrorText(r))
		}
	}
	if !current() {
		return "", nil
	}
	prev, err := setMCPCurrentApp(def)
	if err != nil {
		return "", err
	}
	if prev != def {
		log.Printf("MCP: the current app is now %s", def)
		mcpDeploys.setAuth("")
		notifyAppBundle(ctx)
	}
	return def, nil
}

// selectMCPApp makes name the current app: persisted, then the previous app's
// init, deploy login and proxied MCP servers are dropped and init starts for
// the new one in the background.
func selectMCPApp(name string) error {
	if !mcpAppExists(name) {
		if !namePattern.MatchString(name) {
			return fmt.Errorf("%q cannot be used: %s", name, invalidNameText)
		}
		return fmt.Errorf("there is no app named %q: apps_list shows the apps", name)
	}
	if job := mcpPublish.runningJob(); job != "" && name != mcpApp() {
		// Init of another app logs ops in again, under the running publish.
		return fmt.Errorf("a %s is running: choose another app when publish_status reports it finished", job)
	}
	prev, err := setMCPCurrentApp(name)
	if err != nil {
		return err
	}
	if prev != name {
		mcpInit.reset()
		mcpDeploys.setAuth("")
		mcpProxies.maybeSync()
	}
	mcpInit.start()
	notifyAppBundle(context.Background()) // the app view shows the new app
	return nil
}

// mcpAppEntry is one app of apps_list.
type mcpAppEntry struct {
	Name          string `json:"name"`
	Repo          string `json:"repo"`
	Current       bool   `json:"current"`
	ProductionURL string `json:"production_url,omitempty"`
	// Invalid says why the app cannot be used: a name an older version
	// accepted but namePattern rejects, so every /api handler refuses it.
	Invalid string `json:"invalid,omitempty"`
}

const invalidNameText = "the name is not valid: app names are 6 to 20 letters or digits, starting with a letter"

// productionURL is <scheme>://<user>.<host of apihost>, as the app list shows.
func productionURL(apihost, user string) string {
	u, err := url.Parse(strings.TrimSpace(apihost))
	if err != nil || u.Host == "" || user == "" {
		return ""
	}
	return u.Scheme + "://" + strings.ToLower(user) + "." + u.Host
}

func listMCPApps(ctx context.Context) ([]mcpAppEntry, error) {
	r, err := callAPI(ctx, nil, http.MethodGet, "/api/repo", nil, false)
	if err != nil {
		return nil, err
	}
	if r.failed() {
		return nil, errors.New(strings.Trim(string(r.Body), `"`))
	}
	var apps []Application
	if err := json.Unmarshal(r.Body, &apps); err != nil {
		return nil, fmt.Errorf("unexpected app list: %w", err)
	}
	current := mcpApp()
	out := make([]mcpAppEntry, 0, len(apps))
	for _, a := range apps {
		out = append(out, mcpAppEntry{Name: a.Name, Repo: a.Repo, Current: a.Name == current,
			ProductionURL: productionURL(a.ApiHost, a.OpsUser)})
		if !namePattern.MatchString(a.Name) {
			out[len(out)-1].Invalid = invalidNameText
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

// mcpLoadCatalog is the starter index (test seam).
var mcpLoadCatalog = loadStarters

// mcpCreateBody resolves app_create's starter or template into the body of
// POST /api/repo, as the Add App dialog sends it.
func mcpCreateBody(name, starterArg, templateArg string) (map[string]any, error) {
	if starterArg != "" && templateArg != "" {
		return nil, errors.New("give a starter or a template, not both")
	}
	starters, applications, _ := mcpLoadCatalog()
	if templateArg != "" {
		for _, group := range applications {
			for _, a := range group {
				if strings.EqualFold(a.Name, templateArg) || strings.EqualFold(a.Title, templateArg) || strings.EqualFold(a.Repo, templateArg) {
					return map[string]any{"name": name, "repo": a.Repo}, nil
				}
			}
		}
		return nil, fmt.Errorf("no template %q: apps_list's view, or apps_catalog, lists them", templateArg)
	}
	if starterArg == "" {
		for _, s := range starters {
			if s.Repo == mcpDefaultStarter {
				return map[string]any{"name": name, "repo": s.Repo, "templates": s.Templates}, nil
			}
		}
		return map[string]any{"name": name, "repo": mcpDefaultStarter, "templates": mcpDefaultStarterTemplates}, nil
	}
	for _, s := range starters {
		if mcpHiddenStarter(s.Repo) && (strings.EqualFold(s.Name, starterArg) || strings.EqualFold(s.Repo, starterArg)) {
			return nil, fmt.Errorf("the starter %q needs features the MCP server does not have yet: create it in the Trustant UI", starterArg)
		}
		if strings.EqualFold(s.Name, starterArg) || strings.EqualFold(s.Repo, starterArg) {
			return map[string]any{"name": name, "repo": s.Repo, "templates": s.Templates}, nil
		}
	}
	return nil, fmt.Errorf("no starter %q: apps_list's view, or apps_catalog, lists them", starterArg)
}

// createMCPApp creates an app through /api/repo (without the lifecycle lock:
// /api/repo may take it) and makes it current.
func createMCPApp(ctx context.Context, req *mcp.CallToolRequest, a mcpCreateArgs) (map[string]any, error) {
	if !namePattern.MatchString(a.Name) {
		return nil, errors.New("the name must be 6-20 letters or digits and start with a letter")
	}
	if mcpAppExists(a.Name) {
		return nil, fmt.Errorf("an app named %q already exists: choose another name, or app_select it", a.Name)
	}
	var body map[string]any
	var err error
	if repo := strings.TrimSpace(a.Repo); repo != "" {
		// An application the user pushed (Git Push): cloned as it is, with no
		// notebook templates. A private one needs the GitHub login.
		if a.Starter != "" || a.Template != "" {
			return nil, errors.New("give a repo, a starter or a template, not several")
		}
		if !repoPattern.MatchString(repo) {
			return nil, errors.New("the repository must be in the format org/repo")
		}
		body = map[string]any{"name": a.Name, "repo": repo}
	} else if body, err = mcpCreateBody(a.Name, a.Starter, a.Template); err != nil {
		return nil, err
	}
	r, err := callAPI(ctx, req, http.MethodPost, "/api/repo", body, false)
	if err != nil {
		return nil, err
	}
	if r.failed() {
		return nil, fmt.Errorf("creating %s failed: %s", a.Name, strings.Trim(string(r.Body), `"`))
	}
	out := map[string]any{"created": a.Name, "repo": body["repo"]}
	var created struct {
		Warning    string   `json:"warning"`
		MissingEnv []string `json:"missing_env"`
	}
	if json.Unmarshal(r.Body, &created) == nil {
		if created.Warning != "" {
			out["warning"] = created.Warning
		}
		if len(created.MissingEnv) > 0 {
			out["missing_env"] = created.MissingEnv
			out["note"] = "the app needs these variables: the user sets them in the apps view (apps_list), then it initializes"
		}
	}
	if err := selectMCPApp(a.Name); err != nil {
		return nil, err
	}
	out["current"] = a.Name
	return out, nil
}

// mcpHiddenStarters are not offered from MCP, for now: truchat streams its
// answers, which the MCP app view cannot show yet (a tool call returns one
// result). The Trustant UI still offers them. Remove the entry when streaming
// is implemented.
var mcpHiddenStarters = []string{"trustable-ai/truchat"}

func mcpHiddenStarter(repo string) bool {
	for _, h := range mcpHiddenStarters {
		if strings.EqualFold(repo, h) {
			return true
		}
	}
	return false
}

// defaultStarterFirst puts trureact first, so it is the one the form
// preselects; it is added when the index does not list it (or is unreachable).
func defaultStarterFirst(starters []starter) []starter {
	out := make([]starter, 0, len(starters)+1)
	out = append(out, starter{Name: "React", Repo: mcpDefaultStarter, Templates: mcpDefaultStarterTemplates,
		Description: "The default Trustant starter: a React frontend with OpenServerless functions."})
	for _, s := range starters {
		if strings.EqualFold(s.Repo, mcpDefaultStarter) {
			out[0] = s
			continue
		}
		if mcpHiddenStarter(s.Repo) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// mcpCatalog is apps_catalog: the starters and the template applications,
// grouped, as the Add App dialog shows them.
func mcpCatalog() map[string]any {
	starters, applications, warning := mcpLoadCatalog()
	starters = defaultStarterFirst(starters)
	groups := make([]map[string]any, 0, len(applications))
	for _, name := range sortedKeys(applications) {
		groups = append(groups, map[string]any{"group": name, "applications": applications[name]})
	}
	out := map[string]any{"starters": starters, "templates": groups, "ui_url": currentMCPBase()}
	if warning != "" {
		out["warning"] = warning
	}
	return out
}

// renderView puts the bridge script into a view page.
func renderView(page string) string {
	return strings.Replace(page, mcpViewBridgeMark, "<script>"+mcpViewBridge+"</script>", 1)
}

func viewResource(uri, name, title, desc, page string) (*mcp.Resource, mcp.ResourceHandler) {
	return &mcp.Resource{URI: uri, Name: name, Title: title, Description: desc, MIMEType: mcpAppMIME, Meta: mcpAppMeta()},
		func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: mcpAppMIME, Text: renderView(page), Meta: mcpAppMeta()}}}, nil
		}
}

func viewMeta(uri string) mcp.Meta {
	return mcp.Meta{"ui": map[string]any{"resourceUri": uri}, "ui/resourceUri": uri}
}

type mcpSelectArgs struct {
	Name string `json:"name" jsonschema:"the app to work on, as apps_list shows it"`
}

type mcpCreateArgs struct {
	Name     string `json:"name" jsonschema:"the new app's name: 6-20 letters or digits, starting with a letter"`
	Starter  string `json:"starter,omitempty" jsonschema:"a starter (name or repo) to build a new app from; default trustable-ai/trureact"`
	Template string `json:"template,omitempty" jsonschema:"a template application (name, title or repo) to copy instead of a starter"`
	Repo     string `json:"repo,omitempty" jsonschema:"load an application already pushed to GitHub, as org/repo, instead of a starter or a template"`
}

func registerMCPAppsTools(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "apps_list",
		Description: "List the Trustant apps and show them to the user in a view, where they choose the app to work on or create a new one " +
			"(from a starter, a template or a repository they pushed), delete one or push it to GitHub. Call it first when there is no current app.",
		Meta: viewMeta(mcpAppsURI),
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ mcpNoArgs) (*mcp.CallToolResult, any, error) {
		apps, err := listMCPApps(ctx)
		if err != nil {
			return mcpError("%s", err), nil, nil
		}
		out := map[string]any{"apps": apps, "current": mcpApp()}
		switch {
		case len(apps) == 0:
			out["note"] = "there are no apps yet: the user creates one in the view, or call app_create"
		case mcpApp() == "":
			out["note"] = "no app is current: the user picks one in the view, or call app_select"
		}
		return structuredResult(out), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{Name: "app_select", Description: "Make an existing app the current one: every file, function and view tool works on it from now on."},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpSelectArgs) (*mcp.CallToolResult, any, error) {
			if err := selectMCPApp(a.Name); err != nil {
				return mcpError("%s", err), nil, nil
			}
			return structuredResult(map[string]any{"current": a.Name, "init": mcpInit.snapshot()}), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "app_create",
		Description: "Create a new Trustant app from a starter (default trustable-ai/trureact), by copying a template application, or by loading a repository the user pushed to GitHub, and make it current. " +
			"Prefer apps_list, which lets the user choose in a form."},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpCreateArgs) (*mcp.CallToolResult, any, error) {
			out, err := createMCPApp(ctx, req, a)
			if err != nil {
				return mcpError("%s", err), nil, nil
			}
			return structuredResult(out), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "apps_catalog", Description: "The starters and template applications a new app can start from (for the apps view).", Meta: appOnly()},
		func(context.Context, *mcp.CallToolRequest, mcpNoArgs) (*mcp.CallToolResult, any, error) {
			return structuredResult(mcpCatalog()), nil, nil
		})

	s.AddResource(viewResource(mcpAppsURI, "apps-view", "Trustant apps",
		"The Trustant apps: choose the current app or create a new one (MCP App view of apps_list).", mcpViewApps))
}
