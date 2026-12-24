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
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// piConfig holds the single coding model selected for Pi. Pi has no secondary
// "small model" role, so keeping a second field would create configuration that
// the runtime cannot consume.
type piConfig struct {
	Default string `json:"default"`
}

// ModelLimits is the per-model hint block from /api/v2/status and what we
// persist in trustant.json under the active provider's `models` map.
// All three fields are optional (omitempty); zero values are dropped.
type ModelLimits struct {
	MaxToken         int                `json:"maxToken,omitempty"`
	MaxInput         int                `json:"maxInput,omitempty"`
	MaxOutput        int                `json:"maxOutput,omitempty"`
	Reasoning        *bool              `json:"reasoning,omitempty"`
	ThinkingLevelMap map[string]*string `json:"thinkingLevelMap,omitempty"`
	Enabled          *bool              `json:"enabled,omitempty"`
	Recommended      bool               `json:"recommended,omitempty"`
	Roles            []string           `json:"roles,omitempty"`
	Reason           string             `json:"reason,omitempty"`
}

// UnmarshalJSON accepts the new object form AND the legacy "256K" string form
// so workspace trustant.json files written by older builds keep loading.
func (m *ModelLimits) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		n, err := parseContextSize(s)
		if err != nil || n == 0 {
			*m = ModelLimits{}
			return nil
		}
		*m = ModelLimits{MaxToken: n}
		return nil
	}
	type raw ModelLimits
	var r raw
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	*m = ModelLimits(r)
	return nil
}

// AppConfig holds per-app configuration within trustant.json
type AppConfig struct {
	Password string `json:"password"`
	// Templates is the notebook/templates repository inherited from the
	// application starter this app was created from. It overrides the global
	// notebook.repository for this app only; empty means "use the global one".
	// See spec/15-starters.md.
	Templates string `json:"templates,omitempty"`
	// Source records how the app was created; "lovable" for a converted
	// Lovable project (spec/21-lovable.md). Empty for every other source.
	Source string `json:"source,omitempty"`
	// Bootstrap names a template.md the next launch auto-runs once in TruACP;
	// launch clears it after starting TruACP (spec/4-launch.md).
	Bootstrap   string            `json:"bootstrap,omitempty"`
	Development map[string]string `json:"development"`
	Production  map[string]string `json:"production"`
}

// GitConfig holds git user configuration
type GitConfig struct {
	User  string `json:"user"`
	Email string `json:"email"`
}

// NotebookConfig contains the non-secret GitHub source selected in Configure.
// The write token is stored separately under WorkspaceDir and never serialized
// into trustant.json or returned to the browser.
type NotebookConfig struct {
	Repository string `json:"repository,omitempty"`
	Ref        string `json:"ref,omitempty"`
}

// trustantConfig represents the structure of trustant.json
type trustantConfig struct {
	Provider string `json:"provider,omitempty"`
	// BaseURL and APIKey are the top-level provider credentials.
	// Ollama: BaseURL="http://localhost:11434/v1", APIKey="dummy".
	// Trustant: posted by the ai-proxy registration iframe.
	BaseURL string `json:"base_url,omitempty"`
	APIKey  string `json:"api_key,omitempty"`
	// License is the signed "lic_<payload>.<sig>" token gating git push and
	// production publishing. Workspace-only, like Provider and Apps: the base
	// trustant.json never carries it. See spec/14-license.md.
	License string `json:"license,omitempty"`
	// LicenseHost, LicenseEmail and ProvisioningToken drive "Create App on
	// <host>" in the publish modal. Host and email are filled from the license
	// when one is saved and stay editable on Configure; the token is a secret
	// and never returned to the browser. See spec/6-publish.md.
	LicenseHost       string `json:"license_host,omitempty"`
	LicenseEmail      string `json:"license_email,omitempty"`
	ProvisioningToken string `json:"provisioning_token,omitempty"`
	// ModelVersions is keyed by provider name ("ollama", "trustant", ...) and
	// stores the last per-provider `modelsVersion` value seen from /api/v2/status.
	// On every splash boot and every applist load the frontend compares the
	// live value against this map; only a version mismatch routes the user
	// through configure.html?reselect=1. A different Pi default is a valid user
	// choice and must not be treated as catalog drift.
	ModelVersions map[string]int          `json:"model_versions,omitempty"`
	Models        map[string]*ModelLimits `json:"models,omitempty"`
	Pi            *piConfig               `json:"pi,omitempty"`
	Git           *GitConfig              `json:"git,omitempty"`
	Notebook      *NotebookConfig         `json:"notebook,omitempty"`
	Apps          map[string]*AppConfig   `json:"apps,omitempty"`
	Current       string                  `json:"current,omitempty"`
	// MCP is the MCP entry point's own state: the app it works on, chosen by
	// the user in the apps view, independent of the UI's Current. See
	// spec/22-mcpserver.md.
	MCP *mcpWorkspaceConfig `json:"mcp,omitempty"`
	// PredefinedEnv is a palette of name/value pairs the user maintains on the
	// Configure page. It is NEVER applied to an application on its own: the only
	// path into an app is the "Use predefined values" button in the
	// missing-variables editor, followed by an explicit save. Nothing here is an
	// input to generateAppEnvFiles or pendingImports — a predefined value that
	// silently satisfied a required key would reach the app without the user ever
	// seeing it. See spec/2a-config.md.
	// PredefinedEnv is the workspace-wide pool the Configure page calls "Shared
	// Variables". It holds two kinds of entry: values the user typed by hand,
	// and values resolved from apps' .env.shared declarations (see shared.go).
	//
	// It is applied to an application ONLY for a variable the app already
	// declares and left empty — never as a source of new variables. An app that
	// does not name a pool variable never sees it. See spec/2a-config.md.
	PredefinedEnv map[string]string `json:"predefined_env,omitempty"`

	// SharedProduction is the production pool: apihost → producing app →
	// secrets. Service credentials on api.nuvolaris.io have nothing to do with
	// those on openserverless.dev — same variable name, different cluster,
	// different secret — so values are kept per host. Ownership is the app key,
	// not a name prefix, so an app's exports are found (and pruned) exactly.
	// Host keys are normalized by sharedHostKey. Written only by a publish
	// (resolveProductionShared). See spec/18-shared.md.
	SharedProduction map[string]map[string]map[string]string `json:"shared_production,omitempty"`

	// LegacyPredefinedEnvProduction is the pre-#9 flat per-host pool. It is
	// only ever read: migrateSharedProduction folds it into SharedProduction on
	// load and clears it, so the next save drops the key.
	LegacyPredefinedEnvProduction map[string]map[string]string `json:"predefined_env_production,omitempty"`

	// RegisterURL is populated at GET-time from the AIP_REGISTER_URL env var
	// (mandatory at startup). It points at the proxy's registration UI; the
	// top-up form lives at <register_url>/top-up. Not persisted.
	RegisterURL string `json:"register_url,omitempty"`
}

// UnmarshalJSON tolerates the legacy singular `model_version` field by
// folding it into ModelVersions under the active provider key. Lets existing
// workspace trustant.json files written by older builds load cleanly.
func (c *trustantConfig) UnmarshalJSON(data []byte) error {
	type alias trustantConfig
	aux := &struct {
		LegacyModelVersion *int `json:"model_version,omitempty"`
		*alias
	}{alias: (*alias)(c)}
	if err := json.Unmarshal(data, aux); err != nil {
		return err
	}
	if aux.LegacyModelVersion != nil && *aux.LegacyModelVersion != 0 {
		if c.ModelVersions == nil {
			c.ModelVersions = map[string]int{}
		}
		key := c.Provider
		if key == "" {
			key = "_legacy"
		}
		if _, ok := c.ModelVersions[key]; !ok {
			c.ModelVersions[key] = *aux.LegacyModelVersion
		}
	}
	return nil
}

func developmentAPIHost() string {
	for _, key := range []string{"OPS_APIHOST", "APIHOST", "TRUSTANT_DEFAULT_APIHOST", "OPERATOR_CONFIG_APIHOST"} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			if !strings.HasPrefix(value, "http://") && !strings.HasPrefix(value, "https://") {
				proto := strings.TrimSpace(os.Getenv("OPERATOR_CONFIG_HOSTPROTOCOL"))
				if proto != "https" {
					proto = "http"
				}
				value = proto + "://" + value
			}
			return strings.TrimRight(value, "/")
		}
	}
	if path := apihostFilePath(); path != "" {
		if data, err := os.ReadFile(path); err == nil {
			if value := strings.TrimSpace(string(data)); value != "" {
				return strings.TrimRight(value, "/")
			}
		}
	}
	return "http://miniops.me"
}

// apihostFilePath returns the OS-specific path to the user-level apihost file,
// or "" if the platform has no defined location.
func apihostFilePath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return apihostFilePathFor(runtime.GOOS, home,
		os.Getenv("APPDATA"), os.Getenv("XDG_CONFIG_HOME"))
}

// apihostFilePathFor resolves the apihost file location for a given platform.
// Split out from apihostFilePath so the per-OS layout is testable without
// building for each GOOS. Returns "" when the location cannot be determined.
//
// The Linux path is the one start.sh writes on a native host (no Trustant
// macOS app, so no "Application Support" dir); leaving it empty would make the
// server silently ignore the file and fall back to http://miniops.me.
func apihostFilePathFor(goos, home, appData, xdgConfigHome string) string {
	switch goos {
	case "darwin":
		if home == "" {
			return ""
		}
		return filepath.Join(home, "Library", "Application Support", "Trustant", "apihost")
	case "windows":
		appData = strings.TrimSpace(appData)
		if appData == "" {
			return ""
		}
		return filepath.Join(appData, "Trustant", "apihost")
	case "linux":
		if xdg := strings.TrimSpace(xdgConfigHome); xdg != "" {
			return filepath.Join(xdg, "trustant", "apihost")
		}
		if home == "" {
			return ""
		}
		return filepath.Join(home, ".config", "trustant", "apihost")
	default:
		return ""
	}
}

// loadBaseConfig reads the app-root trustant.json (immutable defaults)
func loadBaseConfig() (*trustantConfig, error) {
	data, err := os.ReadFile("trustant.json")
	if err != nil {
		return nil, fmt.Errorf("failed to read base trustant.json: %w", err)
	}
	var cfg trustantConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse base trustant.json: %w", err)
	}
	migrateSharedProduction(&cfg)
	return &cfg, nil
}

// loadWorkspaceConfig reads the workspace trustant.json (overrides)
func loadWorkspaceConfig() (*trustantConfig, error) {
	configPath := filepath.Join(WorkspaceDir, "trustant.json")
	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return &trustantConfig{}, nil
		}
		return nil, fmt.Errorf("failed to read workspace trustant.json: %w", err)
	}
	var cfg trustantConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse workspace trustant.json: %w", err)
	}
	migrateSharedProduction(&cfg)
	return &cfg, nil
}

// mergeConfigs merges workspace overrides onto base config.
// Non-nil/non-empty workspace fields override base fields.
// Maps are merged key-by-key (workspace keys override base keys).
func mergeConfigs(base, override *trustantConfig) *trustantConfig {
	result := *base // shallow copy

	if override.Provider != "" {
		result.Provider = override.Provider
	}

	if override.BaseURL != "" {
		result.BaseURL = override.BaseURL
	}

	if override.APIKey != "" {
		result.APIKey = override.APIKey
	}

	if len(override.ModelVersions) > 0 {
		merged := make(map[string]int)
		for k, v := range base.ModelVersions {
			merged[k] = v
		}
		for k, v := range override.ModelVersions {
			merged[k] = v
		}
		result.ModelVersions = merged
	}

	if len(override.Models) > 0 {
		merged := make(map[string]*ModelLimits)
		for k, v := range base.Models {
			merged[k] = v
		}
		for k, v := range override.Models {
			merged[k] = v
		}
		result.Models = merged
	}

	if override.Pi != nil {
		result.Pi = override.Pi
	}

	if override.Git != nil {
		result.Git = override.Git
	}

	if override.Notebook != nil {
		notebook := NotebookConfig{}
		if base.Notebook != nil {
			notebook = *base.Notebook
		}
		if override.Notebook.Repository != "" {
			notebook.Repository = override.Notebook.Repository
		}
		if override.Notebook.Ref != "" {
			notebook.Ref = override.Notebook.Ref
		}
		result.Notebook = &notebook
	}

	if override.Apps != nil {
		result.Apps = override.Apps
	}

	// Key-by-key, following ModelVersions/Models rather than the whole-map
	// replacement used for Apps: spec/2a-config.md documents maps as merging
	// key-by-key, and a base-supplied default should survive a workspace that
	// defines its own predefined variables.
	if len(override.PredefinedEnv) > 0 {
		merged := make(map[string]string)
		for k, v := range base.PredefinedEnv {
			merged[k] = v
		}
		for k, v := range override.PredefinedEnv {
			merged[k] = v
		}
		result.PredefinedEnv = merged
	}

	// Host by host, then app by app: two installations' bases could each know a
	// different cluster, and neither should erase the other. Within one app the
	// override's map wins whole — a publish replaces an app's secrets, it never
	// merges them.
	if len(override.SharedProduction) > 0 {
		merged := make(map[string]map[string]map[string]string)
		for _, layer := range []map[string]map[string]map[string]string{base.SharedProduction, override.SharedProduction} {
			for host, apps := range layer {
				if merged[host] == nil {
					merged[host] = make(map[string]map[string]string)
				}
				for app, vars := range apps {
					copied := make(map[string]string, len(vars))
					for k, v := range vars {
						copied[k] = v
					}
					merged[host][app] = copied
				}
			}
		}
		result.SharedProduction = merged
	}

	return &result
}

// loadTrustantConfig loads merged config (base + workspace overrides).
// The AIP_REGISTER_URL env var (mandatory at startup) is exposed on the
// returned config as RegisterURL; it is not persisted.
func loadTrustantConfig() (*trustantConfig, error) {
	base, err := loadBaseConfig()
	if err != nil {
		return nil, err
	}
	ws, err := loadWorkspaceConfig()
	if err != nil {
		return nil, err
	}
	cfg := mergeConfigs(base, ws)
	cfg.RegisterURL = AIPRegisterURL
	return cfg, nil
}

// saveWorkspaceConfig writes only the workspace trustant.json
func saveWorkspaceConfig(cfg *trustantConfig) error {
	formatted, err := json.MarshalIndent(cfg, "", "    ")
	if err != nil {
		return fmt.Errorf("failed to format configuration: %w", err)
	}
	configPath := filepath.Join(WorkspaceDir, "trustant.json")
	if err := os.MkdirAll(WorkspaceDir, 0755); err != nil {
		return fmt.Errorf("failed to create workspace dir: %w", err)
	}
	return os.WriteFile(configPath, formatted, 0644)
}

