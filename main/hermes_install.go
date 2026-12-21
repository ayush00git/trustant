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
	"bufio"
	"bytes"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// On-demand install of Hermes (spec/331-hermes.md). Hermes is ~2 GB, so it is
// neither in the image nor installed by setup.sh: the Configure page starts
// this job, which runs the upstream installer one stage at a time, then starts
// the two services. Everything lands under HERMES_HOME, which the image keeps
// on the workspace volume, so it is installed once per workspace.

//go:embed hermes.version
var hermesVersionFile string

// hermesCommit is the pinned upstream commit (hermes.version).
func hermesCommit() string {
	for _, line := range strings.Split(hermesVersionFile, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			return line
		}
	}
	return ""
}

// hermesInstallerURL is a var so tests can serve a stub installer. The
// installer comes from the pinned commit too, not from a moving URL.
var hermesInstallerURL = func() string {
	return "https://raw.githubusercontent.com/NousResearch/hermes-agent/" + hermesCommit() + "/scripts/install.sh"
}

type hermesStep struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// pending | running | done | error
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// hermesStepList: "download", the upstream installer's own stages (its
// --manifest, minus the two that need user input), then ours.
func hermesStepList() []hermesStep {
	return []hermesStep{
		{ID: "download", Title: "Download the installer"},
		{ID: "prerequisites", Title: "System prerequisites"},
		{ID: "repository", Title: "Download Hermes Agent"},
		{ID: "venv", Title: "Create Python environment"},
		{ID: "python-deps", Title: "Install Python dependencies"},
		{ID: "config", Title: "Prepare config and skills"},
		{ID: "products", Title: "Install command and app"},
		{ID: "complete", Title: "Finish install"},
		{ID: "check", Title: "Check the ACP agent"},
		{ID: "model", Title: "Set the model"},
		{ID: "services", Title: "Start the services"},
	}
}

var hermesInstallerStages = map[string]bool{
	"prerequisites": true, "repository": true, "venv": true, "python-deps": true,
	"config": true, "products": true, "complete": true,
}

const hermesLogLines = 200

type hermesInstallJob struct {
	mu      sync.Mutex
	running bool
	steps   []hermesStep
	logTail []string
	errMsg  string
}

var hermesJob = &hermesInstallJob{}

func (j *hermesInstallJob) snapshot() map[string]interface{} {
	j.mu.Lock()
	defer j.mu.Unlock()
	steps := j.steps
	if steps == nil {
		steps = hermesStepList()
		for i := range steps {
			steps[i].State = "pending"
		}
	}
	done := 0
	for _, step := range steps {
		if step.State == "done" {
			done++
		}
	}
	return map[string]interface{}{
		"running": j.running,
		"started": j.steps != nil,
		"steps":   append([]hermesStep(nil), steps...),
		"percent": done * 100 / len(steps),
		"error":   j.errMsg,
		"log":     append([]string(nil), j.logTail...),
	}
}

func (j *hermesInstallJob) logf(format string, args ...interface{}) {
	line := fmt.Sprintf(format, args...)
	j.mu.Lock()
	defer j.mu.Unlock()
	j.logTail = append(j.logTail, line)
	if len(j.logTail) > hermesLogLines {
		j.logTail = j.logTail[len(j.logTail)-hermesLogLines:]
	}
}

func (j *hermesInstallJob) setStep(index int, state, detail string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.steps[index].State = state
	j.steps[index].Detail = detail
}

// start runs the steps from `from` ("" = all of them, a repeat) in the
// background; false when a job is already running or `from` is unknown.
func (j *hermesInstallJob) start(from string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.running {
		return false
	}
	steps := hermesStepList()
	first := 0
	if from != "" {
		first = -1
		for i, step := range steps {
			if step.ID == from {
				first = i
			}
		}
		if first < 0 {
			return false
		}
		// Every later step needs the installer script.
		if _, err := os.Stat(hermesInstallerPath()); err != nil {
			first = 0
		}
	}
	for i := range steps {
		steps[i].State = "pending"
		if i < first {
			steps[i].State = "done"
		}
	}
	j.steps, j.logTail, j.errMsg, j.running = steps, nil, "", true
	go j.run(first)
	return true
}

