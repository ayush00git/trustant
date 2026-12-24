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

// startupapps.go: what the server makes sure of about the apps when it
// starts (spec/363-startup-apps.md): every app checked out in the workbench
// has its OpenWhisk account, and there is a current app.

import (
	"log"
	"os"
	"path/filepath"
	"sort"
)

// ensureStartupAccount is ensureAppAccount; a var so tests need no ops.
var ensureStartupAccount = ensureAppAccount

// workbenchApps lists the apps checked out in the workbench that still exist
// in the workspace.
func workbenchApps() []string {
	entries, err := os.ReadDir(WorkbenchDir)
	if err != nil {
		return nil
	}
	var apps []string
	for _, e := range entries {
		if e.IsDir() && mcpAppExists(e.Name()) {
			apps = append(apps, e.Name())
		}
	}
	sort.Strings(apps)
	return apps
}

// ensureWorkbenchAccounts recreates the missing OpenWhisk account of every
// workbench app from its .env, and returns how many checks failed. It holds
// the lifecycle lock so an init or a launch never checks the same account at
// the same time.
func ensureWorkbenchAccounts() int {
	apps := workbenchApps()
	if len(apps) == 0 {
		return 0
	}
	unlock := lockRuntimeLifecycle("startup account check")
	defer unlock()
	cfg, err := loadTrustantConfig()
	if err != nil {
		log.Printf("Startup apps: cannot load the configuration: %s", err)
		return len(apps)
	}
	failed := 0
	for _, app := range apps {
		if err := ensureStartupAccount(app, filepath.Join(WorkbenchDir, app), cfg); err != nil {
			failed++
			log.Printf("Startup apps: account of %s not available: %s", app, err)
			continue
		}
		log.Printf("Startup apps: account of %s available", app)
	}
	return failed
}

// ensureStartupApps runs in the background when the server starts: the
// accounts first, then the init of the current app, which selects or creates
// mcpapp when there is none (ensureMCPCurrentApp).
func ensureStartupApps() {
	ensureWorkbenchAccounts()
	mcpInit.start()
}