const (
	defaultNotebookRepository = "trustable-ai/templates"
	defaultNotebookRef        = "main"
)

func notebookGitHubTokenPath() string {
	return stateDir("secrets", "notebook-github-token")
}

func readNotebookGitHubToken() (string, error) {
	data, err := os.ReadFile(notebookGitHubTokenPath())
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("failed to read notebook GitHub token: %w", err)
	}
	return strings.TrimSpace(string(data)), nil
}

func validateNotebookGitHubTokenUpdate(token string) (string, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", nil
	}
	if strings.ContainsAny(token, " \t\r\n") {
		return "", fmt.Errorf("notebook GitHub token cannot contain whitespace")
	}
	return token, nil
}

func updateNotebookGitHubToken(token string, clear bool) error {
	path := notebookGitHubTokenPath()
	if clear {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to clear notebook GitHub token: %w", err)
		}
		return nil
	}
	token, err := validateNotebookGitHubTokenUpdate(token)
	if err != nil {
		return err
	}
	if token == "" {
		return nil
	}
	secretDir := filepath.Dir(path)
	if err := os.MkdirAll(secretDir, 0700); err != nil {
		return fmt.Errorf("failed to create notebook secret directory: %w", err)
	}
	if err := os.Chmod(secretDir, 0700); err != nil {
		return fmt.Errorf("failed to protect notebook secret directory: %w", err)
	}
	if err := os.WriteFile(path, []byte(token), 0600); err != nil {
		return fmt.Errorf("failed to save notebook GitHub token: %w", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		return fmt.Errorf("failed to protect notebook GitHub token: %w", err)
	}
	return nil
}

func isNotebookRepositorySegment(value string) bool {
	if value == "" || len(value) > 100 {
		return false
	}
	for index, char := range value {
		alphaNumeric := char >= 'a' && char <= 'z' ||
			char >= 'A' && char <= 'Z' ||
			char >= '0' && char <= '9'
		if index == 0 || index == len(value)-1 {
			if !alphaNumeric {
				return false
			}
			continue
		}
		if !alphaNumeric && char != '.' && char != '_' && char != '-' {
			return false
		}
	}
	return true
}

func normalizeNotebookRepository(value string) (string, error) {
	value = strings.TrimSpace(value)
	lower := strings.ToLower(value)
	for _, prefix := range []string{"https://github.com/", "http://github.com/"} {
		if strings.HasPrefix(lower, prefix) {
			value = value[len(prefix):]
			break
		}
	}
	if strings.Contains(value, "://") {
		return "", fmt.Errorf("notebook source must use github.com")
	}
	value = strings.Trim(strings.TrimSuffix(value, ".git"), "/")
	parts := strings.Split(value, "/")
	if len(parts) != 2 ||
		!isNotebookRepositorySegment(parts[0]) ||
		!isNotebookRepositorySegment(parts[1]) {
		return "", fmt.Errorf("notebook source must be owner/repository or a GitHub repository URL")
	}
	return parts[0] + "/" + parts[1], nil
}

func normalizeNotebookRef(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		value = defaultNotebookRef
	}
	if len(value) > 200 ||
		strings.HasPrefix(value, "/") ||
		strings.HasSuffix(value, "/") ||
		strings.Contains(value, "..") ||
		strings.Contains(value, "\\") {
		return "", fmt.Errorf("invalid notebook branch/ref")
	}
	hasAlphaNumeric := false
	for _, char := range value {
		alphaNumeric := char >= 'a' && char <= 'z' ||
			char >= 'A' && char <= 'Z' ||
			char >= '0' && char <= '9'
		if alphaNumeric {
			hasAlphaNumeric = true
			continue
		}
		if char != '.' && char != '_' && char != '/' && char != '-' {
			return "", fmt.Errorf("invalid notebook branch/ref")
		}
	}
	if !hasAlphaNumeric {
		return "", fmt.Errorf("invalid notebook branch/ref")
	}
	return value, nil
}

func normalizeNotebookConfig(cfg *trustantConfig) error {
	if cfg.Notebook == nil {
		cfg.Notebook = &NotebookConfig{
			Repository: defaultNotebookRepository,
			Ref:        defaultNotebookRef,
		}
	}
	repository, err := normalizeNotebookRepository(cfg.Notebook.Repository)
	if err != nil {
		return err
	}
	ref, err := normalizeNotebookRef(cfg.Notebook.Ref)
	if err != nil {
		return err
	}
	cfg.Notebook.Repository = repository
	cfg.Notebook.Ref = ref
	return nil
}

// notebookRuntimeEnvironment resolves the notebook source for a launched app.
// An app created from a starter carries that starter's templates repository in
// apps.<name>.templates, which takes precedence over the global
// notebook.repository. Pass an empty app name for the global value.
func notebookRuntimeEnvironment(app string) ([]string, error) {
	cfg, err := loadTrustantConfig()
	if err != nil {
		return nil, err
	}
	if err := normalizeNotebookConfig(cfg); err != nil {
		return nil, err
	}
	repository := cfg.Notebook.Repository
	if app != "" && cfg.Apps != nil {
		if appCfg := cfg.Apps[app]; appCfg != nil && strings.TrimSpace(appCfg.Templates) != "" {
			// Already normalized when stored; ignore a value that somehow is not.
			if normalized, err := normalizeNotebookRepository(appCfg.Templates); err == nil {
				repository = normalized
			} else {
				log.Printf("Warning: app %s has an invalid templates repository %q, using the global default", app, appCfg.Templates)
			}
		}
	}
	token, err := readNotebookGitHubToken()
	if err != nil {
		return nil, err
	}
	return []string{
		"NOTEBOOK_GITHUB_REPOSITORY=" + repository,
		"NOTEBOOK_GITHUB_REF=" + cfg.Notebook.Ref,
		"NOTEBOOK_GITHUB_TOKEN=" + token,
	}, nil
}

func configurationPayload(cfg *trustantConfig) (map[string]interface{}, error) {
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(encoded, &payload); err != nil {
		return nil, err
	}
	notebook, _ := payload["notebook"].(map[string]interface{})
	if notebook == nil {
		notebook = map[string]interface{}{}
	}
	token, err := readNotebookGitHubToken()
	if err != nil {
		return nil, err
	}
	notebook["has_token"] = token != ""
	payload["notebook"] = notebook
	// Read-only defaults of the Private AI form; a POST does not store them.
	if defaults := aiEnv.payload(); defaults != nil {
		payload["ai_env"] = defaults
	}
	return payload, nil
}

// modelLimitsEqual reports whether two map[string]*ModelLimits values have
// identical key sets and identical per-model hint blocks. Nil pointers compare
// equal to nil pointers. Used by the preflight migration to detect whether a
// workspace `models` override is just a copy of the base config.
func modelLimitsEqual(a, b map[string]*ModelLimits) bool {
	if len(a) != len(b) {
		return false
	}
	for k, av := range a {
		bv, ok := b[k]
		if !ok {
			return false
		}
		if av == nil && bv == nil {
			continue
		}
		if av == nil || bv == nil {
			return false
		}
		if av.MaxToken != bv.MaxToken ||
			av.MaxInput != bv.MaxInput ||
			av.MaxOutput != bv.MaxOutput ||
			!boolPtrEqual(av.Reasoning, bv.Reasoning) ||
			!stringPtrMapsEqual(av.ThinkingLevelMap, bv.ThinkingLevelMap) ||
			!boolPtrEqual(av.Enabled, bv.Enabled) ||
			av.Recommended != bv.Recommended ||
			av.Reason != bv.Reason ||
			!stringSlicesEqual(av.Roles, bv.Roles) {
			return false
		}
	}
	return true
}

func boolPtrEqual(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func stringPtrMapsEqual(a, b map[string]*string) bool {
	if len(a) != len(b) {
		return false
	}
	for key, av := range a {
		bv, ok := b[key]
		if !ok {
			return false
		}
		if av == nil || bv == nil {
			if av != nil || bv != nil {
				return false
			}
			continue
		}
		if *av != *bv {
			return false
		}
	}
	return true
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// parseContextSize parses a context size string like "256K" or "512"
func parseContextSize(s string) (int, error) {
	s = strings.TrimSpace(s)
	upper := strings.ToUpper(s)
	if strings.HasSuffix(upper, "K") {
		val, err := strconv.Atoi(upper[:len(upper)-1])
		if err != nil {
			return 0, err
		}
		return val * 1024, nil
	}
	return strconv.Atoi(s)
}

func modelHasRole(limits *ModelLimits, roles ...string) bool {
	if limits == nil {
		return false
	}
	for _, got := range limits.Roles {
		got = strings.ToLower(strings.TrimSpace(got))
		for _, want := range roles {
			if got == strings.ToLower(want) {
				return true
			}
		}
	}
	return false
}

func modelAllowedForPi(provider, modelID string, limits *ModelLimits) (bool, string) {
	name := strings.ToLower(strings.TrimSpace(modelID))
	if name == "" {
		return false, "model id is empty"
	}
	if limits != nil && limits.Enabled != nil && !*limits.Enabled {
		reason := strings.TrimSpace(limits.Reason)
		if reason == "" {
			reason = "disabled by model catalog"
		}
		return false, reason
	}
	if modelHasRole(limits, "embedding", "embed", "rerank", "vector") {
		return false, "not a chat/coding model"
	}
	// Catalogs may still use the historical "opencode" role. It describes model
	// capability rather than a runtime dependency, so accept it during the Pi
	// cutover while all newly emitted configuration remains Pi-native.
	if modelHasRole(limits, "opencode", "agent", "coding", "chat") {
		return true, ""
	}

	blockedNameParts := []string{
		"embedding",
		"embed-text",
		"nomic-embed",
		"gte-",
		"bge-",
		"rerank",
		"/tiny:",
		"/small:",
		"flash:e4b",
		"whisper",
		"tts",
		"vision",
		"audio",
	}
	for _, part := range blockedNameParts {
		if strings.Contains(name, part) {
			return false, "not suitable for Pi agent work"
		}
	}

	// No parameter-size gate (issue #233): any chat model the endpoint serves
	// is offered; the user's hardware (GPU VRAM) is the only size limit.
	return true, ""
}

func validatePiModelSelection(cfg *trustantConfig) error {
	if cfg == nil {
		return nil
	}
	models := cfg.Models
	defaultModel := ""
	if cfg.Pi != nil {
		defaultModel = strings.TrimSpace(cfg.Pi.Default)
	}

	// The own-host Ollama choice intentionally persists an empty model set
	// first; configure.html discovers models in the next step.
	if len(models) == 0 && defaultModel == "" {
		// Trustant Cloud is catalog-backed and has no deferred discovery page.
		// Rejecting its empty state here prevents a partial status response or
		// legacy payload from being saved and failing later in testmodel.
		if cfg.Provider == "trustant" {
			return fmt.Errorf("Trustant model catalog is empty")
		}
		return nil
	}
	// Private AI discovers its models in the splash dialog but deliberately
	// leaves pi.default empty: a user-supplied endpoint publishes no metadata
	// saying which model suits coding, so the user picks it on
	// configure.html?setup=1. Models-without-a-default is therefore a valid
	// intermediate state for this provider only.
	if defaultModel == "" && cfg.Provider == "private" {
		return nil
	}
	if defaultModel == "" {
		return fmt.Errorf("pi.default model must be selected")
	}
	limits, ok := models[defaultModel]
	if !ok {
		return fmt.Errorf("pi.default model %q is not in the configured model list", defaultModel)
	}
	if ok, reason := modelAllowedForPi(cfg.Provider, defaultModel, limits); !ok {
		return fmt.Errorf("pi.default model %q is not allowed: %s", defaultModel, reason)
	}
	return nil
}

// numberWithExtPattern matches a number followed by a size suffix like "480b", "1.7b", "123b"
var numberWithExtPattern = regexp.MustCompile(`^(\d+\.?\d*[a-zA-Z]+)$`)

// modelDisplayName converts a model id to a display name
// Split on "-" and ":", capitalize each part, put numbers with extensions in parentheses
// Example: qwen3-coder:480b-cloud => Qwen3 Coder (480B) Cloud
func modelDisplayName(modelID string) string {
	parts := strings.FieldsFunc(modelID, func(r rune) bool {
		return r == '-' || r == ':'
	})
	var result []string
	for _, p := range parts {
		if numberWithExtPattern.MatchString(p) {
			result = append(result, "("+strings.ToUpper(p)+")")
		} else {
			// Capitalize first letter
			runes := []rune(p)
			if len(runes) > 0 {
				runes[0] = unicode.ToUpper(runes[0])
			}
			result = append(result, string(runes))
		}
	}
	return strings.Join(result, " ")
}

// resolveOllamaRoot returns the HTTP root for talking to Ollama (i.e. the
// base used to build /api/show, /api/pull, /api/tags) and a flag indicating
// whether the user has pointed Trustant at their own remote host.
//
// "Own host" means cfg.BaseURL is set AND its host is neither the in-VM
// embedded Ollama (localhost / 127.0.0.1 / "ollama") at port 11434. In that
// case we return cfg.BaseURL stripped of its /v1 suffix. Otherwise we fall
// back to the OLLAMA_ENDPOINT loaded by preflight.
func resolveOllamaRoot(cfg *trustantConfig) (root string, isOwnHost bool) {
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" {
		return OllamaEndpoint, false
	}
	stripped := strings.TrimSuffix(strings.TrimRight(base, "/"), "/v1")
	parsed, err := url.Parse(stripped)
	if err != nil || parsed.Host == "" {
		return OllamaEndpoint, false
	}
	host := parsed.Hostname()
	switch host {
	case "localhost", "127.0.0.1", "ollama":
		return OllamaEndpoint, false
	}
	return stripped, true
}

// normalizeOllamaModelName collapses the two spellings Ollama uses for the same
// model: a model pulled as "foo" is reported by /api/tags as "foo:latest".
func normalizeOllamaModelName(name string) string {
	return strings.TrimSuffix(strings.TrimSpace(name), ":latest")
}

// ollamaTagNames returns the raw model names reported by GET <root>/api/tags.
func ollamaTagNames(root string, timeout time.Duration) ([]string, error) {
	client := &http.Client{Timeout: timeout}
	resp, err := client.Get(strings.TrimRight(root, "/") + "/api/tags")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	var payload struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(payload.Models))
	for _, m := range payload.Models {
		if name := strings.TrimSpace(m.Name); name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

// mergeLocalOllamaModels adds every model installed on the built-in Ollama to
// cfg.Models (issue #233). The internal-Ollama list is otherwise only the
// status.ollama catalog, so a model the user pulled themselves (any size) would
// never be offered. Catalog entries keep their limits; new entries get the Pi
// defaults. Own-host Ollama and other providers are untouched (they discover
// their list via /api/discover-models). Failures are logged and ignored.
func mergeLocalOllamaModels(cfg *trustantConfig) {
	if cfg == nil || cfg.Provider != "ollama" {
		return
	}
	root, isOwnHost := resolveOllamaRoot(cfg)
	if isOwnHost || strings.TrimSpace(root) == "" {
		return
	}
	names, err := ollamaTagNames(root, 3*time.Second)
	if err != nil {
		log.Printf("local ollama models: %s/api/tags: %v", root, err)
		return
	}
	have := make(map[string]bool, len(cfg.Models))
	for name := range cfg.Models {
		have[normalizeOllamaModelName(name)] = true
	}
	for _, name := range names {
		if have[normalizeOllamaModelName(name)] {
			continue
		}
		if cfg.Models == nil {
			cfg.Models = map[string]*ModelLimits{}
		}
		cfg.Models[name] = &ModelLimits{MaxToken: piDefaultContextWindow, MaxOutput: piDefaultMaxOutput}
		have[normalizeOllamaModelName(name)] = true
	}
}

// installedOllamaModels lists the model names already present on the target
// Ollama endpoint via GET <root>/api/tags. A failure returns a nil set and a
// non-nil error: callers fall back to pulling everything rather than silently
// skipping an install that never happened.
func installedOllamaModels(root string) (map[string]bool, error) {
	names, err := ollamaTagNames(root, 10*time.Second)
	if err != nil {
		return nil, err
	}
	installed := make(map[string]bool, len(names)*2)
	for _, name := range names {
		installed[name] = true
		installed[normalizeOllamaModelName(name)] = true
	}
	return installed, nil
}

const (
	piLocalProviderName    = "local"
	piOllamaProviderName   = "ollama"
	piTrustantProviderName = "trustant"
	// Pi resolves this reference through auth.json, keeping the real secret out
	// of the model catalog regardless of the selected provider origin.
	piAPIKeyRef = "$OPENAI_API_KEY"
	// Limits used when the catalog reports none. These are two unrelated
	// budgets and are named separately so a future edit cannot move both at
	// once: the context window was raised from 32768 because a provider whose
	// catalog carries no size (own-host OpenAI-compatible endpoints) was being
	// pinned to 32K against a model that usually supports far more, while
	// raising the output budget would over-claim capacity on models that cap
	// lower. Both are user-editable per model in Configure.
	piDefaultContextWindow = 128000
	piDefaultMaxOutput     = 32768
)

// piProviderNameForConfig keeps Pi's provider prefix aligned with the source
// boundary shown to users: status-backed catalogs retain their product name,
// while user-supplied/direct endpoints share the neutral "local" namespace.
func piProviderNameForConfig(cfg *trustantConfig) string {
	if cfg == nil {
		return piLocalProviderName
	}
	switch cfg.Provider {
	case "trustant":
		return piTrustantProviderName
	case "ollama":
		_, ownHost := resolveOllamaRoot(cfg)
		if !ownHost {
			return piOllamaProviderName
		}
	}
	return piLocalProviderName
}

// piAgentDir follows Pi's native directory contract while allowing tests and
// packaged runtimes to relocate the state without inventing another config tree.
func piAgentDir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to resolve home dir for pi config: %w", err)
	}
	return filepath.Join(home, ".pi", "agent"), nil
}