func (j *hermesInstallJob) run(first int) {
	var failure error
	for i := first; i < len(j.steps); i++ {
		id := j.steps[i].ID
		j.setStep(i, "running", "")
		j.logf("== %s", j.steps[i].Title)
		if err := hermesRunStep(j, id); err != nil {
			j.setStep(i, "error", err.Error())
			j.logf("ERROR: %s", err)
			failure = err
			break
		}
		j.setStep(i, "done", "")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.running = false
	if failure != nil {
		j.errMsg = failure.Error()
	}
}

func hermesInstallerPath() string { return filepath.Join(hermesHome(), "install.sh") }

// hermesRunStep is a var so tests can replace single steps.
var hermesRunStep = func(j *hermesInstallJob, id string) error {
	switch {
	case id == "download":
		return hermesDownloadInstaller()
	case hermesInstallerStages[id]:
		return hermesRunInstallerStage(j, id)
	case id == "check":
		out, err := hermesCommand(hermesBinary(), "acp", "--check").CombinedOutput()
		j.logf("%s", strings.TrimSpace(string(out)))
		if err != nil {
			return fmt.Errorf("hermes acp --check failed: %v", err)
		}
		return ensureHermesLauncher()
	case id == "model":
		cfg, err := loadTrustantConfig()
		if err != nil {
			return err
		}
		written, err := writeHermesConfig(cfg)
		if err == nil && !written {
			j.logf("No model chosen yet: it is set by Save & Configure")
		}
		return err
	case id == "services":
		return hermesStartServices()
	}
	return fmt.Errorf("unknown step %s", id)
}

func hermesDownloadInstaller() error {
	commit := hermesCommit()
	if len(commit) != 40 {
		return fmt.Errorf("hermes.version does not hold a commit SHA")
	}
	client := &http.Client{Timeout: 2 * time.Minute}
	resp, err := client.Get(hermesInstallerURL())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("installer download: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(hermesHome(), 0700); err != nil {
		return err
	}
	return os.WriteFile(hermesInstallerPath(), data, 0700)
}

// hermesCommand runs a command with HERMES_HOME set and, for the installer
// and the launcher, from $HOME.
func hermesCommand(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), "HERMES_HOME="+hermesHome())
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	return cmd
}

// hermesRunInstallerStage runs one upstream stage. With --json the installer
// ends its output with {"ok":…,"stage":…,"skipped":…,"reason":…}. No browser,
// no computer-use driver and no service of its own: the services are ours.
func hermesRunInstallerStage(j *hermesInstallJob, stage string) error {
	cmd := hermesCommand("bash", hermesInstallerPath(), "--stage", stage, "--json",
		"--non-interactive", "--skip-browser", "--skip-computer-use", "--no-gateway-service",
		"--commit", hermesCommit())
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	var frame struct {
		OK     *bool  `json:"ok"`
		Reason string `json:"reason"`
	}
	scanner := bufio.NewScanner(pipe)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r ")
		if strings.HasPrefix(line, `{"ok":`) && json.Unmarshal([]byte(line), &frame) == nil {
			continue
		}
		if line != "" {
			j.logf("%s", line)
		}
	}
	err = cmd.Wait()
	if frame.OK != nil && !*frame.OK {
		if frame.Reason != "" {
			return fmt.Errorf("%s", frame.Reason)
		}
		return fmt.Errorf("stage %s failed", stage)
	}
	if err != nil {
		return fmt.Errorf("stage %s: %v", stage, err)
	}
	return nil
}

