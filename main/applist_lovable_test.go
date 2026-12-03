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
