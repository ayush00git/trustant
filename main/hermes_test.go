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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The dashboard checks Host and Origin and treats forwarded headers as a
// relay, so the proxy must look like a local client carrying the token.
func TestHermesProxyRewritesRequest(t *testing.T) {
	var got *http.Request
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(r.Context())
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Set-Cookie", "hermes=1")
		w.Write([]byte("dashboard"))
	}))
	defer stub.Close()
	old := hermesDashboardAddr
	hermesDashboardAddr = strings.TrimPrefix(stub.URL, "http://")
	defer func() { hermesDashboardAddr = old }()

	home := t.TempDir()
	t.Setenv("HERMES_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "dashboard.token"), []byte("tok123\n"), 0600); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "http://trustant.example.test/hermes/api/config?x=1", nil)
	req.Host = "trustant.example.test"
	req.Header.Set("Origin", "http://trustant.example.test")
	req.Header.Set("Cookie", authSessionCookie+"=secret")
	req.Header.Set(authCSRFHeader, "csrf")
	req.Header.Set("X-Forwarded-Host", "trustant.example.test")
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	handleHermesProxy(rec, req)

	if rec.Code != http.StatusOK || rec.Body.String() != "dashboard" {
		t.Fatalf("proxy = %d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Frame-Options") != "" || rec.Header().Get("Set-Cookie") != "" {
		t.Fatalf("response headers not stripped: %v", rec.Header())
	}
	if got.URL.Path != "/api/config" || got.URL.RawQuery != "x=1" {
		t.Fatalf("upstream URL = %s", got.URL)
	}
	if got.Host != hermesDashboardAddr || got.Header.Get("Origin") != "http://"+hermesDashboardAddr {
		t.Fatalf("Host = %q Origin = %q", got.Host, got.Header.Get("Origin"))
	}
	if got.Header.Get("Authorization") != "Bearer tok123" || got.Header.Get("X-Hermes-Session-Token") != "tok123" {
		t.Fatalf("token headers = %v", got.Header)
	}
	if got.Header.Get("X-Forwarded-Prefix") != "/hermes" {
		t.Fatalf("X-Forwarded-Prefix = %q", got.Header.Get("X-Forwarded-Prefix"))
	}
	for _, name := range []string{"Cookie", authCSRFHeader, "X-Forwarded-Host", "X-Forwarded-Proto", "X-Forwarded-For"} {
		if got.Header.Get(name) != "" {
			t.Fatalf("%s reached Hermes: %q", name, got.Header.Get(name))
		}
	}
}

func TestHermesProxyWhenDashboardIsDown(t *testing.T) {
	old := hermesDashboardAddr
	hermesDashboardAddr = "127.0.0.1:1"
	defer func() { hermesDashboardAddr = old }()
	rec := httptest.NewRecorder()
	handleHermesProxy(rec, httptest.NewRequest(http.MethodGet, "http://trustant.example.test/hermes/", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d", rec.Code)
	}
	if hermesDashboardRunning() {
		t.Fatal("dashboard reported running")
	}
}

// The dashboard holds provider keys: it needs the Trustant session, and its
// writes (which cannot carry the CSRF header) must still be same-origin.
func TestHermesProxyIsBehindTheSession(t *testing.T) {
	a := testAuthManager()
	mux := http.NewServeMux()
	a.registerRoutes(mux)
	mux.HandleFunc("/hermes/", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("hermes")) })
	handler := a.middleware(mux)

	anon := httptest.NewRecorder()
	handler.ServeHTTP(anon, authRequest(http.MethodGet, "http://trustant.example.test/hermes/", nil))
	if anon.Code == http.StatusOK {
		t.Fatal("dashboard served without a session")
	}

	cookie, _ := loginForTest(t, handler, "admin", "correct horse")
	post := func(origin string) int {
		req := authRequest(http.MethodPost, "http://trustant.example.test/hermes/api/config", nil)
		req.Header.Set("Origin", origin)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := post("http://trustant.example.test"); code != http.StatusOK {
		t.Fatalf("same-origin write = %d", code)
	}
	if code := post("http://evil.example.test"); code != http.StatusForbidden {
		t.Fatalf("cross-origin write = %d", code)
	}
}

func TestWriteHermesConfig(t *testing.T) {
	home := t.TempDir()
	bin := t.TempDir()
	t.Setenv("HERMES_HOME", home)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	log := filepath.Join(home, "calls.log")
	script := "#!/bin/sh\necho \"$HERMES_HOME $*\" >>" + log + "\n"
	if err := os.WriteFile(filepath.Join(bin, "hermes"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".env"), []byte("KEEP=1\n"+hermesAPIKeyEnv+"=old\n"), 0600); err != nil {
		t.Fatal(err)
	}

	cfg := &trustantConfig{BaseURL: "https://api.example.test/v1/", APIKey: "sk-secret", Pi: &piConfig{Default: "qwen3"}}
	written, err := writeHermesConfig(cfg)
	if err != nil || !written {
		t.Fatalf("writeHermesConfig = %v, %v", written, err)
	}
	calls, _ := os.ReadFile(log)
	for _, want := range []string{
		home + " config set model.provider custom",
		home + " config set model.base_url https://api.example.test/v1",
		home + " config set model.key_env " + hermesAPIKeyEnv,
		home + " config set model.default qwen3",
	} {
		if !strings.Contains(string(calls), want+"\n") {
			t.Fatalf("missing call %q in:\n%s", want, calls)
		}
	}
	if strings.Contains(string(calls), "sk-secret") {
		t.Fatal("API key passed on the command line")
	}
	env, _ := os.ReadFile(filepath.Join(home, ".env"))
	if string(env) != "KEEP=1\n"+hermesAPIKeyEnv+"=sk-secret\n" {
		t.Fatalf(".env = %q", env)
	}

	// No model chosen: nothing to write, not an error.
	if written, err := writeHermesConfig(&trustantConfig{}); err != nil || written {
		t.Fatalf("no model: %v, %v", written, err)
	}
}