// readPiJSONFile is deliberately merge-friendly: a fresh or damaged optional
// file is treated as empty, while valid unrelated user-owned keys are preserved.
func readPiJSONFile(path string) map[string]interface{} {
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("Warning: failed to read %s: %s", path, err)
		}
		return make(map[string]interface{})
	}
	parsed := make(map[string]interface{})
	if err := json.Unmarshal(data, &parsed); err != nil {
		log.Printf("Warning: ignoring unparseable %s: %s", path, err)
		return make(map[string]interface{})
	}
	return parsed
}

// writePiJSONFile reapplies the requested mode after every write because Pi's
// auth file contains a real credential whereas settings.json is non-secret.
func writePiJSONFile(path string, content map[string]interface{}, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("failed to create pi config directory: %w", err)
	}
	data, err := json.MarshalIndent(content, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal %s: %w", path, err)
	}
	if err := os.WriteFile(path, append(data, '\n'), mode); err != nil {
		return fmt.Errorf("failed to write %s: %w", path, err)
	}
	if err := os.Chmod(path, mode); err != nil {
		return fmt.Errorf("failed to chmod %s: %w", path, err)
	}
	return nil
}

type piGlobalConfigFile struct {
	name string
	mode os.FileMode
}

var piGlobalConfigFiles = []piGlobalConfigFile{
	{name: "models.json", mode: 0600},
	{name: "settings.json", mode: 0644},
	{name: "auth.json", mode: 0600},
}

// piPersistentConfigDir keeps only Pi's small managed JSON files on the
// workspace volume. WHY: the npm extension tree is supplied by each image and
// must be allowed to upgrade, while models/auth/settings must survive replacing
// the pod's otherwise ephemeral home directory.
func piPersistentConfigDir() string {
	if strings.TrimSpace(WorkspaceDir) == "" {
		return ""
	}
	return stateDir("pi-agent-config")
}

func readPiJSONFileStrict(path string) (map[string]interface{}, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	parsed := make(map[string]interface{})
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("failed to parse %s: %w", path, err)
	}
	return parsed, nil
}

// persistPiGlobalConfig snapshots the successfully written live configuration.
// The containing directory is private because auth.json contains the real key.
func persistPiGlobalConfig(liveDir string) error {
	persistentDir := piPersistentConfigDir()
	if persistentDir == "" {
		return nil
	}
	liveAbs, _ := filepath.Abs(liveDir)
	persistentAbs, _ := filepath.Abs(persistentDir)
	if liveAbs == persistentAbs {
		return nil
	}
	if err := os.MkdirAll(persistentDir, 0700); err != nil {
		return fmt.Errorf("failed to create persistent pi config directory: %w", err)
	}
	if err := os.Chmod(persistentDir, 0700); err != nil {
		return fmt.Errorf("failed to secure persistent pi config directory: %w", err)
	}
	for _, file := range piGlobalConfigFiles {
		content, err := readPiJSONFileStrict(filepath.Join(liveDir, file.name))
		if err != nil {
			return fmt.Errorf("failed to snapshot pi %s: %w", file.name, err)
		}
		if err := writePiJSONFile(filepath.Join(persistentDir, file.name), content, file.mode); err != nil {
			return fmt.Errorf("failed to persist pi %s: %w", file.name, err)
		}
	}
	return nil
}

// restorePiGlobalConfigAtStartup overlays the durable JSON snapshot onto the
// fresh image's Pi directory, preserving the image's current package registry.
// On the first upgraded boot there is no snapshot yet, so the already-persisted
// Trustant provider selection is materialized once without changing it or
// performing a new network probe.
func restorePiGlobalConfigAtStartup() error {
	liveDir, err := piAgentDir()
	if err != nil {
		return err
	}
	persistentDir := piPersistentConfigDir()
	restored := 0
	if persistentDir != "" {
		for _, file := range piGlobalConfigFiles {
			persistentPath := filepath.Join(persistentDir, file.name)
			persistent, readErr := readPiJSONFileStrict(persistentPath)
			if readErr != nil {
				if os.IsNotExist(readErr) {
					continue
				}
				log.Printf("Warning: ignoring invalid persistent Pi %s: %s", file.name, readErr)
				continue
			}
			live := readPiJSONFile(filepath.Join(liveDir, file.name))
			imagePackages, imageHasPackages := live["packages"]
			imageExtensions, _ := live["extensions"].([]interface{})
			for key, value := range persistent {
				live[key] = value
			}
			// setup.sh owns the installed extension set. WHY: a persisted
			// settings file from an older pod must not pin stale image packages.
			if file.name == "settings.json" && imageHasPackages {
				live["packages"] = imagePackages
			}
			// WHY: setup.sh turns pi's own MCP client and codemode off here; an
			// older snapshot must not turn them back on (issue #338).
			if file.name == "settings.json" && len(imageExtensions) > 0 {
				extensions, _ := live["extensions"].([]interface{})
				for _, entry := range imageExtensions {
					if !slices.Contains(extensions, entry) {
						extensions = append(extensions, entry)
					}
				}
				live["extensions"] = extensions
			}
			if err := writePiJSONFile(filepath.Join(liveDir, file.name), live, file.mode); err != nil {
				return fmt.Errorf("failed to restore pi %s: %w", file.name, err)
			}
			restored++
		}
	}

	cfg, err := loadTrustantConfig()
	if err != nil {
		return fmt.Errorf("failed to load configuration for pi restore: %w", err)
	}
	if piDefaultModel(cfg) != "" {
		// Re-render the selected managed provider so a first upgrade can recover
		// from workspace state and a later image cannot retain stale limits.
		if err := writePiGlobalConfig(cfg); err != nil {
			return err
		}
		// Hermes always follows the stored choice (spec/331-hermes.md). In the
		// background: four `hermes config set` runs must not delay startup.
		go func() {
			if _, err := writeHermesConfig(cfg); err != nil {
				log.Printf("Hermes configuration not written at startup: %s", err)
			}
		}()
		return nil
	}
	if restored > 0 {
		log.Printf("Restored %d Pi configuration files; no managed default is selected", restored)
	}
	return nil
}

// piDefaultModel reads the only model selector supported by Pi. Legacy
// opencode configuration is intentionally ignored: issue #51 defines a hard
// cutover so first-run recovery happens through Configure instead of migration.
func piDefaultModel(cfg *trustantConfig) string {
	if cfg == nil || cfg.Pi == nil {
		return ""
	}
	return strings.TrimSpace(cfg.Pi.Default)
}

var piThinkingLevels = map[string]struct{}{
	"off": {}, "minimal": {}, "low": {}, "medium": {},
	"high": {}, "xhigh": {}, "max": {},
}

// piReasoningConfig translates only capabilities that Pi can enforce. Trustant
// Cloud supplies the high-effort compatibility baseline; extended levels remain
// model declarations so the UI cannot claim xhigh while Pi clamps it to high.
func piReasoningConfig(provider string, limits *ModelLimits) (bool, map[string]*string) {
	reasoning := provider == piTrustantProviderName
	if limits != nil && limits.Reasoning != nil {
		reasoning = *limits.Reasoning
	}
	if !reasoning || limits == nil || len(limits.ThinkingLevelMap) == 0 {
		return reasoning, nil
	}
	levelMap := make(map[string]*string)
	for level, value := range limits.ThinkingLevelMap {
		if _, allowed := piThinkingLevels[level]; !allowed {
			continue
		}
		levelMap[level] = value
	}
	if len(levelMap) == 0 {
		return reasoning, nil
	}
	return reasoning, levelMap
}

// buildPiModels converts Trustant's catalog into Pi's native shape, retaining
// only coding-capable models and conservative limits when metadata is incomplete.
func buildPiModels(cfg *trustantConfig) []map[string]interface{} {
	ids := make([]string, 0, len(cfg.Models)+1)
	for modelID := range cfg.Models {
		ids = append(ids, modelID)
	}
	defaultModel := piDefaultModel(cfg)
	if defaultModel != "" {
		if _, found := cfg.Models[defaultModel]; !found {
			ids = append(ids, defaultModel)
		}
	}
	sort.Strings(ids)

	models := make([]map[string]interface{}, 0, len(ids))
	for _, modelID := range ids {
		limits := cfg.Models[modelID]
		if ok, reason := modelAllowedForPi(cfg.Provider, modelID, limits); !ok {
			log.Printf("Skipping Pi model %s: %s", modelID, reason)
			continue
		}
		contextWindow, maxTokens := piDefaultContextWindow, piDefaultMaxOutput
		if limits != nil {
			if limits.MaxToken > 0 {
				contextWindow = limits.MaxToken
			} else if limits.MaxInput > 0 {
				contextWindow = limits.MaxInput
			}
			if limits.MaxOutput > 0 {
				maxTokens = limits.MaxOutput
			}
		}
		reasoning, thinkingLevelMap := piReasoningConfig(cfg.Provider, limits)
		model := map[string]interface{}{
			"id":            modelID,
			"name":          modelDisplayName(modelID),
			"contextWindow": contextWindow,
			"maxTokens":     maxTokens,
			"reasoning":     reasoning,
		}
		if len(thinkingLevelMap) > 0 {
			model["thinkingLevelMap"] = thinkingLevelMap
		}
		models = append(models, model)
	}
	return models
}

// piBaseURL normalizes every provider to the OpenAI-compatible API consumed by
// Pi; Ollama needs an explicit /v1 suffix while cloud endpoints already include it.
func piBaseURL(cfg *trustantConfig) string {
	if cfg.Provider == "ollama" {
		root, _ := resolveOllamaRoot(cfg)
		return strings.TrimRight(root, "/") + "/v1"
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return "http://localhost:11434/v1"
	}
	return baseURL
}

// writePiGlobalConfig materializes Trustant's selected provider in Pi's
// native config. It intentionally preserves unrelated Pi providers/settings.
// Configure owns this global write; app launch only emits project-local assets.
func writePiGlobalConfig(cfg *trustantConfig) error {
	if cfg == nil {
		return fmt.Errorf("configuration not loaded")
	}
	defaultModel := piDefaultModel(cfg)
	if defaultModel == "" {
		return fmt.Errorf("no default coding model selected; open Configure first")
	}
	models := buildPiModels(cfg)
	if len(models) == 0 {
		return fmt.Errorf("no configured model is suitable for Pi")
	}
	providerName := piProviderNameForConfig(cfg)
	dir, err := piAgentDir()
	if err != nil {
		return err
	}

	modelsPath := filepath.Join(dir, "models.json")
	modelsConfig := readPiJSONFile(modelsPath)
	providers, _ := modelsConfig["providers"].(map[string]interface{})
	if providers == nil {
		providers = make(map[string]interface{})
	}
	providers[providerName] = map[string]interface{}{
		"baseUrl": piBaseURL(cfg),
		"api":     "openai-completions",
		// Do not put cfg.APIKey here: models.json is configuration, while the
		// matching secret is written to auth.json below.
		"apiKey": piAPIKeyRef,
		"models": models,
	}
	modelsConfig["providers"] = providers
	if err := writePiJSONFile(modelsPath, modelsConfig, 0600); err != nil {
		return err
	}

	settingsPath := filepath.Join(dir, "settings.json")
	settings := readPiJSONFile(settingsPath)
	settings["defaultProvider"] = providerName
	settings["defaultModel"] = defaultModel
	// Pi knows built-in providers even when Trustant configures only its own.
	// Scope model cycling to the active managed prefix so stale or built-in
	// providers cannot become active through Pi's selector or shortcuts.
	settings["enabledModels"] = []string{providerName + "/*"}
	if err := writePiJSONFile(settingsPath, settings, 0644); err != nil {
		return err
	}

	authPath := filepath.Join(dir, "auth.json")
	auth := readPiJSONFile(authPath)
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		apiKey = "dummy"
	}
	auth[providerName] = map[string]interface{}{"type": "api_key", "key": apiKey}
	if err := writePiJSONFile(authPath, auth, 0600); err != nil {
		return err
	}
	return persistPiGlobalConfig(dir)
}

