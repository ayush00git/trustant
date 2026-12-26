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

// mcppublish.go is publishing from MCP (spec/22-mcpserver.md §7): app_publish
// opens the PUBLISH tab of the workbench view (ui://trustant/workbench.html), which walks the same
// gates as the app list's Publish: license, then the production target
// ("Create App on <license host>" with its provisioning token, or apihost /
// user / password), then the deploy. Secrets are typed in the view and reach
// the app-only tools only: no model-visible tool takes or returns one.

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	mcpPublishJobTimeout = 30 * time.Minute
	mcpPublishOutputMax  = 60
)

//go:embed mcpview-publish.html
var mcpViewPublish string

// mcpSecretKeys never leave a publish job's result.
var mcpSecretKeys = []string{"password", "token", "provisioning_token", "license"}

// mcpPublishJob is the one provision or publish running (or last run) from
// the publish view. The view polls it; publish_status reports it to the agent.
type mcpPublishJob struct {
	mu       sync.Mutex
	app      string
	kind     string // provision, publish
	running  bool
	stage    float64
	total    float64
	message  string
	output   []string
	result   map[string]any
	err      string
	started  time.Time
	finished time.Time
}

var mcpPublish = &mcpPublishJob{}

func (j *mcpPublishJob) snapshot(withOutput bool) map[string]any {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.kind == "" {
		return map[string]any{"state": "none"}
	}
	state := "done"
	switch {
	case j.running:
		state = "running"
	case j.err != "":
		state = "failed"
	}
	out := map[string]any{"app": j.app, "kind": j.kind, "state": state, "stage": j.stage, "total": j.total,
		"message": j.message, "started": j.started.Format(time.RFC3339)}
	if !j.finished.IsZero() {
		out["finished"] = j.finished.Format(time.RFC3339)
	}
	if j.err != "" {
		out["error"] = j.err
	}
	if j.result != nil {
		out["result"] = j.result
	}
	if withOutput {
		out["output"] = append([]string(nil), j.output...)
	}
	return out
}

// runningJob describes the job in progress ("publish of myapp"), or "".
func (j *mcpPublishJob) runningJob() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.running {
		return ""
	}
	return j.kind + " of " + j.app
}

// start runs fn in the background as the job of app; it refuses while another
// job runs.
func (j *mcpPublishJob) start(app, kind string, fn func(ctx context.Context, hooks *apiHooks) (*mcpAPIResult, error)) error {
	j.mu.Lock()
	if j.running {
		running := j.kind + " of " + j.app
		j.mu.Unlock()
		return fmt.Errorf("a %s is still running", running)
	}
	j.app, j.kind, j.running, j.started, j.message = app, kind, true, time.Now(), "starting"
	j.stage, j.total, j.output, j.result, j.err, j.finished = 0, 0, nil, nil, "", time.Time{}
	j.mu.Unlock()
	hooks := &apiHooks{
		progress: func(stage, total float64, message string) {
			j.mu.Lock()
			j.stage, j.total, j.message = stage, total, message
			j.mu.Unlock()
		},
		output: func(line string) {
			j.mu.Lock()
			j.output = append(j.output, line)
			if len(j.output) > mcpPublishOutputMax {
				j.output = j.output[len(j.output)-mcpPublishOutputMax:]
			}
			j.mu.Unlock()
		},
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), mcpPublishJobTimeout)
		defer cancel()
		r, err := fn(ctx, hooks)
		j.mu.Lock()
		defer j.mu.Unlock()
		j.running, j.finished = false, time.Now()
		if err != nil {
			j.err = err.Error()
			return
		}
		j.result = sanitizeJobResult(r.Body)
		if msg, _ := j.result["error"].(string); msg != "" {
			j.err = msg
		} else if r.Status >= 400 {
			j.err = fmt.Sprintf("HTTP %d", r.Status)
		}
	}()
	return nil
}

