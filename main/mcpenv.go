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

// The Env tab (spec/353-env-tab.md): the app's environment variables, editable,
// as a tab of the MCP workbench view and of the workbench Chat panel. One view
// (mcpview-env.html) and two calls, env_get and env_save, served like the API
// tab: app-only tools on /mcp, POST /api/browse/call in the workbench.
//
// A save redeploys, or the running functions would keep the old values. On
// /mcp the server does it (ops ide deploy --packages as the current app); in
// the workbench the result asks the page for its own full Redeploy, which also
// restarts the dev server.

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

//go:embed mcpview-env.html
var mcpViewEnv string

// envHiddenName is the one fixed row whose value never reaches a view.
const envHiddenName = "OPS_PASSWORD"

// envRedeployTimeout bounds the redeploy of a save on /mcp.
const envRedeployTimeout = 5 * time.Minute

var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type envSaveVar struct {
	Name      string `json:"name"`
	DevValue  string `json:"dev_value,omitempty"`
	ProdValue string `json:"prod_value,omitempty"`
}

type mcpEnvSaveArgs struct {
	Vars []envSaveVar `json:"vars" jsonschema:"the editable variables, all of them: a variable left out is deleted"`
}

func envAppExists(app string) error {
	if !namePattern.MatchString(app) {
		return fmt.Errorf("invalid app name %q", app)
	}
	if _, err := os.Stat(filepath.Join(WorkspaceDir, "workspace", app)); err != nil {
		return fmt.Errorf("app %s not found", app)
	}
	return nil
}

// envLocked: a row the Env tab shows but does not edit. Fixed rows are
// regenerated at every launch; an import is re-pointed in Share → Import.
func envLocked(v EnvVar) bool { return v.Readonly || v.Fixed || v.Imported }

// envViewGet is env_get: the rows of the Env tab.
func envViewGet(app string) (map[string]any, error) {
	if err := envAppExists(app); err != nil {
		return nil, err
	}
	cfg, err := appEnvConfig(app)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(cfg.Vars))
	for _, v := range cfg.Vars {
		row := map[string]any{"name": v.Name, "dev_value": v.DevValue, "prod_value": v.ProdValue}
		if v.Name == envHiddenName {
			row["dev_value"], row["prod_value"], row["hidden"] = "", "", true
		}
		if envLocked(v) {
			row["locked"] = true
		}
		if v.Imported {
			row["imported"] = true
			row["source"], row["prod_source"] = v.Source, v.ProdSource
		}
		rows = append(rows, row)
	}
	return map[string]any{"app": app, "vars": rows, "prod_host": cfg.ProdHost}, nil
}

// envViewSave is env_save without the redeploy: the editable rows replace the
// app's own variables, the locked rows stay as they are.
func envViewSave(app string, vars []envSaveVar) error {
	if err := envAppExists(app); err != nil {
		return err
	}
	cfg, err := appEnvConfig(app)
	if err != nil {
		return err
	}
	var all []EnvVar
	taken := map[string]bool{}
	for _, v := range cfg.Vars {
		if !envLocked(v) {
			continue
		}
		taken[v.Name] = true
		// A fixed row without a value (no repository, no production yet) is not
		// stored: the save refuses a variable with no value.
		if !v.Imported && strings.TrimSpace(v.DevValue) == "" && strings.TrimSpace(v.ProdValue) == "" {
			continue
		}
		all = append(all, v)
	}
	for _, v := range vars {
		name := strings.TrimSpace(v.Name)
		switch {
		case !envNamePattern.MatchString(name):
			return fmt.Errorf("%q is not a variable name: letters, digits and _, not starting with a digit", v.Name)
		case isServiceRuntimeEnvKey(name):
			return fmt.Errorf("%s is set by Trustant from the app's services and cannot be edited", name)
		case taken[name]:
			return fmt.Errorf("%s is there already (fixed, imported or twice in the table)", name)
		}
		taken[name] = true
		all = append(all, EnvVar{Name: name, DevValue: v.DevValue, ProdValue: v.ProdValue})
	}
	if _, err := saveAppEnvVars(app, all); err != nil {
		return err
	}
	return nil
}