// aiSharedVariableNames are the shared variables Configure owns: the system's
// own AI endpoint, offered to every app. See spec/329-ai-shared-variables.md.
var aiSharedVariableNames = []string{"AI_BASE_URL", "AI_API_KEY", "AI_CHAT_MODEL"}

// syncAISharedVariables publishes the configured AI endpoint (the values Pi
// gets) into the shared pool. It runs only after a successful model probe, next
// to writePiGlobalConfig, and overwrites: these names are system-owned. cfg is
// the merged config; the write goes to the workspace layer alone, so the base
// defaults are not folded into the workspace file.
func syncAISharedVariables(cfg *trustantConfig) error {
	if cfg == nil {
		return fmt.Errorf("configuration not loaded")
	}
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		apiKey = "dummy"
	}
	values := map[string]string{
		"AI_BASE_URL":   piBaseURL(cfg),
		"AI_API_KEY":    apiKey,
		"AI_CHAT_MODEL": piDefaultModel(cfg),
	}
	wsCfg, err := loadWorkspaceConfig()
	if err != nil {
		return err
	}
	changed := false
	for _, name := range aiSharedVariableNames {
		if current, ok := wsCfg.PredefinedEnv[name]; ok && current == values[name] {
			continue
		}
		if wsCfg.PredefinedEnv == nil {
			wsCfg.PredefinedEnv = make(map[string]string)
		}
		wsCfg.PredefinedEnv[name] = values[name]
		changed = true
	}
	if !changed {
		return nil
	}
	if err := saveWorkspaceConfig(wsCfg); err != nil {
		return err
	}
	// An app that declares one of these names reads it from the pool.
	regenerateAllAppEnvFiles()
	return nil
}

// handleConfigure handles GET /api/configure - pulls models and materializes Pi's global config, streaming progress.
func handleConfigure(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Set up streaming response
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming not supported", http.StatusInternalServerError)
		return
	}

	sendMsg := func(msg string) {
		fmt.Fprintf(w, "%s\n", msg)
		flusher.Flush()
	}

	// Load trustant.json config first so we can branch on provider.
	cfg, err := loadTrustantConfig()
	if err != nil {
		sendMsg("ERROR: " + err.Error())
		return
	}

	// Provider must already be chosen (handled by the splash flow). Do not
	// prompt for provider here; just refuse to configure if it's missing.
	if cfg.Provider == "" {
		sendMsg("ERROR: provider not set; choose a provider on the splash page first")
		return
	}

	// Configure git user (provider-independent). Run from $HOME so git does not
	// discover the process CWD's .git — in a submodule checkout that .git points
	// at a parent gitdir that may be absent, making even `git config --global`
	// fail with exit 128.
	if cfg.Git != nil {
		gitConfigGlobal := func(key, val string) error {
			c := exec.Command("git", "config", "--global", key, val)
			if home, err := os.UserHomeDir(); err == nil {
				c.Dir = home
			}
			return c.Run()
		}
		if cfg.Git.User != "" {
			if err := gitConfigGlobal("user.name", cfg.Git.User); err != nil {
				sendMsg("ERROR: failed to set git user.name: " + err.Error())
			} else {
				sendMsg("OK: git user.name set to " + cfg.Git.User)
			}
		}
		if cfg.Git.Email != "" {
			if err := gitConfigGlobal("user.email", cfg.Git.Email); err != nil {
				sendMsg("ERROR: failed to set git user.email: " + err.Error())
			} else {
				sendMsg("OK: git user.email set to " + cfg.Git.Email)
			}
		}
	}

	if cfg.Provider == "trustant" || cfg.Provider == "private" {
		if cfg.Provider == "private" {
			// A user-supplied OpenAI-compatible endpoint must not go through
			// the Ollama connectivity check and model-pull loop.
			sendMsg("OK: Skipping Ollama setup (Private AI)")
		} else {
			sendMsg("OK: Skipping Ollama setup (Trustant Cloud)")
		}
	} else {
		ollamaRoot, isOwnHost := resolveOllamaRoot(cfg)

		// Step 1: Check connectivity with retries by hitting the OpenAI-
		// compatible /v1/models endpoint. This matches the Test button and
		// works against any OpenAI-compatible server (Ollama, vLLM, etc.).
		probe := strings.TrimRight(ollamaRoot, "/") + "/v1/models"
		sendMsg("Checking Ollama connection at " + probe + "...")
		ollamaOK := false
		maxAttempts := 12 // 2 minutes at 10-second intervals
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			client := &http.Client{Timeout: 5 * time.Second}
			resp, err := client.Get(probe)
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					sendMsg("OK: Ollama is running")
					ollamaOK = true
					break
				}
			}
			if attempt < maxAttempts {
				sendMsg(fmt.Sprintf("Attempt %d/%d: Cannot reach Ollama at %s - retrying in 10 seconds...", attempt, maxAttempts, probe))
				time.Sleep(10 * time.Second)
			} else {
				sendMsg(fmt.Sprintf("ERROR: Cannot connect to Ollama at %s after 2 minutes. Please check that Ollama is running and try again.", probe))
			}
		}
		if !ollamaOK {
			return
		}

		// Step 2: Pull each model — only for internal Ollama. When the user
		// points at their own host, the models were discovered there via
		// /api/tags and are already present; pulling them again would be
		// redundant and slow.
		if isOwnHost {
			sendMsg("OK: Skipping model pull (using your own Ollama host — models are already installed there)")
		} else {
			// Pull only what is missing. The models are already present after
			// the first configuration, and this loop reruns on every provider
			// re-selection, every retry after a sign-in, and every catalog
			// version bump — at 600s per model on a path the user watches.
			// A /api/tags failure fails open (pull everything) so an
			// unexpected endpoint keeps the previous behaviour.
			installed, tagsErr := installedOllamaModels(ollamaRoot)
			if tagsErr != nil {
				sendMsg("OK: Could not list installed models (" + tagsErr.Error() + ") — pulling all")
			}
			client := &http.Client{Timeout: 600 * time.Second}
			for modelName := range cfg.Models {
				if installed[modelName] || installed[normalizeOllamaModelName(modelName)] {
					sendMsg("OK: " + modelName + " already installed")
					log.Printf("  - ✓ %s already installed", modelName)
					continue
				}
				sendMsg("Pulling model " + modelName)
				log.Printf("  - Pulling %s...", modelName)

				reqBody, _ := json.Marshal(map[string]string{"name": modelName})
				resp, err := client.Post(ollamaRoot+"/api/pull", "application/json", bytes.NewReader(reqBody))
				if err != nil {
					sendMsg("ERROR: Failed to pull " + modelName + ": " + err.Error())
					return
				}
				// Read through the streaming response to completion
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					sendMsg(fmt.Sprintf("ERROR: Pull %s returned status %d", modelName, resp.StatusCode))
					return
				}
				sendMsg("OK: " + modelName + " pulled")
				log.Printf("  - ✓ %s pulled", modelName)
			}
		}
	}

	// Provider-choice setup also enters through this streamed endpoint. Probe
	// after any Ollama pull, then write the same Pi-native files as POST
	// /api/configuration. This prevents a failed provider choice from replacing
	// a previously working global Pi configuration. Authentication failures use
	// a distinct stream marker: treating them as generic ERROR lines prevents
	// the browser from opening the managed Ollama Cloud sign-in flow.
	if piDefaultModel(cfg) != "" {
		test := runTestModel(cfg)
		if !test.OK {
			sendMsg(configurePiTestFailureLine(test))
			return
		}
		if err := writePiGlobalConfig(cfg); err != nil {
			sendMsg("ERROR: Failed to write Pi configuration: " + err.Error())
			return
		}
		sendMsg("OK: Pi global configuration written")
		// Hermes follows the same choice; it is optional, so a failure only warns.
		if written, err := writeHermesConfig(cfg); err != nil {
			sendMsg("WARNING: Hermes configuration not written: " + err.Error())
		} else if written {
			sendMsg("OK: Hermes configuration written")
		}
		if err := syncAISharedVariables(cfg); err != nil {
			sendMsg("ERROR: Failed to set the AI shared variables: " + err.Error())
			return
		}
		sendMsg("OK: Shared variables " + strings.Join(aiSharedVariableNames, ", ") + " set")
	} else {
		sendMsg("OK: Models ready; choose the Pi model in Configure")
	}

	sendMsg("DONE")
}

const configureAuthRequiredPrefix = "AUTH_REQUIRED: "

// configurePiTestFailureLine preserves the structured authentication outcome
// across /api/configure's text stream. The splash page can then pause, complete
// `ollama signin`, and rerun this same gate so Pi config is written only after
// the selected cloud model is genuinely usable.
func configurePiTestFailureLine(test testModelResult) string {
	msg := test.Error
	if msg == "" {
		msg = test.Warning
	}
	if msg == "" {
		msg = "connection test failed"
	}
	if test.AuthRequired {
		return configureAuthRequiredPrefix + msg
	}
	return "ERROR: Pi model test failed: " + msg
}

// generateProjectAssetsForApp writes the runtime assets consumed by Pi and
// other ACP agents without generating an OpenCode configuration. Provider and
// model configuration is global under ~/.pi/agent; project-local state is the
// standard .mcp.json plus managed instructions, contract, and checkers.
func generateProjectAssetsForApp(appName string) error {
	projectDir := filepath.Join(WorkbenchDir, appName)
	return generateProjectAssetsInDir(projectDir, buildLaunchMCPConfig())
}

const (
	trustantAgentsBegin = "<!-- TRUSTANT-MANAGED-AGENTS-BEGIN -->"
	trustantAgentsEnd   = "<!-- TRUSTANT-MANAGED-AGENTS-END -->"
)

func managedAppAgentsContent() string {
	// The guidance is agent-neutral and reaches Pi, Codex and Claude Code through
	// AGENTS.md and the CLAUDE.md symlink, never as a project-local file of its own.
	body := strings.TrimSpace(appAgentsMd) + "\n\n" + strings.TrimSpace(openserverlessInstructionsMd)
	return trustantAgentsBegin + "\n" + body + "\n" + trustantAgentsEnd + "\n"
}

// mergeManagedAppAgents refreshes the managed block, which always comes first,
// and keeps everything else. Text written above the block in an editor moves
// below it, into the App-local notes.
func mergeManagedAppAgents(existing string) string {
	managed := managedAppAgentsContent()
	start := strings.Index(existing, trustantAgentsBegin)
	end := strings.Index(existing, trustantAgentsEnd)
	if start >= 0 && end >= start {
		end += len(trustantAgentsEnd)
		rest := strings.TrimSpace(existing[end:])
		if head := strings.TrimSpace(existing[:start]); head != "" {
			const notes = "## App-local notes"
			head = strings.TrimSpace(strings.TrimPrefix(head, notes))
			rest = strings.TrimSpace(strings.TrimPrefix(rest, notes))
			rest = strings.TrimSpace(head + "\n\n" + rest)
		}
		if rest == "" {
			return managed
		}
		if strings.HasPrefix(rest, "## App-local notes") {
			return managed + "\n" + rest + "\n"
		}
		return managed + "\n## App-local notes\n\n" + rest + "\n"
	}

	existing = strings.TrimSpace(existing)
	if existing == "" {
		return managed
	}
	return managed + "\n## App-local notes\n\n" + existing + "\n"
}

// writeManagedInstructionFile replaces only the marked Trustant section, so
// reruns can refresh policy without destroying an application's local notes.
func writeManagedInstructionFile(projectDir, filename string) error {
	path := filepath.Join(projectDir, filename)
	existingBytes, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to read %s: %w", path, err)
	}
	content := mergeManagedAppAgents(string(existingBytes))
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		return fmt.Errorf("failed to write %s: %w", path, err)
	}
	return nil
}

// writeManagedAppAgents writes the single instruction file. CLAUDE.md is no
// longer a generated duplicate: launch links it to AGENTS.md (see
// ensureAgentConfigLinks), so Claude-compatible agents read the same bytes and
// the two can never drift.
func writeManagedAppAgents(projectDir string) error {
	return writeManagedInstructionFile(projectDir, "AGENTS.md")
}

// generateProjectAssetsInDir writes only agent-neutral project assets. The MCP
// map uses Trustant's launcher representation and is split into a
// credential-free workbench config plus a private host config. WHY: every agent
// needs the same server names, but model-readable discovery must never carry
// service credentials or credential-bearing URIs.
func generateProjectAssetsInDir(projectDir string, mcp map[string]interface{}) error {
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		return fmt.Errorf("failed to create project directory: %w", err)
	}
	canonicalProjectDir, err := filepath.EvalSymlinks(projectDir)
	if err != nil {
		return fmt.Errorf("failed to resolve canonical project directory %s: %w", projectDir, err)
	}
	canonicalProjectDir, err = filepath.Abs(canonicalProjectDir)
	if err != nil {
		return fmt.Errorf("failed to make canonical project directory absolute: %w", err)
	}

	if mcp == nil {
		mcp = make(map[string]interface{})
	}
	// WHY: application .env files are owned by Trustant's user-facing
	// configuration flow. The agent-side MCP must not receive a writable
	// secret-store path that could mutate or synchronize those files.
	mcp["openserverless"] = map[string]interface{}{
		"type":    "local",
		"command": []string{"openserverless-mcp"},
	}
	runtimeConfigPath, err := trustantPiRuntimeManifestPath()
	if err != nil {
		return err
	}
	// WHY: Agentic React exposes selection context, not deterministic source
	// validation. Keep a separate read-only React server in every workbench so
	// route/auth/type failures are reported before a frontend change is done.
	mcp["react"] = map[string]interface{}{
		"type":    "local",
		"command": []string{"trustant-react-mcp"},
		"environment": map[string]string{
			"TRUSTANT_RUNTIME_CONFIG": runtimeConfigPath,
		},
		"enabled": true,
		"timeout": 30_000,
	}
	if appUsesAgenticReact(projectDir) {
		mcp["agentireact"] = map[string]interface{}{
			"type": "remote",
			"url":  "http://localhost:5173/mcp",
		}
	}
	if _, err := writeManagedMCPConfigs(projectDir, mcp); err != nil {
		return fmt.Errorf("failed to write managed MCP configs: %w", err)
	}
	log.Printf("  - Written to %s", filepath.Join(projectDir, ".mcp.json"))

	if err := writeManagedAppAgents(projectDir); err != nil {
		return err
	}
	log.Printf("  - Written to %s", filepath.Join(projectDir, "AGENTS.md"))

	contractPath := filepath.Join(canonicalProjectDir, ".openserverless-contract.md")
	if err := os.WriteFile(contractPath, []byte(openserverlessContractMd), 0644); err != nil {
		return fmt.Errorf("failed to write %s: %w", contractPath, err)
	}
	log.Printf("  - Written to %s", contractPath)

	checkerPath, err := ensureOpenServerlessCheckerInstalled()
	if err != nil {
		return err
	}
	log.Printf("  - OpenServerless checker available at %s", checkerPath)
	frontendCheckerPath, err := ensureFrontendCheckerInstalled()
	if err != nil {
		return err
	}
	log.Printf("  - Frontend checker available at %s", frontendCheckerPath)
	appCheckerPath, err := ensureAppCheckerInstalled()
	if err != nil {
		return err
	}
	log.Printf("  - Completion checker available at %s", appCheckerPath)
	return nil
}

