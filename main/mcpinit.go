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

// mcpinit.go prepares the one app the MCP server works on, mcpapp
// (spec/22-mcpserver.md §3): create, check out, env, account, login, tools,
// deploy. Unlike a launch it starts no TruACP, no Pi and no Vite, and never
// touches the app the UI has open.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	mcpInitTimeout      = 30 * time.Minute
	mcpInitWaitDuration = 10 * time.Minute // hosted: hostedToolWait
)

// mcpAppRoot is the workbench checkout of the current app. With no current app
// it is a path that never exists, so nothing can resolve into WorkbenchDir
// itself (every tool checks mcpNotReady first anyway).
func mcpAppRoot() string {
	app := mcpApp()
	if app == "" {
		return filepath.Join(WorkbenchDir, ".no-current-app")
	}
	return filepath.Join(WorkbenchDir, app)
}

type mcpInitState struct {
	State   string `json:"state"` // idle, creating, initializing, ready, failed
	App     string `json:"app,omitempty"`
	Message string `json:"message,omitempty"`
	Error   string `json:"error,omitempty"`
}

type mcpInitializer struct {
	mu      sync.Mutex
	running bool
	gen     int            // bumped by reset: a run of an older generation is ignored
	runs    sync.WaitGroup // background runs (tests wait for them)
	state   mcpInitState
	changed chan struct{} // closed and replaced on every state change
}

var mcpInit = newMCPInitializer()

func newMCPInitializer() *mcpInitializer {
	return &mcpInitializer{state: mcpInitState{State: "idle"}, changed: make(chan struct{})}
}

// Test seam.
var mcpInitSteps = initMCPAppSteps

func (m *mcpInitializer) snapshot() mcpInitState {
	app := mcpApp()
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.state
	s.App = app
	return s
}

func (m *mcpInitializer) setLocked(s mcpInitState) {
	m.state = s
	close(m.changed)
	m.changed = make(chan struct{})
}

// setGen records s unless a reset happened since the run of gen started.
func (m *mcpInitializer) setGen(gen int, s mcpInitState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if gen != m.gen {
		return
	}
	m.setLocked(s)
	log.Printf("MCP init: %s %s", s.State, s.Message+s.Error)
}

// reset forgets the state of the previous app (app_select): a run still going
// for it finishes but no longer counts.
func (m *mcpInitializer) reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gen++
	m.running = false
	m.setLocked(mcpInitState{State: "idle"})
}

// start runs init of the current app in the background, detached from the
// request, making sure first that there is one (ensureMCPCurrentApp).
// Concurrent calls join the run in progress; a call after it ended runs it
// again (every step is idempotent).
func (m *mcpInitializer) start() mcpInitState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		return m.state
	}
	m.running = true
	gen := m.gen
	m.setLocked(mcpInitState{State: "initializing", Message: "starting"})
	m.runs.Add(1)
	go func() {
		defer m.runs.Done()
		defer func() {
			if r := recover(); r != nil {
				m.setGen(gen, mcpInitState{State: "failed", Error: fmt.Sprint(r)})
			}
			m.mu.Lock()
			if gen == m.gen {
				m.running = false
			}
			m.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), mcpInitTimeout)
		defer cancel()
		m.run(ctx, gen)
	}()
	return m.state
}

func (m *mcpInitializer) run(ctx context.Context, gen int) {
	app, err := ensureMCPCurrentApp(ctx, func(state, msg string) {
		m.setGen(gen, mcpInitState{State: state, Message: msg})
	}, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return gen == m.gen
	})
	if err != nil {
		m.setGen(gen, mcpInitState{State: "failed", Error: err.Error()})
		return
	}
	if app == "" {
		return // an app_select took over
	}
	m.setGen(gen, mcpInitState{State: "initializing", Message: "checking out, logging in, installing tools"})
	if err := mcpInitSteps(ctx, app, func(msg string) {
		m.setGen(gen, mcpInitState{State: "initializing", Message: msg})
	}); err != nil {
		m.setGen(gen, mcpInitState{State: "failed", Error: err.Error()})
		return
	}
	m.setGen(gen, mcpInitState{State: "ready"})
	mcpProxies.maybeSync()
}

// ready waits until init of the current app is ready, for at most
// mcpInitWaitDuration. An idle or failed init is started (again) first, so a
// fixed cause is picked up by the next tool call. It returns the init error,
// if any.
func (m *mcpInitializer) ready(ctx context.Context) error {
	m.mu.Lock()
	s, running := m.state, m.running
	m.mu.Unlock()
	if s.State == "ready" {
		return nil
	}
	if !running {
		m.start()
	}
	wait := mcpInitWaitDuration
	if hosted.Enabled {
		wait = hostedToolWait
	}
	deadline := time.After(wait)
	for {
		m.mu.Lock()
		s, changed, running := m.state, m.changed, m.running
		m.mu.Unlock()
		switch {
		case s.State == "ready":
			return nil
		case s.State == "failed" && !running:
			return fmt.Errorf("%s is not ready: %s", mcpAppLabel(), s.Error)
		case s.State == "idle" && !running:
			m.start() // reset by an app_select meanwhile
		}
		select {
		case <-changed:
		case <-time.After(time.Second): // running flips without a state change
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return fmt.Errorf("%s is still initializing (%s): try again in a minute", mcpAppLabel(), s.Message)
		}
	}
}