// sanitizeJobResult keeps a terminal publish payload without its secrets and
// its output (the job keeps the output lines on their own).
func sanitizeJobResult(body json.RawMessage) map[string]any {
	var m map[string]any
	if json.Unmarshal(body, &m) != nil || m == nil {
		var text string
		json.Unmarshal(body, &text)
		return map[string]any{"error": strings.TrimSpace(text)}
	}
	for _, k := range append(mcpSecretKeys, "output") {
		delete(m, k)
	}
	return m
}

// mcpPublishState is publish_state: what the view needs to pick its step.
// It never carries the license, the token or the password.
func mcpPublishState(app string) map[string]any {
	lic := currentLicenseStatus()
	license := map[string]any{"present": lic.Present, "valid": lic.Valid, "reason": lic.Reason,
		"sub": lic.Sub, "exp": lic.Exp, "hosts": lic.Hosts, "license_host": lic.LicenseHost}
	prod := map[string]any{"configured": false}
	if cfg, err := loadWorkspaceConfig(); err == nil && cfg.Apps != nil && cfg.Apps[app] != nil {
		p := cfg.Apps[app].Production
		apihost, user := strings.TrimSpace(p["OPS_APIHOST"]), strings.TrimSpace(p["OPS_USER"])
		passwordSet := strings.TrimSpace(p["OPS_PASSWORD"]) != ""
		prod = map[string]any{"apihost": apihost, "user": user, "password_set": passwordSet,
			"configured": apihost != "" && user != "" && passwordSet, "url": productionURL(apihost, user)}
	}
	return map[string]any{"app": app, "license": license, "provisioning_token_set": lic.ProvisioningTokenSet,
		"production": prod, "job": mcpPublish.snapshot(true)}
}

type mcpLicenseArgs struct {
	License string `json:"license" jsonschema:"the signed license, lic_<payload>.<signature>"`
}

type mcpProvisionArgs struct {
	Token string `json:"token,omitempty" jsonschema:"the provisioning token of the license host, when none is stored or it was rejected"`
	User  string `json:"user,omitempty" jsonschema:"the name of the app on the host, when not the app name"`
}

type mcpPublishRunArgs struct {
	Apihost  string `json:"apihost,omitempty" jsonschema:"production OpenServerless apihost"`
	User     string `json:"user,omitempty" jsonschema:"production user"`
	Password string `json:"password,omitempty" jsonschema:"production password"`
}

// mcpViewApp is the current app for an app-only publish tool: ready is not
// awaited (the view polls), but there must be one.
func mcpViewApp() (string, *mcp.CallToolResult) {
	app := mcpApp()
	if app == "" {
		mcpInit.start() // it selects or creates mcpapp
		return "", mcpError("Trustant is preparing %s: try again in a moment", defaultMCPApp())
	}
	return app, nil
}