var openServerlessCheckerInstallPathOverride string
var frontendCheckerInstallPathOverride string
var appCheckerInstallPathOverride string

func openServerlessCheckerInstallPath() (string, error) {
	if openServerlessCheckerInstallPathOverride != "" {
		return openServerlessCheckerInstallPathOverride, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to resolve home dir for OpenServerless checker: %w", err)
	}
	return filepath.Join(home, ".local", "bin", "check_openserverless_actions.sh"), nil
}

func ensureOpenServerlessCheckerInstalled() (string, error) {
	checkerPath, err := openServerlessCheckerInstallPath()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(checkerPath), 0755); err != nil {
		return "", fmt.Errorf("failed to create %s: %w", filepath.Dir(checkerPath), err)
	}
	content := []byte(openserverlessCheckerSh)
	if existing, err := os.ReadFile(checkerPath); err == nil && bytes.Equal(existing, content) {
		if err := os.Chmod(checkerPath, 0755); err != nil {
			return "", fmt.Errorf("failed to chmod %s: %w", checkerPath, err)
		}
		return checkerPath, nil
	}
	if err := os.WriteFile(checkerPath, content, 0755); err != nil {
		return "", fmt.Errorf("failed to write %s: %w", checkerPath, err)
	}
	return checkerPath, nil
}

func localBinInstallPath(override, name string) (string, error) {
	if override != "" {
		return override, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to resolve home dir for %s: %w", name, err)
	}
	return filepath.Join(home, ".local", "bin", name), nil
}

func ensureEmbeddedExecutable(path, name, content string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return "", fmt.Errorf("failed to create %s directory: %w", name, err)
	}
	data := []byte(content)
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		if err := os.Chmod(path, 0755); err != nil {
			return "", fmt.Errorf("failed to chmod %s: %w", path, err)
		}
		return path, nil
	}
	if err := os.WriteFile(path, data, 0755); err != nil {
		return "", fmt.Errorf("failed to write %s: %w", path, err)
	}
	return path, nil
}

func ensureFrontendCheckerInstalled() (string, error) {
	path, err := localBinInstallPath(frontendCheckerInstallPathOverride, "check_trustant_frontend.sh")
	if err != nil {
		return "", err
	}
	return ensureEmbeddedExecutable(path, "Trustant frontend checker", trustantFrontendCheckerSh)
}

func ensureAppCheckerInstalled() (string, error) {
	path, err := localBinInstallPath(appCheckerInstallPathOverride, "check_trustant_app.sh")
	if err != nil {
		return "", err
	}
	return ensureEmbeddedExecutable(path, "Trustant app checker", trustantAppCheckerSh)
}

var (
	agenticReactImportPattern = regexp.MustCompile(`(?m)^[\t ]*import[\t\r\n ]+(?:AgenticReact|\{[^}]*\bAgenticReact\b[^}]*\})[\t\r\n ]+from[\t\r\n ]+["']@agentic-react/vite["'][\t ]*;?`)
	agenticReactCallPattern   = regexp.MustCompile(`\bAgenticReact[\t ]*\(`)
)

// stripJavaScriptComments removes line and block comments while preserving
// quoted source. WHY: the Agentic React opt-in is a runtime capability and a
// README/example left in vite.config must not silently add tools to Pi.
func stripJavaScriptComments(source string) string {
	const (
		jsNormal = iota
		jsSingleQuote
		jsDoubleQuote
		jsTemplateQuote
		jsLineComment
		jsBlockComment
	)
	state := jsNormal
	escaped := false
	var out strings.Builder
	out.Grow(len(source))
	for i := 0; i < len(source); i++ {
		ch := source[i]
		next := byte(0)
		if i+1 < len(source) {
			next = source[i+1]
		}

		switch state {
		case jsLineComment:
			if ch == '\n' {
				state = jsNormal
				out.WriteByte(ch)
			} else {
				out.WriteByte(' ')
			}
		case jsBlockComment:
			if ch == '*' && next == '/' {
				out.WriteString("  ")
				i++
				state = jsNormal
			} else if ch == '\n' {
				out.WriteByte(ch)
			} else {
				out.WriteByte(' ')
			}
		case jsTemplateQuote:
			// Template literals can span lines and contain text that looks like
			// a complete import. Mask their payload so examples stored in a
			// string cannot opt the app into a live MCP dependency.
			if ch == '\n' {
				out.WriteByte(ch)
			} else {
				out.WriteByte(' ')
			}
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '`' {
				state = jsNormal
			}
		case jsSingleQuote, jsDoubleQuote:
			out.WriteByte(ch)
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if (state == jsSingleQuote && ch == '\'') ||
				(state == jsDoubleQuote && ch == '"') {
				state = jsNormal
			}
		default:
			switch {
			case ch == '/' && next == '/':
				out.WriteString("  ")
				i++
				state = jsLineComment
			case ch == '/' && next == '*':
				out.WriteString("  ")
				i++
				state = jsBlockComment
			default:
				out.WriteByte(ch)
				switch ch {
				case '\'':
					state = jsSingleQuote
				case '"':
					state = jsDoubleQuote
				case '`':
					state = jsTemplateQuote
				}
			}
		}
	}
	return out.String()
}

// stripJavaScriptStrings masks quoted values in already comment-free source.
// The import detector still sees module specifiers in the original cleaned
// source, while the invocation detector uses this view so "AgenticReact()" in
// an example string is not executable evidence.
func stripJavaScriptStrings(source string) string {
	const (
		jsCode = iota
		jsQuoted
	)
	state := jsCode
	quote := byte(0)
	escaped := false
	var out strings.Builder
	out.Grow(len(source))
	for i := 0; i < len(source); i++ {
		ch := source[i]
		if state == jsQuoted {
			if ch == '\n' {
				out.WriteByte(ch)
			} else {
				out.WriteByte(' ')
			}
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == quote {
				state = jsCode
			}
			continue
		}
		switch ch {
		case '\'', '"', '`':
			state = jsQuoted
			quote = ch
			out.WriteByte(' ')
		default:
			out.WriteByte(ch)
		}
	}
	return out.String()
}

// appUsesAgenticReact reports whether a supported Vite config imports the real
// plugin and invokes AgenticReact(). WHY: matching only a misspelled call made
// unrelated or comment-only configs receive an unreachable eager MCP server.
func appUsesAgenticReact(projectDir string) bool {
	for _, name := range []string{"vite.config.js", "vite.config.ts"} {
		data, err := os.ReadFile(filepath.Join(projectDir, name))
		if err != nil {
			continue
		}
		source := stripJavaScriptComments(string(data))
		if agenticReactImportPattern.MatchString(source) &&
			agenticReactCallPattern.MatchString(stripJavaScriptStrings(source)) {
			return true
		}
	}
	return false
}

// standardMCPServers translates Trustant's launcher map to the shared
// mcpServers format (see spec/4-launch.md):
//   - type "local" (command array + optional environment) -> stdio (command
//     string + args + env)
//   - type "remote" (url) -> http (url)
//
// Launcher-only fields (enabled, timeout) are dropped. Every translated server
// is eager so Pi reports real connection state at session start instead of
// discovering service failures only after the first model-issued tool call.
func standardMCPServers(mcp map[string]interface{}) map[string]interface{} {
	servers := make(map[string]interface{})
	for name, raw := range mcp {
		server, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		switch server["type"] {
		case "remote":
			url, _ := server["url"].(string)
			if url == "" {
				continue
			}
			servers[name] = map[string]interface{}{
				"type":      "http",
				"url":       url,
				"lifecycle": "eager",
			}
		default: // "local" (or unset) -> stdio
			// command may be []string (servers we generate) or []interface{}
			// (maps decoded from JSON-based service configuration).
			cmd := toStringSlice(server["command"])
			if len(cmd) == 0 {
				continue
			}
			entry := map[string]interface{}{
				"type":      "stdio",
				"command":   cmd[0],
				"args":      cmd[1:],
				"lifecycle": "eager",
			}
			if env := toStringMap(server["environment"]); len(env) > 0 {
				entry["env"] = env
			}
			servers[name] = entry
		}
	}
	return servers
}

var managedMCPConfigPathOverride string
var managedMCPLauncherInstallPathOverride string

func managedMCPConfigPath(projectDir string) (string, error) {
	if managedMCPConfigPathOverride != "" {
		return managedMCPConfigPathOverride, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to resolve home for managed MCP config: %w", err)
	}
	return filepath.Join(
		home,
		".config",
		"trustant",
		"runtime",
		filepath.Base(projectDir),
		"mcp.json",
	), nil
}

func managedMCPLauncherInstallPath() (string, error) {
	return localBinInstallPath(
		managedMCPLauncherInstallPathOverride,
		"trustant-mcp-launch",
	)
}

const managedMCPLauncherJS = `#!/usr/bin/env node
"use strict";
const fs = require("node:fs");
const path = require("node:path");
const { spawn } = require("node:child_process");

function fail(message) {
  process.stderr.write("trustant-mcp-launch: " + message + "\n");
  process.exit(1);
}
function within(root, target) {
  const rel = path.relative(root, target);
  return rel === "" || (!rel.startsWith("..") && !path.isAbsolute(rel));
}

const serverName = process.argv[2] || "";
if (!/^[a-zA-Z0-9_-]+$/.test(serverName)) fail("invalid server name");
const manifestPath = process.env.TRUSTANT_RUNTIME_CONFIG || "";
if (!path.isAbsolute(manifestPath)) fail("managed runtime is unavailable");

let manifest;
try {
  manifest = JSON.parse(fs.readFileSync(manifestPath, "utf8"));
} catch {
  fail("managed runtime is unavailable");
}
const cwd = fs.realpathSync(process.cwd());
const matches = Array.isArray(manifest.workbenches)
  ? manifest.workbenches.filter((item) => {
      if (!item || !path.isAbsolute(item.workspace)) return false;
      return within(fs.realpathSync(item.workspace), cwd);
    })
  : [];
if (matches.length !== 1) fail("runtime does not select this workbench");
const selected = matches[0];
if (!path.isAbsolute(selected.mcpConfig)) fail("private MCP config is unavailable");

let privatePath;
let config;
try {
  privatePath = fs.realpathSync(selected.mcpConfig);
  const info = fs.statSync(privatePath);
  if (!info.isFile() || (info.mode & 0o077) !== 0) fail("private MCP config is not protected");
  if (within(fs.realpathSync(selected.workspace), privatePath)) fail("private MCP config escaped its host boundary");
  config = JSON.parse(fs.readFileSync(privatePath, "utf8"));
} catch (error) {
  if (error && error.message && error.message.startsWith("private MCP")) fail(error.message);
  fail("private MCP config is unavailable");
}
const server = config && config.mcpServers && config.mcpServers[serverName];
if (!server || server.type !== "stdio" || typeof server.command !== "string") {
  fail("requested server is not a managed stdio server");
}
const args = Array.isArray(server.args) && server.args.every((item) => typeof item === "string")
  ? server.args
  : [];
const extraEnv = server.env && typeof server.env === "object" && !Array.isArray(server.env)
  ? Object.fromEntries(Object.entries(server.env).filter((entry) => typeof entry[1] === "string"))
  : {};
const child = spawn(server.command, args, {
  cwd,
  env: { ...process.env, ...extraEnv },
  stdio: "inherit",
});
for (const signal of ["SIGINT", "SIGTERM"]) {
  process.on(signal, () => child.kill(signal));
}
child.on("error", () => fail("managed MCP server failed to start"));
child.on("exit", (code, signal) => {
  if (signal) process.exit(signal === "SIGINT" ? 130 : 143);
  process.exit(code === null ? 1 : code);
});
`

func writeJSONAtomic(path string, value interface{}, mode os.FileMode) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if mode == 0600 {
		if err := os.Chmod(filepath.Dir(path), 0700); err != nil {
			return err
		}
	}
	temporaryPath := path + ".tmp"
	defer os.Remove(temporaryPath)
	if err := os.WriteFile(temporaryPath, data, mode); err != nil {
		return err
	}
	if err := os.Chmod(temporaryPath, mode); err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}

func credentialBearingMCPServer(name string) bool {
	// "mongodb" is legacy (issue #230: Trustant never uses MongoDB); kept so
	// entries written by older builds are still treated as credential-bearing.
	switch name {
	case "s3", "postgres", "redis", "milvus", "mongodb":
		return true
	default:
		return false
	}
}

// writeManagedMCPConfigs keeps the complete launch contract in one private
// host-owned file and publishes only credential-free launch descriptors in the
// workbench. Pi uses the launcher for secret-bearing stdio servers; ACP-native
// agents receive the private entries directly from TruACP.
func writeManagedMCPConfigs(projectDir string, mcp map[string]interface{}) (string, error) {
	fullServers := standardMCPServers(mcp)
	privatePath, err := managedMCPConfigPath(projectDir)
	if err != nil {
		return "", err
	}
	if err := writeJSONAtomic(
		privatePath,
		map[string]interface{}{"mcpServers": fullServers},
		0600,
	); err != nil {
		return "", fmt.Errorf("failed to write private MCP config: %w", err)
	}

	launcherPath, err := managedMCPLauncherInstallPath()
	if err != nil {
		return "", err
	}
	if _, err := ensureEmbeddedExecutable(
		launcherPath,
		"Trustant managed MCP launcher",
		managedMCPLauncherJS,
	); err != nil {
		return "", err
	}

	publicServers := make(map[string]interface{}, len(fullServers))
	for name, raw := range fullServers {
		if credentialBearingMCPServer(name) {
			publicServers[name] = map[string]interface{}{
				"type":      "stdio",
				"command":   "trustant-mcp-launch",
				"args":      []string{name},
				"lifecycle": "eager",
			}
			continue
		}
		publicServers[name] = raw
	}
	if err := writeJSONAtomic(
		filepath.Join(projectDir, ".mcp.json"),
		map[string]interface{}{
			"mcpServers": publicServers,
			// For pi-mcp-adapter: only its `mcp` proxy tool, which Trustant's Pi
			// extension checks, and no `mcp__<server>` tools (issue #338).
			"settings": map[string]interface{}{"namespaceProxyTools": false},
		},
		0644,
	); err != nil {
		return "", fmt.Errorf("failed to write credential-free MCP config: %w", err)
	}
	return privatePath, nil
}

