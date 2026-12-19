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
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Hermes Agent (spec/331-hermes.md). Its gateway and dashboard are services
// (systemd in the VM, supervisord in the image); TruACP spawns `hermes acp`.
// This file proxies the dashboard under /hermes/ and writes Hermes' model.

const (
	hermesProxyPrefix = "/hermes"
	// hermesAPIKeyEnv is the .env name config.yaml's model.key_env points to,
	// so the key is never on a command line.
	hermesAPIKeyEnv = "TRUSTANT_HERMES_API_KEY"
)

// hermesDashboardAddr is a var so tests can point the proxy at a stub.
var hermesDashboardAddr = "127.0.0.1:9119"

func hermesHome() string {
	if home := strings.TrimSpace(os.Getenv("HERMES_HOME")); home != "" {
		return home
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".hermes")
}

// hermesBinary finds the installer's wrapper; the server's PATH does not
// always include ~/.local/bin.
func hermesBinary() string {
	if path, err := exec.LookPath("hermes"); err == nil {
		return path
	}
	home, _ := os.UserHomeDir()
	path := filepath.Join(home, ".local", "bin", "hermes")
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		return path
	}
	return ""
}

// hermesDashboardToken reads the token the dashboard service was started with
// (HERMES_DASHBOARD_SESSION_TOKEN=file:<this path>), written by setup.sh and
// image/start.sh.
func hermesDashboardToken() string {
	data, err := os.ReadFile(filepath.Join(hermesHome(), "dashboard.token"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func hermesDashboardRunning() bool {
	conn, err := net.DialTimeout("tcp", hermesDashboardAddr, 300*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// handleHermesStatus serves /api/hermes/status for the Configure card.
func handleHermesStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]interface{}{
		"installed": hermesBinary() != "",
		"running":   hermesDashboardRunning(),
		"url":       hermesProxyPrefix + "/",
	})
}

// hermesRelayHeaders are dropped so the dashboard sees a plain local client
// plus the one prefix header it needs to rewrite its asset URLs.
var hermesRelayHeaders = []string{
	"Forwarded", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Forwarded-Port",
	"X-Forwarded-Server", "X-Real-Ip", "Cf-Connecting-Ip", "Cf-Ray", "True-Client-Ip", "Via",
}

// handleHermesProxy serves /hermes/: the Hermes dashboard, same origin as
// Configure and behind the Trustant session (auth.go), which is its only
// login. The dashboard is bound to loopback and checks Host and Origin, so
// both are rewritten to its own address.
func handleHermesProxy(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == hermesProxyPrefix {
		http.Redirect(w, r, hermesProxyPrefix+"/", http.StatusFound)
		return
	}
	token := hermesDashboardToken()
	target := &url.URL{Scheme: "http", Host: hermesDashboardAddr}
	proxy := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			req.URL.Path = strings.TrimPrefix(req.URL.Path, hermesProxyPrefix)
			req.URL.RawPath = ""
			req.Host = target.Host
			for _, name := range hermesRelayHeaders {
				req.Header.Del(name)
			}
			req.Header["X-Forwarded-For"] = nil // stop ReverseProxy adding it
			req.Header.Set("X-Forwarded-Prefix", hermesProxyPrefix)
			if req.Header.Get("Origin") != "" {
				req.Header.Set("Origin", target.String())
			}
			req.Header.Del("Referer")
			// The Trustant session must not reach Hermes.
			req.Header.Del("Cookie")
			req.Header.Del(authCSRFHeader)
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("X-Hermes-Session-Token", token)
				if strings.EqualFold(req.Header.Get("Upgrade"), "websocket") {
					query := req.URL.Query()
					query.Set("token", token)
					req.URL.RawQuery = query.Encode()
				}
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("X-Frame-Options")
			resp.Header.Del("Set-Cookie")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, "Hermes admin is not running", http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(w, r)
}

// writeHermesConfig points Hermes at the provider and model chosen in
// Configure, through Hermes' own `config set` so the rest of config.yaml is
// kept. A missing Hermes is not an error: written reports whether it was done.
func writeHermesConfig(cfg *trustantConfig) (written bool, err error) {
	bin := hermesBinary()
	model := piDefaultModel(cfg)
	if bin == "" || model == "" {
		return false, nil
	}
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		apiKey = "dummy"
	}
	if err := upsertEnvFileValue(filepath.Join(hermesHome(), ".env"), hermesAPIKeyEnv, apiKey); err != nil {
		return false, err
	}
	for _, kv := range [][2]string{
		{"model.provider", "custom"},
		{"model.base_url", piBaseURL(cfg)},
		{"model.key_env", hermesAPIKeyEnv},
		{"model.default", model},
	} {
		cmd := exec.Command(bin, "config", "set", kv[0], kv[1])
		cmd.Env = append(os.Environ(), "HERMES_HOME="+hermesHome())
		if out, err := cmd.CombinedOutput(); err != nil {
			return false, fmt.Errorf("hermes config set %s: %v: %s", kv[0], err, strings.TrimSpace(string(out)))
		}
	}
	return true, nil
}

// upsertEnvFileValue sets NAME=value in a dotenv file, keeping the other lines.
func upsertEnvFileValue(path, name, value string) error {
	var lines []string
	if data, err := os.ReadFile(path); err == nil {
		for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), name+"=") {
				lines = append(lines, line)
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	lines = append(lines, name+"="+value)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
