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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// AI provider from main/.env: spec/336-ai-env.md.

// aiEnvSettings are AI_BASE_URL, AI_API_KEY and AI_CHAT_MODEL as set in .env.
type aiEnvSettings struct {
	BaseURL string
	APIKey  string
	Model   string
}

var (
	aiEnv aiEnvSettings
	// aiEnvTestFailed is set when the background model test fails and cleared
	// by the next successful one: while set, / shows the splash with the error.
	aiEnvTestFailed atomic.Bool
)

// captureAIEnv reads the three variables and removes them from the process
// environment. Every subprocess inherits that environment, and a variable
// there wins over an app's own .env, so leaving them would override what the
// app configured (and show the key in the terminal).
func captureAIEnv() {
	take := func(name string) string {
		value := strings.TrimSpace(os.Getenv(name))
		os.Unsetenv(name)
		return value
	}
	aiEnv = aiEnvSettings{
		BaseURL: strings.TrimRight(take("AI_BASE_URL"), "/"),
		APIKey:  take("AI_API_KEY"),
		Model:   take("AI_CHAT_MODEL"),
	}
}

func (s aiEnvSettings) missing() []string {
	var names []string
	for _, v := range [][2]string{
		{"AI_BASE_URL", s.BaseURL}, {"AI_API_KEY", s.APIKey}, {"AI_CHAT_MODEL", s.Model},
	} {
		if v[1] == "" {
			names = append(names, v[0])
		}
	}
	return names
}

func (s aiEnvSettings) hash() string {
	sum := sha256.Sum256([]byte(s.BaseURL + "\x00" + s.APIKey + "\x00" + s.Model))
	return hex.EncodeToString(sum[:])
}

// activeIn tells whether cfg is the configuration these settings produce, that
// is, the user has not chosen something else since.
func (s aiEnvSettings) activeIn(cfg *trustantConfig) bool {
	return len(s.missing()) == 0 && cfg != nil && cfg.Provider == "private" &&
		strings.TrimRight(cfg.BaseURL, "/") == s.BaseURL && cfg.APIKey == s.APIKey &&
		piDefaultModel(cfg) == s.Model
}

func aiEnvHashPath() string {
	return stateDir("ai-env.sha256")
}

// applyAIEnv configures the Private AI provider from .env. It does so once per
// set of values, so a provider chosen later in the UI survives a restart; it
// does it again when no provider is set. The hash is written last: a failure
// halfway is retried at the next start.
func applyAIEnv() (applied bool, err error) {
	missing := aiEnv.missing()
	if len(missing) == 3 {
		return false, nil
	}
	if len(missing) > 0 {
		return false, fmt.Errorf("%s not set in .env: all three AI variables are needed", strings.Join(missing, ", "))
	}
	if u, err := url.Parse(aiEnv.BaseURL); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false, fmt.Errorf("AI_BASE_URL is not an http(s) URL")
	}
	wsCfg, err := loadWorkspaceConfig()
	if err != nil {
		return false, err
	}
	previous, _ := os.ReadFile(aiEnvHashPath())
	if wsCfg.Provider != "" && strings.TrimSpace(string(previous)) == aiEnv.hash() {
		return false, nil
	}

	// Same endpoint: keep the models already discovered there.
	if wsCfg.Provider != "private" || strings.TrimRight(wsCfg.BaseURL, "/") != aiEnv.BaseURL || wsCfg.Models == nil {
		wsCfg.Models = map[string]*ModelLimits{}
	}
	if wsCfg.Models[aiEnv.Model] == nil {
		// The limits the splash gives to a Private AI model.
		wsCfg.Models[aiEnv.Model] = &ModelLimits{MaxToken: 131072, MaxOutput: 32768}
	}
	wsCfg.Provider = "private"
	wsCfg.BaseURL = aiEnv.BaseURL
	wsCfg.APIKey = aiEnv.APIKey
	wsCfg.Pi = &piConfig{Default: aiEnv.Model}
	if err := validatePiModelSelection(wsCfg); err != nil {
		return false, err
	}
	if err := saveWorkspaceConfig(wsCfg); err != nil {
		return false, err
	}
	merged, err := loadTrustantConfig()
	if err != nil {
		return false, err
	}
	if err := writePiGlobalConfig(merged); err != nil {
		return false, err
	}
	if err := syncAISharedVariables(merged); err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(aiEnvHashPath()), 0700); err != nil {
		return false, err
	}
	return true, os.WriteFile(aiEnvHashPath(), []byte(aiEnv.hash()+"\n"), 0600)
}

// checkAIEnv tests the model in the background, so a slow or unreachable
// endpoint does not delay the server. Hermes is here too: its CLI is slow.
func checkAIEnv(applied bool) {
	cfg, err := loadTrustantConfig()
	if err != nil || !aiEnv.activeIn(cfg) {
		return
	}
	if applied {
		if _, err := writeHermesConfig(cfg); err != nil {
			log.Printf("Hermes configuration not written: %s", err)
		}
	}
	test := runTestModel(cfg)
	aiEnvTestFailed.Store(!test.OK)
	if !test.OK {
		log.Printf("Warning: the AI model set in .env does not work: %s%s", test.Error, test.Warning)
	}
}

// skipSplash sends / to the app list while the provider comes from .env. The
// splash still shows for ?choose=1 (Change Provider), during the workspace
// initialization it reports on, and when the model test failed.
func skipSplash(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.URL.Path == "/" || r.URL.Path == "/index.html") && aiEnvReady(r) {
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/applist.html", http.StatusFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func aiEnvReady(r *http.Request) bool {
	if len(aiEnv.missing()) > 0 || aiEnvTestFailed.Load() || r.URL.Query().Get("choose") == "1" {
		return false
	}
	if _, err := os.Stat(initLockPath()); err == nil {
		return false
	}
	cfg, err := loadTrustantConfig()
	return err == nil && aiEnv.activeIn(cfg)
}