// writeClaudeMCPConfig remains as a test/source compatibility helper. The
// managed launch path uses writeManagedMCPConfigs so credentials never enter
// the workbench.
func writeClaudeMCPConfig(projectDir string, mcp map[string]interface{}) error {
	return writeJSONAtomic(
		filepath.Join(projectDir, ".mcp.json"),
		map[string]interface{}{"mcpServers": standardMCPServers(mcp)},
		0644,
	)
}

// toStringSlice coerces a []string or []interface{} (as produced by JSON
// unmarshaling) into a []string, dropping non-string elements.
func toStringSlice(v interface{}) []string {
	switch s := v.(type) {
	case []string:
		return s
	case []interface{}:
		out := make([]string, 0, len(s))
		for _, e := range s {
			if str, ok := e.(string); ok {
				out = append(out, str)
			}
		}
		return out
	}
	return nil
}

// toStringMap coerces a map[string]string or map[string]interface{} (as produced
// by JSON unmarshaling) into a map[string]string, keeping only string values.
func toStringMap(v interface{}) map[string]string {
	switch m := v.(type) {
	case map[string]string:
		return m
	case map[string]interface{}:
		out := make(map[string]string, len(m))
		for k, e := range m {
			if str, ok := e.(string); ok {
				out[k] = str
			}
		}
		return out
	}
	return nil
}

// handleTestModel handles GET /api/testmodel - tests the OpenAI API connection
// testModelResult is the outcome of a hello-prompt connectivity probe against
// the configured small model. Exactly one of OK / Warning / AuthRequired is
// true (Error is set when the request itself failed before we could classify
// the upstream response).
type testModelResult struct {
	OK           bool
	Warning      string
	AuthRequired bool
	Error        string
}

// runTestModel asks Pi's configured default model to reply "OK" using the
// resolved provider URL and cfg.APIKey. Pi has no small-model role, so the
// connectivity probe must exercise the exact model the coding session will use.
// Asserting on the reply content — not merely on a well-formed response —
// catches a model that answers but is not actually usable.
func runTestModel(cfg *trustantConfig) testModelResult {
	if cfg == nil {
		return testModelResult{Error: "configuration not loaded"}
	}
	if cfg.Pi == nil || strings.TrimSpace(cfg.Pi.Default) == "" {
		return testModelResult{Error: "pi.default not defined in trustant.json"}
	}
	model := cfg.Pi.Default

	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	apiKey := strings.TrimSpace(cfg.APIKey)
	if baseURL == "" {
		return testModelResult{Error: "base_url not defined in trustant.json"}
	}
	if cfg.Provider == "ollama" {
		ollamaRoot, _ := resolveOllamaRoot(cfg)
		baseURL = strings.TrimRight(ollamaRoot, "/") + "/v1"
	}

	log.Printf("Testing model %s at %s...", model, baseURL)
	client := &http.Client{Timeout: 60 * time.Second}
	reqBody, _ := json.Marshal(map[string]interface{}{
		"model": model,
		"messages": []map[string]string{
			{"role": "user", "content": "Reply with exactly: OK"},
		},
		"stream": false,
	})
	req, err := http.NewRequest(http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(reqBody))
	if err != nil {
		return testModelResult{Error: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("Test model %s error: %s", model, err)
		return testModelResult{Error: err.Error()}
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	bodyStr := string(body)
	log.Printf("Test model %s response: %s", model, bodyStr)

	if resp.StatusCode != http.StatusOK || strings.HasPrefix(strings.TrimSpace(bodyStr), `{"error"`) || !strings.Contains(bodyStr, `"choices"`) {
		message := ollamaErrorMessage(bodyStr)
		if cfg.Provider != "trustant" && cfg.Provider != "private" && isOllamaSigninRequired(message) {
			return testModelResult{AuthRequired: true, Warning: message}
		}
		return testModelResult{Warning: message}
	}

	// A well-formed completion is not proof the model is usable. Require it to
	// actually confirm. "Contains ok" tolerates small models adding punctuation
	// or a stray word while still failing on refusals and empty completions.
	var completion struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &completion); err != nil || len(completion.Choices) == 0 {
		return testModelResult{Warning: "model did not confirm: " + truncateForWarning(bodyStr)}
	}
	content := strings.TrimSpace(completion.Choices[0].Message.Content)
	if !strings.Contains(strings.ToLower(content), "ok") {
		return testModelResult{Warning: "model did not confirm: " + truncateForWarning(content)}
	}

	return testModelResult{OK: true}
}

// truncateForWarning keeps a failed probe's reply short enough to render in the
// configure stream and the splash alert.
func truncateForWarning(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 80 {
		return s[:80]
	}
	return s
}

func handleTestModel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	w.Header().Set("Content-Type", "application/json")

	cfg, err := loadTrustantConfig()
	if err != nil {
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}

	res := runTestModel(cfg)
	switch {
	case res.Error != "":
		json.NewEncoder(w).Encode(map[string]string{"error": res.Error})
	case res.AuthRequired:
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error":         res.Warning,
			"auth_required": true,
		})
	case res.OK:
		json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	default:
		json.NewEncoder(w).Encode(map[string]string{
			"status":  "warning",
			"warning": res.Warning,
		})
	}
}

func ollamaErrorMessage(bodyStr string) string {
	var payload struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(bodyStr), &payload); err == nil && payload.Error != "" {
		return payload.Error
	}
	return strings.TrimSpace(bodyStr)
}

