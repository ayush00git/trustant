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

// Importing from Lovable is an Add App mode, not a row of the starter list, and
// must stay reachable when the template catalog is empty (issue #263).
func TestApplistLovableIsAnAddAppMode(t *testing.T) {
	page := htmlCode(readWebFile(t, "web/applist.html"))
	for _, want := range []string{
		`data-add-app-mode="lovable"`,
		">Import from Lovable<",
		"payload.source = 'lovable'",
		`<div id="addAppModes" class="mb-4">`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("applist.html is missing %q", want)
		}
	}
	for _, gone := range []string{"__lovable__", "'Lovable project repo'"} {
		if strings.Contains(page, gone) {
			t.Errorf("applist.html still has the Lovable starter row: %q", gone)
		}
	}
}
