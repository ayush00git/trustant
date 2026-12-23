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
	"os"
	"strings"
)

// AI_* in main/.env as defaults of the Private AI form: spec/347-ai-env-defaults.md.

// aiEnvSettings are AI_BASE_URL, AI_API_KEY and AI_CHAT_MODEL as set in .env.
type aiEnvSettings struct {
	BaseURL string
	APIKey  string
	Model   string
}

var aiEnv aiEnvSettings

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

// payload is "ai_env" of GET /api/configuration: the values the splash offers
// in the Private AI form. Each variable is a default on its own; nil when none
// is set. Nothing here configures a provider.
func (s aiEnvSettings) payload() map[string]string {
	out := map[string]string{}
	for key, value := range map[string]string{
		"base_url": s.BaseURL, "api_key": s.APIKey, "chat_model": s.Model,
	} {
		if value != "" {
			out[key] = value
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// removeAIEnvHash deletes the state file of the automatic configuration this
// feature replaced (issue #336).
func removeAIEnvHash() {
	os.Remove(stateDir("ai-env.sha256"))
}
