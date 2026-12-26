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

// mcpdeploy.go: one function, one deploy (spec/22-mcpserver.md §5). There is
// no `ops ide devel` watcher for the current app, so a files_write under packages/
// deploys that action alone with `ops ide deploy packages/<pkg>/<name>`.

import (
	"context"
	"encoding/base64"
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
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const mcpDeploysFile = ".trustant/deploys.json"

// Test seams.
var (
	mcpOpsCommand = "ops"
	wskpropsPath  = func() string {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, ".wskprops")
	}
	mcpLoginForApp = opsLoginForApp
)

// ---------------------------------------------------------------------------
// Paths to actions
// ---------------------------------------------------------------------------

// actionTarget is what a change under packages/ deploys.
type actionTarget struct {
	Package string // the package, for a package .env change
	Action  string // packages/<pkg>/<name>[.ext], the file or directory
}

// actionFor maps a workbench-relative path to the action it belongs to.
//   - packages/<pkg>/<name>.<ext>     → that single-file action
//   - packages/<pkg>/<name>/...       → the multi-file action <name>
//   - packages/<pkg>/.env             → every action of <pkg>
//   - packages/.env                   → every action (Package "*")
//
// Anything else (outside packages/, dot files of a package) is no action.
func actionFor(rel string) (actionTarget, bool) {
	clean := filepath.ToSlash(filepath.Clean(rel))
	parts := strings.Split(clean, "/")
	if len(parts) < 2 || parts[0] != "packages" {
		return actionTarget{}, false
	}
	if len(parts) == 2 {
		if parts[1] == ".env" {
			return actionTarget{Package: "*"}, true
		}
		return actionTarget{}, false
	}
	pkg, name := parts[1], parts[2]
	if strings.HasPrefix(pkg, ".") {
		return actionTarget{}, false
	}
	if len(parts) == 3 && name == ".env" {
		return actionTarget{Package: pkg}, true
	}
	if strings.HasPrefix(name, ".") || (len(parts) == 3 && strings.HasSuffix(name, ".zip")) {
		return actionTarget{}, false // a build zip is not an action
	}
	return actionTarget{Action: "packages/" + pkg + "/" + name}, true
}

// actionName is <pkg>/<name> without the file extension, as it is deployed.
func actionName(action string) string {
	rest := strings.TrimPrefix(action, "packages/")
	pkg, name, _ := strings.Cut(rest, "/")
	if i := strings.Index(name, "."); i > 0 {
		name = name[:i]
	}
	return pkg + "/" + name
}

// listActions returns every action of the app (packages/<pkg>/<name>[.ext]),
// sorted; pkg "*" lists all packages.
func listActionsIn(root, pkg string) []string {
	var out []string
	pkgs, _ := os.ReadDir(filepath.Join(root, "packages"))
	for _, p := range pkgs {
		if !p.IsDir() || strings.HasPrefix(p.Name(), ".") || (pkg != "*" && p.Name() != pkg) {
			continue
		}
		entries, _ := os.ReadDir(filepath.Join(root, "packages", p.Name()))
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") || isBuildZip(e) {
				continue
			}
			out = append(out, "packages/"+p.Name()+"/"+e.Name())
		}
	}
	sort.Strings(out)
	return out
}

func listActions(root string) []string { return listActionsIn(root, "*") }

// isBuildZip: packages/<pkg>/<name>.zip is what ops ide deploy builds from the
// folder <name>/ (gitignored), not an action. Its own scanner never deploys
// one, but `ops ide deploy <the zip>` does, so listing a zip left behind by a
// deleted folder would bring the deleted action back.
func isBuildZip(e os.DirEntry) bool {
	return !e.IsDir() && strings.HasSuffix(e.Name(), ".zip")
}

// ---------------------------------------------------------------------------
// Running ops as the current app
// ---------------------------------------------------------------------------

type deployRecord struct {
	Deployed time.Time `json:"deployed"`
	Source   time.Time `json:"source"`
}