// ensureHermesLauncher keeps ~/.local/bin/hermes (what TruACP runs, and how it
// knows Hermes is installed) pointing at the install. In the image ~/.local/bin
// is not on the workspace volume, so a redeploy loses it.
func ensureHermesLauncher() error {
	bin := hermesBinary()
	if bin == "" {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	for _, name := range []string{"hermes", "hermes-acp"} {
		script := "#!/bin/sh\nHERMES_HOME=\"${HERMES_HOME:-" + hermesHome() + "}\" exec " +
			filepath.Join(filepath.Dir(bin), name) + " \"$@\"\n"
		path := filepath.Join(dir, name)
		if current, err := os.ReadFile(path); err == nil && string(current) == script {
			continue
		}
		if err := os.WriteFile(path, []byte(script), 0755); err != nil {
			return err
		}
	}
	return nil
}

// ensureHermesToken creates the dashboard token the proxy sends.
func ensureHermesToken() error {
	if hermesDashboardToken() != "" {
		return nil
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	if err := os.MkdirAll(hermesHome(), 0700); err != nil {
		return err
	}
	return os.WriteFile(hermesTokenPath(), []byte(base64.RawURLEncoding.EncodeToString(raw)+"\n"), 0600)
}

var hermesServices = []string{"hermes-gateway", "hermes-dashboard"}

const supervisordConfig = "/etc/supervisord.ini"

// hermesServiceManager: "supervisor" in the image (its two programs are in
// supervisord.ini, autostart=false), "systemd" in the VM, else "".
func hermesServiceManager() string {
	if data, err := os.ReadFile(supervisordConfig); err == nil && bytes.Contains(data, []byte("[program:hermes-gateway]")) {
		if _, err := exec.LookPath("supervisorctl"); err == nil {
			return "supervisor"
		}
	}
	if info, err := os.Stat("/run/systemd/system"); err == nil && info.IsDir() {
		return "systemd"
	}
	return ""
}

// hermesSystemdUnit renders a system unit that runs as the server's user:
// `hermes acp` finds the gateway through that user's HERMES_HOME, and the
// agent works on that user's files.
func hermesSystemdUnit(description, after, extra, user, home, path, hermesArgs string) string {
	return fmt.Sprintf(`[Unit]
Description=%s
After=network-online.target %s

[Service]
User=%s
WorkingDirectory=%s
Environment=HOME=%s
Environment=PATH=%s
Environment=HERMES_HOME=%s
Environment=HERMES_DASHBOARD_SESSION_TOKEN=file:%s
ExecStart=%s %s
Restart=always
RestartSec=3
%s
[Install]
WantedBy=multi-user.target
`, description, after, user, home, home, path, hermesHome(), hermesTokenPath(), hermesBinary(), hermesArgs, extra)
}

const (
	hermesGatewayArgs   = "gateway run --external-supervisor"
	hermesDashboardArgs = "dashboard --host 127.0.0.1 --port 9119 --no-open"
)

// hermesStartServices (re)starts the gateway and the dashboard and makes them
// persistent: systemd units are enabled; the supervisord programs are started
// again by hermesStartup on every server start. Also the "Restart" button.
// A var so tests need no service manager.
var hermesStartServices = func() error {
	if hermesBinary() == "" {
		return fmt.Errorf("Hermes is not installed")
	}
	if err := ensureHermesToken(); err != nil {
		return err
	}
	run := func(name string, args ...string) error {
		if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
			return fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	switch hermesServiceManager() {
	case "supervisor":
		return run("supervisorctl", append([]string{"-c", supervisordConfig, "restart"}, hermesServices...)...)
	case "systemd":
		home, _ := os.UserHomeDir()
		user := os.Getenv("USER")
		if out, err := exec.Command("id", "-un").Output(); err == nil {
			user = strings.TrimSpace(string(out))
		}
		units := map[string]string{
			"hermes-gateway": hermesSystemdUnit("Hermes Agent gateway", "", "", user, home, os.Getenv("PATH"), hermesGatewayArgs),
			// 78: the dashboard refuses to start (port taken, bad config); do not loop.
			"hermes-dashboard": hermesSystemdUnit("Hermes Agent dashboard (Trustant's Hermes admin)", "hermes-gateway.service",
				"RestartPreventExitStatus=78\n", user, home, os.Getenv("PATH"), hermesDashboardArgs),
		}
		for name, unit := range units {
			tee := exec.Command("sudo", "-n", "tee", "/etc/systemd/system/"+name+".service")
			tee.Stdin = strings.NewReader(unit)
			if out, err := tee.CombinedOutput(); err != nil {
				return fmt.Errorf("write %s.service: %v: %s", name, err, strings.TrimSpace(string(out)))
			}
		}
		if err := run("sudo", "-n", "systemctl", "daemon-reload"); err != nil {
			return err
		}
		if err := run("sudo", append([]string{"-n", "systemctl", "enable"}, hermesServices...)...); err != nil {
			return err
		}
		return run("sudo", append([]string{"-n", "systemctl", "restart"}, hermesServices...)...)
	}
	return fmt.Errorf("no service manager (supervisord or systemd) to run Hermes")
}

func hermesServiceRunning(name string) bool {
	switch hermesServiceManager() {
	case "supervisor":
		out, _ := exec.Command("supervisorctl", "-c", supervisordConfig, "status", name).Output()
		return bytes.Contains(out, []byte("RUNNING"))
	case "systemd":
		return exec.Command("systemctl", "is-active", "--quiet", name).Run() == nil
	}
	return false
}

// hermesStartup runs once at server start: when Hermes is installed, restore
// its launcher and make sure the services run (in the image nothing else
// starts them after a pod restart).
func hermesStartup() {
	if hermesBinary() == "" {
		return
	}
	if err := ensureHermesLauncher(); err != nil {
		log.Printf("Hermes launcher: %s", err)
	}
	if hermesServiceRunning("hermes-gateway") && hermesDashboardRunning() {
		return
	}
	if err := hermesStartServices(); err != nil {
		log.Printf("Hermes services not started: %s", err)
	}
}

// handleHermesStatus serves GET /api/hermes/status for the Configure card.
func handleHermesStatus(w http.ResponseWriter, r *http.Request) {
	installed := hermesBinary() != ""
	writeJSON(w, map[string]interface{}{
		"installed": installed,
		"commit":    hermesCommit(),
		"gateway":   installed && hermesServiceRunning("hermes-gateway"),
		"dashboard": installed && hermesDashboardRunning(),
		"url":       hermesProxyPrefix + "/",
		"job":       hermesJob.snapshot(),
	})
}

// handleHermesInstall serves POST /api/hermes/install[?from=<step>]: install,
// repeat the install, or retry from a failed step.
func handleHermesInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !hermesJob.start(r.URL.Query().Get("from")) {
		writeJSONError(w, http.StatusConflict, "an install is already running, or the step is unknown")
		return
	}
	handleHermesStatus(w, r)
}

// handleHermesRestart serves POST /api/hermes/restart: restart both services.
func handleHermesRestart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := hermesStartServices(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	handleHermesStatus(w, r)
}