func registerMCPPublishTools(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "app_publish",
		Description: "Publish the current app to a production OpenServerless. Opens the PUBLISH tab of the Trustant view, where the user installs the Trustant license, " +
			"creates the app on the licensed host (with its provisioning token) or enters an apihost, and publishes; secrets are typed there, never here. " +
			"Call publish_status for the outcome.",
		Meta: viewMeta(mcpWorkbenchURI),
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ mcpNoArgs) (*mcp.CallToolResult, any, error) {
		if bad := mcpNotReady(ctx); bad != nil {
			return withView(bad, "publish"), nil, nil
		}
		app := mcpApp()
		st := mcpPublishState(app)
		st["shown"] = "the PUBLISH tab is open: the user completes publishing there; call publish_status for the outcome"
		delete(st, "job")
		return withView(structuredResult(st), "publish"), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{Name: "publish_status", Description: "Outcome of the last provision or publish started in the PUBLISH tab: state, stage, production URL or error."},
		func(context.Context, *mcp.CallToolRequest, mcpNoArgs) (*mcp.CallToolResult, any, error) {
			out := mcpPublish.snapshot(false)
			if app := mcpApp(); app != "" {
				if prod, ok := mcpPublishState(app)["production"].(map[string]any); ok && prod["url"] != "" {
					out["production_url"] = prod["url"]
				}
			}
			return structuredResult(out), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "publish_state", Description: "License, production target and running job of the current app (for the publish view).", Meta: appOnly()},
		func(context.Context, *mcp.CallToolRequest, mcpNoArgs) (*mcp.CallToolResult, any, error) {
			app, bad := mcpViewApp()
			if bad != nil {
				return bad, nil, nil
			}
			return structuredResult(mcpPublishState(app)), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "license_set", Description: "Install a Trustant license (for the publish view).", Meta: appOnly()},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpLicenseArgs) (*mcp.CallToolResult, any, error) {
			r, err := callAPI(ctx, nil, http.MethodPost, "/api/license", map[string]any{"license": a.License}, false)
			if err != nil {
				return nil, nil, err
			}
			if r.failed() {
				return mcpError("%s", apiErrorText(r)), nil, nil
			}
			return structuredResult(map[string]any{"installed": true, "license": currentLicenseStatus().Valid}), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "publish_provision", Description: "Start creating the current app on the license host (for the publish view).", Meta: appOnly()},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpProvisionArgs) (*mcp.CallToolResult, any, error) {
			app, bad := mcpViewApp()
			if bad != nil {
				return bad, nil, nil
			}
			body := map[string]any{"name": app}
			if t := strings.TrimSpace(a.Token); t != "" {
				body["token"] = t
			}
			if u := strings.TrimSpace(a.User); u != "" {
				body["user"] = u
			}
			err := mcpPublish.start(app, "provision", func(ctx context.Context, hooks *apiHooks) (*mcpAPIResult, error) {
				return callAPIHooked(ctx, nil, http.MethodPost, "/api/publish/provision", body, true, hooks)
			})
			if err != nil {
				return mcpError("%s", err), nil, nil
			}
			return structuredResult(mcpPublish.snapshot(true)), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "publish_run", Description: "Start publishing the current app (for the publish view).", Meta: appOnly()},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpPublishRunArgs) (*mcp.CallToolResult, any, error) {
			app, bad := mcpViewApp()
			if bad != nil {
				return bad, nil, nil
			}
			body := map[string]any{"name": app}
			for k, v := range map[string]string{"apihost": a.Apihost, "user": a.User, "password": a.Password} {
				if v = strings.TrimSpace(v); v != "" {
					body[k] = v
				}
			}
			err := mcpPublish.start(app, "publish", func(ctx context.Context, hooks *apiHooks) (*mcpAPIResult, error) {
				if err := mcpInit.ready(ctx); err != nil {
					return nil, err
				}
				return callAPIHooked(ctx, nil, http.MethodPost, "/api/publish/remote", body, true, hooks)
			})
			if err != nil {
				return mcpError("%s", err), nil, nil
			}
			return structuredResult(mcpPublish.snapshot(true)), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "publish_progress", Description: "Progress of the running provision or publish (polled by the publish view).", Meta: appOnly()},
		func(context.Context, *mcp.CallToolRequest, mcpNoArgs) (*mcp.CallToolResult, any, error) {
			return structuredResult(mcpPublish.snapshot(true)), nil, nil
		})

}

// apiErrorText is the "error" of an API's JSON answer, or its text.
func apiErrorText(r *mcpAPIResult) string {
	var m map[string]any
	if json.Unmarshal(r.Body, &m) == nil {
		if e, ok := m["error"].(string); ok && e != "" {
			return e
		}
	}
	var text string
	if json.Unmarshal(r.Body, &text) == nil && text != "" {
		return strings.TrimSpace(text)
	}
	if len(r.Body) > 0 {
		return string(r.Body)
	}
	return errors.New("request failed").Error()
}