func isOllamaSigninRequired(message string) bool {
	lower := strings.ToLower(message)
	if strings.Contains(lower, "usage limit") || strings.Contains(lower, "quota") || strings.Contains(lower, "upgrade") {
		return false
	}
	for _, token := range []string{
		"not logged in",
		"not signed in",
		"sign in",
		"sign-in",
		"signin",
		"unauthorized",
		"authentication",
		"401",
		"internal service error",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

// handleOllamaConnect returns the browser URL needed to connect the Ollama CLI
// identity used by Trustant to Ollama Cloud. The backend always invokes
// `ollama signin` and scrapes its output for the first https://ollama.com/connect
// URL — query strings from the calling page are not forwarded.
func handleOllamaConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if connectURL := runOllamaSignin(); connectURL != "" {
		json.NewEncoder(w).Encode(map[string]string{"url": connectURL})
		return
	}

	json.NewEncoder(w).Encode(map[string]string{
		"error": "Could not obtain an Ollama Cloud sign-in URL — run `ollama signin` in a terminal.",
	})
}

// runOllamaSignin executes `ollama signin` and returns the first
// https://ollama.com/connect URL it finds in the output, or "" if none.
var ollamaConnectURLPattern = regexp.MustCompile(`https://ollama\.com/connect\S*`)

func runOllamaSignin() string {
	cmd := exec.Command("ollama", "signin")
	cmd.Env = ollamaSigninEnv()
	log.Printf("ollama signin: running %s with HOME=%s", strings.Join(cmd.Args, " "), envValue(cmd.Env, "HOME"))
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	output := out.String()
	if err != nil {
		log.Printf("ollama signin: exited with error: %s; output:\n%s", err, output)
	} else {
		log.Printf("ollama signin: output:\n%s", output)
	}
	return ollamaConnectURLPattern.FindString(output)
}

func ollamaSigninEnv() []string {
	env := os.Environ()
	if home := strings.TrimSpace(WorkspaceDir); home != "" {
		env = append(env, "HOME="+home)
	}
	if endpoint := strings.TrimSpace(OllamaEndpoint); endpoint != "" {
		env = append(env, "OLLAMA_HOST="+endpoint)
	}
	return env
}

func envValue(env []string, key string) string {
	prefix := key + "="
	for i := len(env) - 1; i >= 0; i-- {
		if strings.HasPrefix(env[i], prefix) {
			return strings.TrimPrefix(env[i], prefix)
		}
	}
	return ""
}

// handleDiscoverModels proxies GET <base_url>/models against any
// OpenAI-compatible provider so the browser can list available models without
// CORS or mixed-content issues. Body shape: {"base_url": "...", "api_key": "..."}.
// When the saved provider is Ollama the host must be a routable LAN address —
// 127.0.0.1 / localhost are rejected because trustable-app runs inside a k3s VM
// and a loopback there is not the user's loopback.
func handleDiscoverModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")

	var req struct {
		BaseURL string `json:"base_url"`
		APIKey  string `json:"api_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "Invalid JSON: " + err.Error()})
		return
	}
	baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	if baseURL == "" {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "base_url is required"})
		return
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "base_url must be a parseable URL with scheme and host"})
		return
	}

	// Ollama-mode loopback guard: Trustant runs in a VM and cannot reach the
	// host's loopback. Only enforce for Ollama (other providers may legitimately
	// route via localhost from within the VM, e.g. side-cars).
	cfg, cfgErr := loadTrustantConfig()
	if cfgErr == nil && cfg.Provider == "ollama" {
		host := parsed.Hostname()
		if host == "127.0.0.1" || strings.EqualFold(host, "localhost") {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{
				"error": "Use the LAN IP of your machine, not 127.0.0.1 / localhost — Trustant runs inside a VM and cannot reach your loopback.",
			})
			return
		}
	}

	target := baseURL + "/models"
	apiKey := strings.TrimSpace(req.APIKey)
	log.Printf("discover-models: GET %s", target)
	client := &http.Client{Timeout: 5 * time.Second}
	httpReq, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	if apiKey != "" && apiKey != "dummy" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		log.Printf("discover-models: %s failed: %s", target, err)
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{"error": "Cannot reach " + target + ": " + err.Error()})
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		log.Printf("discover-models: %s returned %d: %s", target, resp.StatusCode, strings.TrimSpace(string(body)))
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{
			"error": fmt.Sprintf("Provider at %s returned status %d", target, resp.StatusCode),
		})
		return
	}

	// OpenAI-compatible shape: {"object": "list", "data": [{"id": "...", ...}, ...]}
	var parsedBody struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsedBody); err != nil {
		log.Printf("discover-models: parse error: %s; body: %s", err, strings.TrimSpace(string(body)))
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": "Invalid response: " + err.Error()})
		return
	}
	names := make([]string, 0, len(parsedBody.Data))
	for _, m := range parsedBody.Data {
		if id := strings.TrimSpace(m.ID); id != "" {
			names = append(names, id)
		}
	}
	sort.Strings(names)
	log.Printf("discover-models: %s returned %d models", target, len(names))
	json.NewEncoder(w).Encode(map[string]interface{}{"models": names})
}

// handleConfiguration handles GET and POST /api/configuration
func handleConfiguration(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		handleGetConfiguration(w, r)
	case http.MethodPost:
		handlePostConfiguration(w, r)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleGetConfiguration returns the merged configuration (base + workspace overrides)
func handleGetConfiguration(w http.ResponseWriter, r *http.Request) {
	cfg, err := loadTrustantConfig()
	if err != nil {
		http.Error(w, "Failed to read configuration: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if err := normalizeNotebookConfig(cfg); err != nil {
		http.Error(w, "Invalid notebook configuration: "+err.Error(), http.StatusInternalServerError)
		return
	}
	mergeLocalOllamaModels(cfg)
	payload, err := configurationPayload(cfg)
	if err != nil {
		http.Error(w, "Failed to prepare configuration: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(payload)
}

// handlePostConfiguration saves the provided configuration to workspace trustant.json
func handlePostConfiguration(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "Failed to read request body", http.StatusBadRequest)
		return
	}

	var cfg trustantConfig
	if err := json.Unmarshal(body, &cfg); err != nil {
		http.Error(w, "Invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	var notebookInput struct {
		Notebook struct {
			GitHubToken string `json:"github_token"`
			ClearToken  bool   `json:"clear_token"`
		} `json:"notebook"`
	}
	if err := json.Unmarshal(body, &notebookInput); err != nil {
		http.Error(w, "Invalid notebook configuration: "+err.Error(), http.StatusBadRequest)
		return
	}
	if _, err := validateNotebookGitHubTokenUpdate(notebookInput.Notebook.GitHubToken); err != nil {
		http.Error(w, "Invalid notebook configuration: "+err.Error(), http.StatusBadRequest)
		return
	}

	// Preserve existing apps and current from workspace config
	wsCfg, wsErr := loadWorkspaceConfig()
	if wsErr == nil {
		if wsCfg.Apps != nil && cfg.Apps == nil {
			cfg.Apps = wsCfg.Apps
		}
		if wsCfg.Current != "" && cfg.Current == "" {
			cfg.Current = wsCfg.Current
		}
		if wsCfg.Notebook != nil && cfg.Notebook == nil {
			cfg.Notebook = wsCfg.Notebook
		}
		// saveWorkspaceConfig writes the whole struct, so a payload that omits
		// predefined_env would erase it. The Configure page echoes the field
		// back, but a stale tab or any other client need not; preserving it here
		// is what stops saving a provider from wiping the user's variables.
		//
		// An EMPTY map is treated the same as an absent one. The page snapshots
		// the config at boot and echoes that snapshot, so a palette edited after
		// load comes back as the stale `{}` it was at boot — which is not nil and
		// used to sail straight through this guard and overwrite the palette.
		// This endpoint does not manage predefined_env at all (the card uses
		// /api/predefined-env), and several other pages POST here without
		// touching it, so no caller has a legitimate reason to clear it this way.
		// Clearing happens by removing the rows on the card.
		if len(wsCfg.PredefinedEnv) > 0 && len(cfg.PredefinedEnv) == 0 {
			cfg.PredefinedEnv = wsCfg.PredefinedEnv
		}
		// Same guard for the production pool. No page posts it here at all — it
		// is written only by a publish — so an omitted or empty map always means
		// "unchanged", never "clear".
		if len(wsCfg.SharedProduction) > 0 && len(cfg.SharedProduction) == 0 {
			cfg.SharedProduction = wsCfg.SharedProduction
		}
		cfg.LegacyPredefinedEnvProduction = nil
	}

	if err := normalizeNotebookConfig(&cfg); err != nil {
		http.Error(w, "Invalid notebook configuration: "+err.Error(), http.StatusBadRequest)
		return
	}

	// Catalog re-seeds (splash/applist) post only status.ollama; keep the
	// models installed on the built-in Ollama so they are not dropped.
	mergeLocalOllamaModels(&cfg)
	if err := validatePiModelSelection(&cfg); err != nil {
		http.Error(w, "Invalid model selection: "+err.Error(), http.StatusBadRequest)
		return
	}

	if err := saveWorkspaceConfig(&cfg); err != nil {
		http.Error(w, "Failed to save configuration: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if err := updateNotebookGitHubToken(
		notebookInput.Notebook.GitHubToken,
		notebookInput.Notebook.ClearToken,
	); err != nil {
		http.Error(w, "Failed to save notebook credentials: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Regenerate per-app .env files.
	regenerateAllAppEnvFiles()

	// Project assets are generated per app at launch. Reload the merged config
	// for the connectivity probe and Pi's global native configuration.
	merged, mergedErr := loadTrustantConfig()
	if mergedErr != nil {
		http.Error(w, "Failed to reload merged configuration: "+mergedErr.Error(), http.StatusInternalServerError)
		return
	}

	// Connectivity probe. Failures are reported as testmodel.ok=false (HTTP 200)
	// and do not overwrite a previously working Pi configuration.
	test := runTestModel(merged)
	if test.OK {
		if err := writePiGlobalConfig(merged); err != nil {
			http.Error(w, "Failed to write Pi configuration: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if _, err := writeHermesConfig(merged); err != nil {
			log.Printf("Hermes configuration not written: %s", err)
		}
		if err := syncAISharedVariables(merged); err != nil {
			http.Error(w, "Failed to set the AI shared variables: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	result := map[string]interface{}{"ok": test.OK}
	if !test.OK {
		msg := test.Error
		if msg == "" {
			msg = test.Warning
		}
		if msg == "" {
			msg = "connection test failed"
		}
		result["error"] = msg
		if test.AuthRequired {
			result["auth_required"] = true
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":    "saved",
		"testmodel": result,
	})
}

// EnvVar represents a single environment variable with dev and prod values
type EnvVar struct {
	Name      string `json:"name"`
	DevValue  string `json:"dev_value"`
	ProdValue string `json:"prod_value"`
	Readonly  bool   `json:"readonly,omitempty"`
	Fixed     bool   `json:"fixed,omitempty"`
	// Imported marks a variable whose value comes from the shared pool via a
	// .env.dist binding. The editor renders it with the pull-down below rather
	// than a plain text field, so it can be re-pointed at another producer.
	// See spec/19-import.md.
	Imported bool `json:"imported,omitempty"`
	// Source is the pool entry currently feeding an imported variable, and
	// Matches the pool entries its pattern allows. Both are derived state,
	// ignored on POST.
	Source  string   `json:"source,omitempty"`
	Matches []string `json:"matches,omitempty"`
	// ProdSource and ProdMatches are the same for the production column,
	// resolved against the pool of the app's production OPS_APIHOST only.
	ProdSource  string   `json:"prod_source,omitempty"`
	ProdMatches []string `json:"prod_matches,omitempty"`
}

// AppEnvConfig represents the full env configuration for an app
type AppEnvConfig struct {
	Vars     []EnvVar `json:"vars"`
	LocalEnv []string `json:"localenv_keys"`
	// ProdHost is the production apihost the prod_* fields were resolved
	// against; the editor posts production choices for that host.
	ProdHost string `json:"prod_host,omitempty"`
}

// parseEnvFile parses a .env file into a map
func parseEnvFile(path string) map[string]string {
	result := make(map[string]string)
	data, err := os.ReadFile(path)
	if err != nil {
		return result
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			result[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
		}
	}
	return result
}

// writeEnvFile writes a map of key-value pairs to a .env file
func writeEnvFile(path string, vars map[string]string, order []string) error {
	var lines []string
	written := make(map[string]bool)
	for _, k := range order {
		if v, ok := vars[k]; ok {
			lines = append(lines, fmt.Sprintf("%s=%s", k, v))
			written[k] = true
		}
	}
	for k, v := range vars {
		if !written[k] {
			lines = append(lines, fmt.Sprintf("%s=%s", k, v))
		}
	}
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600)
}

// isServiceRuntimeEnvKey: MONGODB_URI is legacy (issue #230 removed MongoDB);
// it stays reserved so a stale value in an app .env is never propagated.
func isServiceRuntimeEnvKey(name string) bool {
	return name == "MONGODB_URI"
}

// envDistFixedKeys are the variables the server supplies itself on every launch,
// from the workspace config rather than from anything the user provides. They are
// excluded from .env.dist entirely: listing them would state a requirement the
// user can neither satisfy nor is ever asked to, so they are neither generated
// into the manifest nor treated as required when one already lists them.
var envDistFixedKeys = []string{"OPS_USER", "OPS_PASSWORD", "OPS_APIHOST", "OPS_REPO", "OPS_SKILLS"}

func isEnvDistFixedKey(name string) bool {
	for _, k := range envDistFixedKeys {
		if k == name {
			return true
		}
	}
	return false
}

// generateAppEnvFiles writes .env and .env.production for an app in its
// workbench directory, filling any declared-but-empty variable from the shared
// pool (see shared.go).
func generateAppEnvFiles(appName string) error {
	cfg, err := loadTrustantConfig()
	if err != nil {
		return err
	}

	workbenchPath := filepath.Join(WorkbenchDir, appName)

	// An app can be configured before it has ever been launched: a fresh clone
	// exists in the workspace with no workbench checkout, and the missing-variable
	// flow sends the user to the env editor right then. There is nowhere to write
	// yet, and nothing is lost — launch regenerates all three files immediately
	// after cloning workspace → workbench. Treat it as a no-op rather than an
	// error, so saving config for a not-yet-launched app stays clean.
	if _, err := os.Stat(workbenchPath); os.IsNotExist(err) {
		return nil
	}

	appCfg := cfg.Apps[appName]
	if appCfg == nil {
		appCfg = &AppConfig{
			Development: make(map[string]string),
			Production:  make(map[string]string),
		}
	}

	// Build development env
	devVars := make(map[string]string)
	devVars["OPS_USER"] = appName
	devVars["OPS_PASSWORD"] = appCfg.Password
	devVars["OPS_APIHOST"] = developmentAPIHost()
	devVars["OPS_REPO"] = getAppRepo(appName)
	devVars["OPS_SKILLS"] = OpsSkills

	// Per-app development overrides (no global env section; predefined_env is a
	// palette the user copies from by hand, never an input here). Service runtime
	// credentials from ops ide login are intentionally not written here: they are
	// injected only into the OpenCode/ops process environment at launch time.
	for k, v := range appCfg.Development {
		if isServiceRuntimeEnvKey(k) {
			continue
		}
		// A value of the form ${{NAME}} is a reference to a shared variable, so
		// the app tracks that entry and a rotated credential reaches it rather
		// than a copy frozen in the config (spec/19-import.md). The reference
		// itself is never written to .env — the app gets the value.
		if src, isRef := importRefTarget(v); isRef {
			if shared, ok := cfg.PredefinedEnv[src]; ok && strings.TrimSpace(shared) != "" {
				devVars[k] = shared
			}
			continue
		}
		// Empty-only: a value the user typed always wins, and the pool is never
		// a source of variables the app does not already declare.
		if strings.TrimSpace(v) == "" {
			if shared, ok := cfg.PredefinedEnv[k]; ok && strings.TrimSpace(shared) != "" {
				v = shared
			}
		}
		devVars[k] = v
	}

	// Imports declared in .env.dist are variables too: they are not in the config
	// until the popup resolves them, but an unambiguous one needs no decision and
	// must reach .env all the same.
	for _, b := range readAppEnvDistBindings(appName) {
		if _, ok := devVars[b.Name]; ok {
			continue
		}
		if isEnvDistFixedKey(b.Name) || isServiceRuntimeEnvKey(b.Name) {
			continue
		}
		res := resolveOneImport(b, appCfg.Development, cfg.PredefinedEnv)
		if res.fillable() {
			devVars[b.Name] = res.Value
		}
	}

	// Build production env
	prodVars := make(map[string]string)
	// Production values come from the pool of the app's OWN target host: the
	// same name on another cluster is a different secret.
	prodHost := appCfg.Production["OPS_APIHOST"]
	prodPool := productionPool(cfg, prodHost)
	for k, v := range appCfg.Production {
		if isServiceRuntimeEnvKey(k) {
			continue
		}
		// A ${{NAME}} reference recorded by the publish popup: the app gets the
		// host's value, never the reference itself.
		if src, isRef := importRefTarget(v); isRef {
			if shared, ok := prodPool[src]; ok && strings.TrimSpace(shared) != "" {
				prodVars[k] = shared
			}
			continue
		}
		if strings.TrimSpace(v) == "" {
			if shared, ok := prodPool[k]; ok && strings.TrimSpace(shared) != "" {
				v = shared
			}
		}
		prodVars[k] = v
	}

	// Imports reach production too: .env.dist bindings and development ${{ref}}
	// choices, resolved against the target host's pool (spec/19-import.md).
	if sharedHostKey(prodHost) != "" {
		for _, res := range resolveProductionImportsFrom(cfg, appName, prodHost) {
			if v, set := prodVars[res.Name]; set && strings.TrimSpace(v) != "" {
				continue
			}
			if res.fillable() {
				prodVars[res.Name] = res.Value
			}
		}
	}

	order := []string{"OPS_USER", "OPS_PASSWORD", "OPS_APIHOST", "OPS_REPO", "OPS_SKILLS"}

	envPath := filepath.Join(workbenchPath, ".env")
	if err := writeEnvFile(envPath, devVars, order); err != nil {
		return fmt.Errorf("failed to write .env: %w", err)
	}

	if len(prodVars) > 0 {
		prodPath := filepath.Join(workbenchPath, ".env.production")
		if err := writeEnvFile(prodPath, prodVars, order); err != nil {
			return fmt.Errorf("failed to write .env.production: %w", err)
		}
	}

	// .env.dist is NOT written here. It is a source file, owned by the Import tab
	// of the Share dialog (spec/19-import.md): it declares which pool variables
	// fill this app's variables, and regenerating it from the config would erase
	// the user's patterns on every launch. The two files are disjoint — .env holds
	// what has a value, .env.dist what is still to be imported.

	return nil
}

// regenerateAllAppEnvFiles regenerates .env files for all apps that have a workbench
func regenerateAllAppEnvFiles() {
	cfg, err := loadTrustantConfig()
	if err != nil {
		log.Printf("Warning: failed to load config for env regeneration: %s", err)
		return
	}
	for appName := range cfg.Apps {
		workbenchPath := filepath.Join(WorkbenchDir, appName)
		if _, err := os.Stat(workbenchPath); err == nil {
			if err := generateAppEnvFiles(appName); err != nil {
				log.Printf("Warning: failed to regenerate .env for %s: %s", appName, err)
			}
		}
	}
}

// handleAppConfig handles GET and POST /api/appconfig/<name>
func handleAppConfig(w http.ResponseWriter, r *http.Request) {

	name := strings.TrimPrefix(r.URL.Path, "/api/appconfig/")
	name = strings.TrimPrefix(name, "/api/appconfig")
	if name == "" || !namePattern.MatchString(name) {
		http.Error(w, "Invalid app name", http.StatusBadRequest)
		return
	}

	workspacePath := filepath.Join(WorkspaceDir, "workspace", name)
	if _, err := os.Stat(workspacePath); os.IsNotExist(err) {
		// Logged because this branch returns before anything else runs: a save
		// that 404s here is otherwise invisible in the server log, which is what
		// made a failed app creation look like a broken config editor.
		log.Printf("appconfig %s: app not found at %s", name, workspacePath)
		http.Error(w, "App not found", http.StatusNotFound)
		return
	}

	switch r.Method {
	case http.MethodGet:
		handleGetAppConfig(w, r, name, workspacePath)
	case http.MethodPost:
		handlePostAppConfig(w, r, name, workspacePath)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func handleGetAppConfig(w http.ResponseWriter, r *http.Request, name, workspacePath string) {
	out, err := appEnvConfig(name)
	if err != nil {
		http.Error(w, "Failed to load config: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// appEnvConfig is the env editor's view of an app: the fixed rows, its own
// variables and its imports. GET /api/appconfig/<name> and the Env tab's
// env_get (mcpenv.go) both serve it.
func appEnvConfig(name string) (AppEnvConfig, error) {
	cfg, err := loadTrustantConfig()
	if err != nil {
		return AppEnvConfig{}, err
	}

	appCfg := cfg.Apps[name]
	if appCfg == nil {
		appCfg = &AppConfig{
			Development: make(map[string]string),
			Production:  make(map[string]string),
		}
	}
	if appCfg.Development == nil {
		appCfg.Development = make(map[string]string)
	}
	if appCfg.Production == nil {
		appCfg.Production = make(map[string]string)
	}

	fixedKeys := []string{"OPS_APIHOST", "OPS_USER", "OPS_PASSWORD", "OPS_REPO", "OPS_SKILLS"}
	var vars []EnvVar

	// Fixed rows (readonly)
	vars = append(vars, EnvVar{Name: "OPS_USER", DevValue: name, ProdValue: appCfg.Production["OPS_USER"], Readonly: true})
	vars = append(vars, EnvVar{Name: "OPS_PASSWORD", DevValue: appCfg.Password, ProdValue: appCfg.Production["OPS_PASSWORD"], Readonly: true})
	vars = append(vars, EnvVar{Name: "OPS_APIHOST", DevValue: developmentAPIHost(), ProdValue: appCfg.Production["OPS_APIHOST"], Readonly: true})
	vars = append(vars, EnvVar{Name: "OPS_REPO", DevValue: getAppRepo(name), ProdValue: appCfg.Production["OPS_REPO"], Readonly: true})
	vars = append(vars, EnvVar{Name: "OPS_SKILLS", DevValue: OpsSkills, ProdValue: appCfg.Production["OPS_SKILLS"], Readonly: true})

	// Custom vars (per-app development/production only — there is no global env
	// section, and predefined_env is never merged in here)
	seen := make(map[string]bool)
	for _, k := range fixedKeys {
		seen[k] = true
	}

	for k := range appCfg.Development {
		if !seen[k] && !isServiceRuntimeEnvKey(k) {
			vars = append(vars, EnvVar{
				Name:      k,
				DevValue:  appCfg.Development[k],
				ProdValue: appCfg.Production[k],
			})
			seen[k] = true
		}
	}
	for k := range appCfg.Production {
		if !seen[k] && !isServiceRuntimeEnvKey(k) {
			vars = append(vars, EnvVar{
				Name:      k,
				DevValue:  appCfg.Development[k],
				ProdValue: appCfg.Production[k],
			})
			seen[k] = true
		}
	}

	// Imported variables. A row already present is annotated in place rather
	// than duplicated: the user resolved it once, and the editor must offer the
	// pull-down to re-point it, not a second row for the same name.
	for _, b := range readAppEnvDistBindings(name) {
		if isEnvDistFixedKey(b.Name) || isServiceRuntimeEnvKey(b.Name) {
			continue
		}
		res := resolveOneImport(b, appCfg.Development, cfg.PredefinedEnv)
		if seen[b.Name] {
			for i := range vars {
				if vars[i].Name == b.Name {
					vars[i].Imported = true
					vars[i].Source = res.Source
					vars[i].Matches = res.Matches
					// The stored value may be a ${{NAME}} reference, which is
					// storage, not something to show: the editor renders the
					// value the app will actually get.
					if res.Source != "" {
						vars[i].DevValue = res.Value
					}
					break
				}
			}
			continue
		}
		vars = append(vars, EnvVar{
			Name:      b.Name,
			DevValue:  res.Value,
			ProdValue: appCfg.Production[b.Name],
			Imported:  true,
			Source:    res.Source,
			Matches:   res.Matches,
		})
		seen[b.Name] = true
	}

	// The production column of an import gets its own pull-down, fed by the
	// production host's pool. Without a production apihost there is no pool.
	prodHost := strings.TrimSpace(appCfg.Production["OPS_APIHOST"])
	if sharedHostKey(prodHost) != "" {
		for _, res := range resolveProductionImportsFrom(cfg, name, prodHost) {
			for i := range vars {
				if vars[i].Name != res.Name {
					continue
				}
				vars[i].ProdSource = res.Source
				vars[i].ProdMatches = res.Matches
				if res.Source != "" && vars[i].ProdMatches == nil {
					vars[i].ProdMatches = []string{res.Source}
				}
				// Show what production will get, never the ${{…}} storage.
				if res.Source != "" {
					vars[i].ProdValue = res.Value
				}
				break
			}
		}
	}

	return AppEnvConfig{
		Vars:     vars,
		LocalEnv: nil,
		ProdHost: prodHost,
	}, nil
}

func handlePostAppConfig(w http.ResponseWriter, r *http.Request, name, workspacePath string) {
	var req struct {
		Vars []EnvVar `json:"vars"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	if status, err := saveAppEnvVars(name, req.Vars); err != nil {
		if status == http.StatusBadRequest {
			writeJSONError(w, status, err.Error())
		} else {
			http.Error(w, err.Error(), status)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "saved"})
}

// saveAppEnvVars replaces an app's development and production variables with
// vars and regenerates its .env files. POST /api/appconfig/<name> and the Env
// tab's env_save (mcpenv.go) both end here. The status is the HTTP status of
// the error: 400 is a refused row.
func saveAppEnvVars(name string, vars []EnvVar) (int, error) {
	wsCfg, err := loadWorkspaceConfig()
	if err != nil {
		return http.StatusInternalServerError, fmt.Errorf("Failed to load config: %w", err)
	}

	if wsCfg.Apps == nil {
		wsCfg.Apps = make(map[string]*AppConfig)
	}
	if wsCfg.Apps[name] == nil {
		wsCfg.Apps[name] = &AppConfig{}
	}

	// Imports are declared in .env.dist, not here: an import row arrives with the
	// value the pool gave it, and an unresolved one legitimately has none.
	importNames := make(map[string]bool)
	for _, b := range readAppEnvDistBindings(name) {
		importNames[b.Name] = true
	}

	// An imported row arrives carrying the value its pool entry resolved to, not
	// the ${{X}} reference that is stored. Writing that copy back would cut the
	// link to the producer, so a value equal to its resolution keeps whatever
	// was stored before (the reference, or nothing for a followed dev choice).
	devResolved, prodResolved := map[string]string{}, map[string]string{}
	var oldDev, oldProd map[string]string
	if wsCfg.Apps[name] != nil {
		oldDev, oldProd = wsCfg.Apps[name].Development, wsCfg.Apps[name].Production
	}
	if cfg, err := loadTrustantConfig(); err == nil {
		dev := map[string]string{}
		if a := cfg.Apps[name]; a != nil && a.Development != nil {
			dev = a.Development
		}
		for _, b := range readAppEnvDistBindings(name) {
			if res := resolveOneImport(b, dev, cfg.PredefinedEnv); res.Source != "" {
				devResolved[b.Name] = res.Value
			}
		}
		if a := cfg.Apps[name]; a != nil {
			if host := a.Production["OPS_APIHOST"]; sharedHostKey(host) != "" {
				for _, res := range resolveProductionImportsFrom(cfg, name, host) {
					if res.Source != "" {
						prodResolved[res.Name] = res.Value
					}
				}
			}
		}
	}

	devVars := make(map[string]string)
	prodVars := make(map[string]string)
	for _, v := range vars {
		if r, ok := devResolved[v.Name]; ok && v.DevValue == r {
			v.DevValue = oldDev[v.Name]
		}
		if r, ok := prodResolved[v.Name]; ok && v.ProdValue == r {
			v.ProdValue = oldProd[v.Name]
		}
		if v.Name == "" {
			continue
		}
		if isServiceRuntimeEnvKey(v.Name) {
			continue
		}
		// The env editor holds only variables that have a value. A blank one is
		// not an under-specified variable to be carried along: it belongs in
		// .env.dist, edited in the Import tab, where the pool can fill it. The two
		// files are disjoint and this is the half that enforces it
		// (spec/19-import.md).
		if strings.TrimSpace(v.DevValue) == "" && strings.TrimSpace(v.ProdValue) == "" {
			if importNames[v.Name] {
				continue
			}
			return http.StatusBadRequest,
				fmt.Errorf("%q has no value. Give it one, or declare it in the Import tab to take its value from a shared variable.", v.Name)
		}
		if v.DevValue != "" {
			devVars[v.Name] = v.DevValue
		}
		if v.ProdValue != "" {
			prodVars[v.Name] = v.ProdValue
		}
	}

	wsCfg.Apps[name].Development = devVars
	wsCfg.Apps[name].Production = prodVars

	if err := saveWorkspaceConfig(wsCfg); err != nil {
		return http.StatusInternalServerError, fmt.Errorf("Failed to save: %w", err)
	}

	// Regenerate .env files from config
	if err := generateAppEnvFiles(name); err != nil {
		log.Printf("Warning: failed to regenerate .env for %s: %s", name, err)
	}

	return http.StatusOK, nil
}

// Predefined environment variables. These live on their own endpoint rather
// than riding POST /api/configuration because that handler runs a model
// connectivity probe on every call and the Configure page navigates away when
// it succeeds — editing a variable must do neither. See spec/2a-config.md.

// predefinedEnvNamePattern is what a shell and a .env file will accept.
var predefinedEnvNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// maxPredefinedEnvVars stops the config file being used as a data store.
const maxPredefinedEnvVars = 256

// PredefinedEnvVar is one name/value pair as exchanged with the frontend. The
// list form keeps the order stable for rendering; storage is a map.
type PredefinedEnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	// App names the producing app when the value comes from a .env.shared
	// declaration rather than being typed by hand. Read-only in the UI, and
	// protected from POST: it is derived state.
	App string `json:"app,omitempty"`
}