// envRedeployMCP redeploys every function of the current app, so they get the
// saved variables, and lets the APP tab's bundle rebuild.
func envRedeployMCP(ctx context.Context) (string, error) {
	root := mcpAppRoot()
	defer mcpBundle.refreshInBackground(mcpApp())
	n := len(listActions(root))
	if n == 0 {
		return "no functions to redeploy", nil
	}
	ctx, cancel := context.WithTimeout(ctx, envRedeployTimeout)
	defer cancel()
	return mcpDeploys.asMCPApp(func() (string, error) {
		out, err := runOps(ctx, root, mcpDeploys.auth, "ide", "deploy", "--packages")
		if err != nil {
			return "", fmt.Errorf("ops ide deploy --packages failed: %s", tailLines(out, 30))
		}
		mcpDeploys.recordAll(root)
		return fmt.Sprintf("%d functions redeployed", n), nil
	})
}

// browseEnvCall serves the Env tab in the workbench, for the app the panel
// was opened for. The page redeploys (result: redeploy).
func browseEnvCall(app, name string, raw json.RawMessage) *browseResult {
	if name == "env_get" {
		out, err := envViewGet(app)
		if err != nil {
			return browseErrorResult(err)
		}
		return browseOKResult(name, out)
	}
	var a mcpEnvSaveArgs
	if len(raw) == 0 || string(raw) == "null" {
		return browseErrorResult(errors.New("env_save needs vars"))
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return browseErrorResult(fmt.Errorf("invalid arguments: %w", err))
	}
	if err := envViewSave(app, a.Vars); err != nil {
		return browseErrorResult(err)
	}
	return browseOKResult(name, map[string]any{"saved": true, "redeploy": true})
}

func registerMCPEnvTools(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "app_env",
		Description: "Show the current app's environment variables to the user in the ENV tab of the Trustant view, where they edit them for development and production; saving redeploys the app's functions. " +
			"The result lists the variable names only: values are never returned.",
		Meta: viewMeta(mcpWorkbenchURI),
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ mcpNoArgs) (*mcp.CallToolResult, any, error) {
		if bad := mcpNotReady(ctx); bad != nil {
			return withView(bad, "env"), nil, nil
		}
		cfg, err := appEnvConfig(mcpApp())
		if err != nil {
			return withView(mcpError("%s", err), "env"), nil, nil
		}
		names := make([]string, 0, len(cfg.Vars))
		for _, v := range cfg.Vars {
			names = append(names, v.Name)
		}
		out := map[string]any{"app": mcpApp(), "variables": names, "shown": "the ENV tab is open: the user edits the app's environment variables there"}
		return withView(structuredResult(out), "env"), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{Name: "env_get", Description: "The current app's environment variables (for the ENV tab).", Meta: appOnly()},
		func(ctx context.Context, req *mcp.CallToolRequest, _ mcpNoArgs) (*mcp.CallToolResult, any, error) {
			if bad := mcpNotReady(ctx); bad != nil {
				return bad, nil, nil
			}
			out, err := envViewGet(mcpApp())
			if err != nil {
				return mcpError("%s", err), nil, nil
			}
			return structuredResult(out), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "env_save", Description: "Save the current app's environment variables and redeploy its functions (for the ENV tab).", Meta: appOnly()},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpEnvSaveArgs) (*mcp.CallToolResult, any, error) {
			if bad := mcpNotReady(ctx); bad != nil {
				return bad, nil, nil
			}
			if err := envViewSave(mcpApp(), a.Vars); err != nil {
				return mcpError("%s", err), nil, nil
			}
			report, err := envRedeployMCP(ctx)
			if err != nil {
				// Saved all the same: say so, with the failed redeploy.
				return structuredResult(map[string]any{"saved": true, "redeploy_error": err.Error()}), nil, nil
			}
			return structuredResult(map[string]any{"saved": true, "redeployed": report}), nil, nil
		})
}