type mcpDeployer struct {
	mu   sync.Mutex // one deploy at a time; guards auth
	auth string     // the current app's AUTH after its login
}

var mcpDeploys = &mcpDeployer{}

func (d *mcpDeployer) setAuth(auth string) {
	d.mu.Lock()
	d.auth = auth
	d.mu.Unlock()
}

// currentOpsAuth is the AUTH ops is logged in with (~/.wskprops).
func currentOpsAuth() string {
	data, err := os.ReadFile(wskpropsPath())
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "AUTH="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// runOps runs ops in the current app's workbench, pinned
// with AUTH_CHECK to the current app's own user so it never deploys into another one.
func runOps(ctx context.Context, root, auth string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, mcpOpsCommand, args...)
	cmd.Dir = root
	cmd.Env = os.Environ()
	if auth != "" {
		cmd.Env = append(cmd.Env, "AUTH_CHECK="+auth)
	}
	out, err := cmd.CombinedOutput()
	text := string(out)
	// ops ide deploy <action> reports a missing action with ❌ and exit 0.
	if err == nil && strings.Contains(text, "❌") {
		err = errors.New("ops reported an error")
	}
	return text, err
}

// asMCPApp runs fn with ops logged in as the current app, holding the lifecycle lock;
// when it had to log in, the login of the app open in the UI is restored.
func (d *mcpDeployer) asMCPApp(fn func() (string, error)) (string, error) {
	// A publish logs ops into production without the lifecycle lock: logging
	// back in here would send the rest of its deploy to the development user.
	if job := mcpPublish.runningJob(); job != "" {
		return "", fmt.Errorf("a %s is running: functions cannot be deployed until publish_status reports it finished", job)
	}
	return d.loggedIn("MCP deploy", fn)
}

// loggedIn is asMCPApp without the publish check, for the hosted publish job
// itself (hosted.go).
func (d *mcpDeployer) loggedIn(operation string, fn func() (string, error)) (string, error) {
	unlock := lockRuntimeLifecycle(operation)
	defer unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.auth == "" || currentOpsAuth() != d.auth {
		if err := mcpLoginForApp(mcpApp(), false); err != nil {
			return "", err
		}
		d.auth = currentOpsAuth()
		defer restoreUILogin()
	}
	return fn()
}

// deploy deploys one action, or every action of a package.
func (d *mcpDeployer) deploy(ctx context.Context, t actionTarget) (string, error) {
	root := mcpAppRoot()
	actions := []string{t.Action}
	if t.Action == "" {
		actions = listActionsIn(root, t.Package)
	}
	if len(actions) == 0 {
		return "no actions to deploy", nil
	}
	return d.asMCPApp(func() (string, error) {
		var report []string
		for _, a := range actions {
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(a))); err != nil {
				continue // deleted meanwhile
			}
			out, err := runOps(ctx, root, d.auth, "ide", "deploy", a)
			if err != nil {
				return strings.Join(report, "\n"), fmt.Errorf("deploying %s failed: %v\n%s", actionName(a), err, tailLines(out, 30))
			}
			d.record(root, a)
			report = append(report, "Deployed "+actionName(a)+" at "+actionURL(a))
		}
		return strings.Join(report, "\n"), nil
	})
}

// undeploy removes actions from OpenServerless, each given as
// packages/<pkg>/<name>[.ext] or <pkg>/<name>. It runs `ops action delete`,
// not `ops ide undeploy <action>`: that task ends with `ops util clean`,
// which empties the user's whole static web bucket.
func (d *mcpDeployer) undeploy(ctx context.Context, actions ...string) (string, error) {
	root := mcpAppRoot()
	return d.asMCPApp(func() (string, error) {
		var report []string
		for _, action := range actions {
			name := actionName(action)
			out, err := runOps(ctx, root, d.auth, "action", "delete", name)
			if err != nil {
				return strings.Join(report, "\n"), fmt.Errorf("undeploying %s failed: %v\n%s", name, err, tailLines(out, 30))
			}
			d.forget(root, action)
			removeBuildZip(root, name)
			report = append(report, "Undeployed "+name)
		}
		return strings.Join(report, "\n"), nil
	})
}