// mcpAppLabel names the current app in messages, also before it exists.
func mcpAppLabel() string {
	if app := mcpApp(); app != "" {
		return app
	}
	return defaultMCPApp()
}

// initMCPAppSteps runs the shared launch steps for the current app, holding
// the lifecycle lock because ops login state is global, then gives the login
// of the app open in the UI back.
func initMCPAppSteps(ctx context.Context, app string, progress func(string)) error {
	unlock := lockRuntimeLifecycle("MCP init")
	defer unlock()
	defer restoreUILogin()

	if hosted.Enabled {
		if err := storeHostedPassword(); err != nil {
			return err
		}
	}
	progress("checking out and preparing the environment")
	root, _, err := prepareWorkbench(app, func(int, string) {})
	if err != nil {
		var le *launchError
		if errors.As(err, &le) {
			if names, ok := le.payload["missing_env"].([]string); ok && len(names) > 0 {
				return fmt.Errorf("%s: %s (set them in the Trustant UI: Configure, or launch %s once)", le.Error(), strings.Join(names, ", "), app)
			}
		}
		return err
	}
	cfg, err := loadTrustantConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	progress("checking the OpenWhisk account")
	if err := ensureAppAccount(app, root, cfg); err != nil {
		return err
	}
	progress("ops ide login")
	if err := opsIDELogin(app, root); err != nil {
		return err
	}
	auth := currentOpsAuth()
	mcpDeploys.setAuth(auth)
	progress("generating the MCP configuration")
	if _, err := generateLaunchProjectFiles(root); err != nil {
		return err
	}
	progress("npm install")
	if err := ensureFreshNodeModules(ctx, root); err != nil {
		return err
	}
	if len(listActions(root)) > 0 {
		progress("deploying the functions")
		out, err := runOps(ctx, root, auth, "ide", "deploy", "--packages")
		if err != nil {
			return fmt.Errorf("ops ide deploy --packages failed: %s", tailLines(out, 30))
		}
		mcpDeploys.recordAll(root)
	}
	return nil
}

// ensureFreshNodeModules runs npm install when node_modules is missing or
// older than package.json or the lockfile.
func ensureFreshNodeModules(ctx context.Context, root string) error {
	pkg, err := os.Stat(filepath.Join(root, "package.json"))
	if err != nil {
		return nil
	}
	newest := pkg.ModTime()
	if lock, err := os.Stat(filepath.Join(root, "package-lock.json")); err == nil && lock.ModTime().After(newest) {
		newest = lock.ModTime()
	}
	marker := filepath.Join(root, "node_modules", ".package-lock.json")
	if info, err := os.Stat(marker); err == nil && !info.ModTime().Before(newest) {
		return nil
	}
	cmd := exec.CommandContext(ctx, "npm", "install")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("npm install failed: %s", tailLines(string(out), 30))
	}
	return nil
}

// restoreUILogin logs ops back in as the app open in the UI, when the MCP
// app's login replaced it. Caller holds the lifecycle lock.
func restoreUILogin() {
	app, err := readCurrentApp()
	if err != nil || app == "" || app == mcpApp() {
		return
	}
	if err := opsLoginForApp(app, false); err != nil {
		log.Printf("Warning: failed to restore the ops login of %s after MCP: %s", app, err)
	}
}

// handleMCPInit serves /api/v1/init, bearer-authenticated like /mcp: POST
// starts (or joins) the init, GET reports it.
func handleMCPInit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !validMCPBearer(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="trustant"`)
		writeJSONStatus(w, http.StatusUnauthorized, map[string]any{"error": "missing or invalid bearer token (see trumcp)"})
		return
	}
	if r.Method == http.MethodGet {
		writeJSONStatus(w, http.StatusOK, mcpInit.snapshot())
		return
	}
	mcpBase.Store(requestBaseURL(r)) // /api/repo builds URLs from it
	writeJSONStatus(w, http.StatusAccepted, mcpInit.start())
}

// mcpRealAppRoot is mcpAppRoot with symlinks resolved, so filepath.Rel against
// the resolved paths resolveWorkbenchPath returns stays inside the app
// (on macOS the workbench may sit under /var -> /private/var).
func mcpRealAppRoot() string {
	root := mcpAppRoot()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		return real
	}
	return root
}
