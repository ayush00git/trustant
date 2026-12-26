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
	"strings"
	"testing"
)

// WHY (#307): the agent anchored every app to the starter look because the only
// frontend guidance was "use the existing React/Tailwind style". Keep the design
// section, the frontend loop and the explicit npm allowance in every source the
// agents read.
func TestFrontendQualityGuidance(t *testing.T) {
	for _, want := range []string{
		"## Frontend Design And Quality",
		"Use this execution loop for frontend work",
		"prefers-reduced-motion",
		"do not default to a grid of\n  identical cards",
		"frontend npm packages",
		"requirement and virtualenv restrictions below apply to Python actions only",
		"credential and secret rules apply everywhere",
	} {
		if !strings.Contains(openserverlessInstructionsMd, want) {
			t.Errorf("openserverless-instructions.md lacks %q", want)
		}
	}
	if strings.Contains(openserverlessInstructionsMd, "using the existing React/Tailwind style") {
		t.Error("openserverless-instructions.md must not pin the design to the starter style")
	}
	// The platform rules stay.
	for _, want := range []string{"Never create a backend server", "Never run foreground dev servers"} {
		if !strings.Contains(openserverlessInstructionsMd, want) {
			t.Errorf("openserverless-instructions.md lost %q", want)
		}
	}
	if !strings.Contains(appAgentsMd, "Frontend Design And Quality") {
		t.Error("app-agents.md must point at the frontend design section")
	}
	if !strings.Contains(mcpInstructions(), "Frontend quality is a primary goal") {
		t.Error("MCP instructions must make frontend quality a goal")
	}
}