// removeBuildZip drops the zip ops built from the folder of the undeployed
// action <pkg>/<name>, once that folder is gone.
func removeBuildZip(root, name string) {
	base := filepath.Join(root, "packages", filepath.FromSlash(name))
	if _, err := os.Stat(base); os.IsNotExist(err) {
		os.Remove(base + ".zip")
	}
}

// deployedUnder lists the recorded actions (<pkg>/<name>) of a deleted
// package folder, or of every package when pkg is "*".
func deployedUnder(root, pkg string) []string {
	var out []string
	for name := range loadDeployRecords(root) {
		if pkg == "*" || strings.HasPrefix(name, pkg+"/") {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// deletedPackage is the package a deleted path was ("*" for packages itself).
func deletedPackage(rel string) (string, bool) {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(rel)), "/")
	switch {
	case len(parts) == 1 && parts[0] == "packages":
		return "*", true
	case len(parts) == 2 && parts[0] == "packages" && !strings.HasPrefix(parts[1], "."):
		return parts[1], true
	}
	return "", false
}

func loadDeployRecords(root string) map[string]deployRecord {
	recs := map[string]deployRecord{}
	if data, err := os.ReadFile(filepath.Join(root, mcpDeploysFile)); err == nil {
		json.Unmarshal(data, &recs)
	}
	return recs
}

func saveDeployRecords(root string, recs map[string]deployRecord) {
	p := filepath.Join(root, mcpDeploysFile)
	os.MkdirAll(filepath.Dir(p), 0755)
	data, _ := json.MarshalIndent(recs, "", "  ")
	if err := os.WriteFile(p, data, 0644); err != nil {
		log.Printf("Warning: cannot record deploys: %s", err)
	}
}

// record notes a deploy of action, with the newest mtime of its sources.
func (d *mcpDeployer) record(root, action string) {
	recs := loadDeployRecords(root)
	recs[actionName(action)] = deployRecord{Deployed: time.Now(), Source: actionSourceTime(root, action)}
	saveDeployRecords(root, recs)
}

func (d *mcpDeployer) recordAll(root string) {
	for _, a := range listActions(root) {
		d.record(root, a)
	}
}

func (d *mcpDeployer) forget(root, action string) {
	recs := loadDeployRecords(root)
	delete(recs, actionName(action))
	saveDeployRecords(root, recs)
}

func actionSourceTime(root, action string) time.Time {
	var newest time.Time
	filepath.Walk(filepath.Join(root, filepath.FromSlash(action)), func(_ string, info os.FileInfo, err error) error {
		if err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	})
	return newest
}

// ---------------------------------------------------------------------------
// The app's OpenServerless host
// ---------------------------------------------------------------------------

// mcpAppEnv is the workbench .env of the current app.
func mcpAppEnv() map[string]string { return parseEnvFile(filepath.Join(mcpAppRoot(), ".env")) }

// appRootFor is an app's workbench checkout; mcpAppRoot is the current app's.
func appRootFor(app string) string {
	if app == "" {
		return filepath.Join(WorkbenchDir, ".no-current-app")
	}
	return filepath.Join(WorkbenchDir, app)
}

// opsHost is where /api/my is served for the current app, as the app's vite.config.ts
// proxies it: OPS_HOST, else OPSDEV_HOST, else what `ops ide login` computes
// for OPSDEV_HOST: <scheme>://<user>.<host of OPS_APIHOST>.
func opsHost() (string, error) { return opsHostFor(mcpApp()) }

// opsHostFor is opsHost for any app of the workbench (the Chat panel's API tab).
func opsHostFor(app string) (string, error) {
	env := parseEnvFile(filepath.Join(appRootFor(app), ".env"))
	for _, k := range []string{"OPS_HOST", "OPSDEV_HOST"} {
		if v := strings.TrimSpace(env[k]); v != "" {
			return strings.TrimRight(v, "/"), nil
		}
	}
	api := strings.TrimSpace(env["OPS_APIHOST"])
	u, err := url.Parse(api)
	if api == "" || err != nil || u.Host == "" {
		return "", fmt.Errorf("no OPS_APIHOST in %s/.env: is %s initialized?", app, app)
	}
	user := strings.TrimSpace(env["OPS_USER"])
	if user == "" {
		user = app
	}
	return u.Scheme + "://" + user + "." + u.Host, nil
}

func actionURL(action string) string { return actionURLFor(mcpApp(), action) }

func actionURLFor(app, action string) string {
	host, err := publicAppHost(app)
	if err != nil {
		return "/api/my/" + actionName(action)
	}
	return host + "/api/my/" + actionName(action)
}

// ---------------------------------------------------------------------------
// Tools
// ---------------------------------------------------------------------------

type mcpActionArgs struct {
	Action string `json:"action" jsonschema:"the action as <pkg>/<name> or packages/<pkg>/<name>[.ext]; a package name alone deploys the whole package"`
}

type mcpInvokeArgs struct {
	Action string `json:"action" jsonschema:"the action as <pkg>/<name>"`
	Method string `json:"method,omitempty" jsonschema:"HTTP method (default GET, POST when a body is given)"`
	Body   string `json:"body,omitempty" jsonschema:"request body (JSON text, sent as application/json)"`
}

// resolveActionArg turns a tool argument into a deploy target.
func resolveActionArg(arg string) (actionTarget, error) {
	arg = strings.Trim(filepath.ToSlash(filepath.Clean(strings.TrimSpace(arg))), "/")
	arg = strings.TrimPrefix(arg, "packages/")
	if arg == "" || arg == "." || strings.Contains(arg, "..") {
		return actionTarget{}, fmt.Errorf("invalid action %q", arg)
	}
	root := mcpAppRoot()
	if !strings.Contains(arg, "/") {
		if info, err := os.Stat(filepath.Join(root, "packages", arg)); err == nil && info.IsDir() {
			return actionTarget{Package: arg}, nil
		}
		return actionTarget{}, fmt.Errorf("no package packages/%s", arg)
	}
	pkg, name, _ := strings.Cut(arg, "/")
	if strings.Contains(name, "/") {
		name = strings.SplitN(name, "/", 2)[0]
	}
	dir := filepath.Join(root, "packages", pkg)
	if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
		return actionTarget{Action: "packages/" + pkg + "/" + name}, nil
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), name+".") && !isBuildZip(e) {
			return actionTarget{Action: "packages/" + pkg + "/" + e.Name()}, nil
		}
	}
	return actionTarget{}, fmt.Errorf("no action %s/%s under packages/", pkg, name)
}