func handlePredefinedEnv(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		handleGetPredefinedEnv(w, r)
	case http.MethodPost:
		handlePostPredefinedEnv(w, r)
	case http.MethodDelete:
		handleDeletePredefinedEnv(w, r)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleDeletePredefinedEnv removes ONE pool variable by name, from the
// development pool and from every per-host production pool, whether it is
// app-produced or typed by hand.
//
// This is the only way to drop an app-produced entry. handlePostPredefinedEnv
// deliberately carries those over, because it receives the whole set and a
// stale tab must not be able to silently drop a live export. Naming one
// variable makes the intent explicit, which is what makes the removal safe
// here and unsafe there — so that carry-over stays exactly as it is.
//
// Removing a name that is not in the pool is success: the button is idempotent
// and a double-click is not an error.
func handleDeletePredefinedEnv(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		http.Error(w, "Variable name is required", http.StatusBadRequest)
		return
	}

	wsCfg, err := loadWorkspaceConfig()
	if err != nil {
		http.Error(w, "Failed to read configuration: "+err.Error(), http.StatusInternalServerError)
		return
	}

	removed := removeSharedPoolVar(wsCfg, name)
	if removed > 0 {
		if err := saveWorkspaceConfig(wsCfg); err != nil {
			http.Error(w, "Failed to save configuration: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"status": "deleted", "removed": removed})
}

// handleGetPredefinedEnv returns the merged set, sorted by name so the table
// renders in a stable order.
func handleGetPredefinedEnv(w http.ResponseWriter, r *http.Request) {
	cfg, err := loadTrustantConfig()
	if err != nil {
		http.Error(w, "Failed to read configuration: "+err.Error(), http.StatusInternalServerError)
		return
	}
	names := make([]string, 0, len(cfg.PredefinedEnv))
	for name := range cfg.PredefinedEnv {
		names = append(names, name)
	}
	sort.Strings(names)
	vars := make([]PredefinedEnvVar, 0, len(names))
	for _, name := range names {
		v := PredefinedEnvVar{Name: name, Value: cfg.PredefinedEnv[name]}
		// The frontend needs to know which rows it may not edit: an app-produced
		// value is derived from that app's .env.shared and is replaced on the
		// next refresh, so editing it here would silently do nothing.
		if app, ok := sharedProducerOf(name, cfg.Apps); ok {
			v.App = app
		}
		vars = append(vars, v)
	}

	// The production pool, grouped host → producing app, so the Configure card
	// can show which cluster and which app each value belongs to. Ownership is
	// the map key here, never a name prefix.
	production := make(map[string]map[string][]PredefinedEnvVar)
	for host, apps := range cfg.SharedProduction {
		production[host] = make(map[string][]PredefinedEnvVar)
		for app, pool := range apps {
			appNames := make([]string, 0, len(pool))
			for name := range pool {
				appNames = append(appNames, name)
			}
			sort.Strings(appNames)
			appVars := make([]PredefinedEnvVar, 0, len(appNames))
			for _, name := range appNames {
				appVars = append(appVars, PredefinedEnvVar{Name: name, Value: pool[name], App: app})
			}
			production[host][app] = appVars
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"vars":       vars,
		"production": production,
	})
}

// handlePostPredefinedEnv replaces the whole set. It touches only
// PredefinedEnv on the workspace config, so nothing else in the file moves.
func handlePostPredefinedEnv(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Vars []PredefinedEnvVar `json:"vars"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "Invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if len(request.Vars) > maxPredefinedEnvVars {
		http.Error(
			w,
			fmt.Sprintf("Too many predefined variables: %d exceeds the limit of %d", len(request.Vars), maxPredefinedEnvVars),
			http.StatusBadRequest,
		)
		return
	}
	predefined := make(map[string]string)
	for _, v := range request.Vars {
		name := strings.TrimSpace(v.Name)
		// A blank row is how the table represents "not filled in yet"; drop it
		// rather than failing the save the user just asked for.
		if name == "" {
			continue
		}
		if !predefinedEnvNamePattern.MatchString(name) {
			http.Error(w, "Invalid variable name: "+name, http.StatusBadRequest)
			return
		}
		if _, exists := predefined[name]; exists {
			http.Error(w, "Duplicate variable name: "+name, http.StatusBadRequest)
			return
		}
		// An empty value is allowed: it records the name as predefined without
		// yet having something to offer, and will not satisfy a required key.
		predefined[name] = v.Value
	}

	wsCfg, err := loadWorkspaceConfig()
	if err != nil {
		http.Error(w, "Failed to read configuration: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// App-produced values are derived from a .env.shared and are refreshed on
	// every launch. The page renders them read-only, but it posts the whole set,
	// so carry them over verbatim rather than letting a stale tab drop or
	// rewrite one — the edit would be silently undone by the next refresh
	// anyway, and dropping one would break a consumer until then.
	cfg, err := loadTrustantConfig()
	if err != nil {
		http.Error(w, "Failed to read configuration: "+err.Error(), http.StatusInternalServerError)
		return
	}
	for name, value := range wsCfg.PredefinedEnv {
		if _, ok := sharedProducerOf(name, cfg.Apps); ok {
			predefined[name] = value
		}
	}

	if len(predefined) == 0 {
		wsCfg.PredefinedEnv = nil
	} else {
		wsCfg.PredefinedEnv = predefined
	}
	if err := saveWorkspaceConfig(wsCfg); err != nil {
		http.Error(w, "Failed to save configuration: "+err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"status": "saved", "count": len(predefined)})
}

// defaultEnvFileName is an OPTIONAL palette seed in the process working
// directory, next to the mandatory .env. The two are unrelated: .env is server
// configuration read by loadEnv, this one only pre-fills the predefined_env
// palette the user sees on the Configure page.
const defaultEnvFileName = ".env.default"

// importDefaultPredefinedEnv folds ./.env.default into predefined_env, adding
// only names that are not already present. Keeping existing values makes the
// import idempotent: it runs on every start and must never clobber an edit the
// user made on the Configure page.
func importDefaultPredefinedEnv() error {
	if _, statErr := os.Stat(defaultEnvFileName); statErr != nil {
		if os.IsNotExist(statErr) {
			return nil
		}
		return fmt.Errorf("failed to stat %s: %w", defaultEnvFileName, statErr)
	}

	parsed := parseEnvFile(defaultEnvFileName)
	if len(parsed) == 0 {
		log.Printf("  %s has no variables to import", defaultEnvFileName)
		return nil
	}

	// The workspace layer, not the merged one: saving a merged config would
	// fold the base defaults into the workspace file.
	wsCfg, err := loadWorkspaceConfig()
	if err != nil {
		return fmt.Errorf("failed to read configuration: %w", err)
	}

	// Sorted so a truncated import at the cap is deterministic rather than
	// dependent on map iteration order.
	names := make([]string, 0, len(parsed))
	for name := range parsed {
		names = append(names, name)
	}
	sort.Strings(names)

	added := make([]string, 0, len(names))
	dropped := 0
	for _, name := range names {
		if !predefinedEnvNamePattern.MatchString(name) {
			log.Printf("  Skipping invalid variable name in %s: %s", defaultEnvFileName, name)
			continue
		}
		// Present with an empty value is a deliberate "recorded, no value yet"
		// state (spec/2a-config.md); it counts as present and is kept.
		if _, exists := wsCfg.PredefinedEnv[name]; exists {
			continue
		}
		if len(wsCfg.PredefinedEnv) >= maxPredefinedEnvVars {
			dropped++
			continue
		}
		if wsCfg.PredefinedEnv == nil {
			wsCfg.PredefinedEnv = make(map[string]string)
		}
		wsCfg.PredefinedEnv[name] = parsed[name]
		added = append(added, name)
	}
	if dropped > 0 {
		log.Printf("  Dropped %d variable(s) from %s: predefined_env is at its limit of %d",
			dropped, defaultEnvFileName, maxPredefinedEnvVars)
	}
	if len(added) == 0 {
		// Nothing new: do not write, or the config file churns on every restart.
		return nil
	}
	if err := saveWorkspaceConfig(wsCfg); err != nil {
		return fmt.Errorf("failed to save configuration: %w", err)
	}
	// Names only. Values may be credentials.
	log.Printf("  Imported %d variable(s) from %s: %s", len(added), defaultEnvFileName, strings.Join(added, ", "))
	return nil
}