func registerMCPActionTools(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "action_deploy", Description: "Deploy one function (action) of the current app, or a whole package, with ops ide deploy. files_write under packages/ already does this; use it after writes with deploy:false."},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpActionArgs) (*mcp.CallToolResult, any, error) {
			if bad := mcpNotReady(ctx); bad != nil {
				return bad, nil, nil
			}
			t, err := resolveActionArg(a.Action)
			if err != nil {
				return mcpError("%s", err), nil, nil
			}
			out, err := mcpDeploys.deploy(ctx, t)
			if err != nil {
				return mcpError("%s", err), nil, nil
			}
			return mcpText(out), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "action_list", Description: "List the current app's functions (actions) with their URL, the time of their last deploy and whether the source changed since."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ mcpNoArgs) (*mcp.CallToolResult, any, error) {
			if bad := mcpNotReady(ctx); bad != nil {
				return bad, nil, nil
			}
			return mcpText(map[string]any{"actions": actionStatus()}), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "action_invoke", Description: "Call a deployed function of the current app over HTTP ($OPS_HOST/api/my/<pkg>/<name>) and return its status and body, to test it without the frontend."},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpInvokeArgs) (*mcp.CallToolResult, any, error) {
			if bad := mcpNotReady(ctx); bad != nil {
				return bad, nil, nil
			}
			name := strings.TrimPrefix(strings.Trim(a.Action, "/"), "packages/")
			if i := strings.LastIndex(name, "."); i > strings.Index(name, "/") {
				name = name[:i]
			}
			if strings.Count(name, "/") != 1 || strings.Contains(name, "..") {
				return mcpError("action must be <pkg>/<name>: %q", a.Action), nil, nil
			}
			method := strings.ToUpper(a.Method)
			if method == "" {
				method = http.MethodGet
				if a.Body != "" {
					method = http.MethodPost
				}
			}
			headers := map[string]string{}
			if a.Body != "" {
				headers["Content-Type"] = "application/json"
			}
			out, err := appFetch(ctx, mcpFetchArgs{Method: method, Path: "/api/my/" + name, Headers: headers,
				Body: base64.StdEncoding.EncodeToString([]byte(a.Body))})
			if err != nil {
				return mcpError("%s", err), nil, nil
			}
			body, _ := base64.StdEncoding.DecodeString(out["body"].(string))
			res := mcpText(map[string]any{"status": out["status"], "content_type": out["headers"].(map[string]string)["content-type"], "body": string(body)})
			res.IsError = out["status"].(int) >= 400
			return res, nil, nil
		})
}

// actionStatus is action_list's and app_status's view of the actions.
func actionStatus() []map[string]any { return actionStatusFor(mcpApp()) }

// actionStatusFor is actionStatus for any app of the workbench.
func actionStatusFor(app string) []map[string]any {
	root := appRootFor(app)
	recs := loadDeployRecords(root)
	out := []map[string]any{}
	for _, a := range listActions(root) {
		name := actionName(a)
		entry := map[string]any{"action": name, "path": a, "url": actionURLFor(app, a)}
		if r, ok := recs[name]; ok {
			entry["deployed"] = r.Deployed.Format(time.RFC3339)
			entry["changed_since"] = actionSourceTime(root, a).After(r.Source)
		} else {
			entry["deployed"] = "never"
		}
		out = append(out, entry)
	}
	return out
}

// deployAfterChange deploys what a files_write/files_delete at rel affects
// and returns the report line(s) to append, flagging a failure.
func deployAfterChange(ctx context.Context, rel string, deleted bool) (string, bool) {
	if pkg, ok := deletedPackage(rel); ok && deleted {
		// A whole package folder is gone: undeploy what was deployed from it.
		if _, err := os.Stat(filepath.Join(mcpAppRoot(), filepath.FromSlash(filepath.Clean(rel)))); os.IsNotExist(err) {
			actions := deployedUnder(mcpAppRoot(), pkg)
			if len(actions) == 0 {
				return "", false
			}
			out, err := mcpDeploys.undeploy(ctx, actions...)
			if err != nil {
				if out != "" {
					return out + "\n" + err.Error(), true
				}
				return err.Error(), true
			}
			return out, false
		}
	}
	t, ok := actionFor(rel)
	if !ok {
		return "", false
	}
	if t.Action != "" && deleted {
		// The whole action (its file or directory) is gone: undeploy it.
		if _, err := os.Stat(filepath.Join(mcpAppRoot(), filepath.FromSlash(t.Action))); os.IsNotExist(err) {
			out, err := mcpDeploys.undeploy(ctx, t.Action)
			if err != nil {
				return err.Error(), true
			}
			return out, false
		}
	}
	out, err := mcpDeploys.deploy(ctx, t)
	if err != nil {
		if out != "" {
			return out + "\n" + err.Error(), true
		}
		return err.Error(), true
	}
	return out, false
}
