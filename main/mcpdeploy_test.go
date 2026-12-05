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

func TestActionFor(t *testing.T) {
	for path, want := range map[string]*actionTarget{
		"packages/hello/world.py":            {Action: "packages/hello/world.py"},
		"packages/hello/multi/__main__.py":   {Action: "packages/hello/multi"},
		"packages/hello/multi/lib/x.py":      {Action: "packages/hello/multi"},
		"packages/hello/multi":               {Action: "packages/hello/multi"},
		"./packages/hello/../hello/world.js": {Action: "packages/hello/world.js"},
		"packages/hello/.env":                {Package: "hello"},
		"packages/.env":                      {Package: "*"},
		"packages/hello":                     nil,
		"packages/hello/.hidden":             nil,
		"packages/.git/x/y":                  nil,
		"src/App.tsx":                        nil,
		"packagesx/a/b.py":                   nil,
		"packages/hello/multi.zip":           nil,
	} {
		got, ok := actionFor(path)
		if want == nil {
			if ok {
				t.Errorf("%s: want no action, got %+v", path, got)
			}
			continue
		}
		if !ok || got != *want {
			t.Errorf("%s: got %+v %v, want %+v", path, got, ok, *want)
		}
	}
	for action, want := range map[string]string{"packages/hello/world.py": "hello/world", "packages/hello/multi": "hello/multi",
		"packages/a/b.min.js": "a/b"} {
		if got := actionName(action); got != want {
			t.Errorf("actionName(%s) = %s, want %s", action, got, want)
		}
	}
}

// fakeOps installs a fake ops that appends "<args> AUTH_CHECK=<v>" to a log,
// a fake ~/.wskprops, and a login stub that rewrites it.
func fakeOps(t *testing.T, failOn string) (log func() []string, logins *int) {
	t.Helper()
	dir := t.TempDir()
	logFile := filepath.Join(dir, "ops.log")
	script := filepath.Join(dir, "ops")
	body := "#!/bin/sh\necho \"$* AUTH_CHECK=$AUTH_CHECK\" >> " + logFile + "\n"
	if failOn != "" {
		body += "case \"$*\" in *" + failOn + "*) echo '❌ action not found'; exit 0;; esac\n"
	}
	if err := os.WriteFile(script, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
	props := filepath.Join(dir, "wskprops")
	os.WriteFile(props, []byte("APIHOST=http://miniops.me\nAUTH=other:key\n"), 0644)
	savedCmd, savedProps, savedLogin, savedDeploys := mcpOpsCommand, wskpropsPath, mcpLoginForApp, mcpDeploys
	mcpOpsCommand = script
	wskpropsPath = func() string { return props }
	n := 0
	mcpLoginForApp = func(app string, production bool) error {
		n++
		return os.WriteFile(props, []byte("AUTH="+app+":key\n"), 0644)
	}
	mcpDeploys = &mcpDeployer{}
	t.Cleanup(func() {
		mcpOpsCommand, wskpropsPath, mcpLoginForApp, mcpDeploys = savedCmd, savedProps, savedLogin, savedDeploys
	})
	return func() []string {
		data, _ := os.ReadFile(logFile)
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}, &n
}

func TestFilesWriteDeploysOneAction(t *testing.T) {
	_, dir := mcpTestEnv(t)
	opsLog, logins := fakeOps(t, "")
	putFile(t, filepath.Join(dir, ".env"), "OPS_APIHOST=http://miniops.me\n")
	cs := connectTestMCP(t)

	out, isErr := callText(t, cs, "files_write", map[string]any{"path": "packages/hello/world.py", "content": "def main(a): return {}"})
	if isErr || !strings.Contains(out, "Deployed hello/world at http://mcpapp.miniops.me/api/my/hello/world") {
		t.Fatalf("files_write: %s", out)
	}
	if got := opsLog(); len(got) != 1 || got[0] != "ide deploy packages/hello/world.py AUTH_CHECK=mcpapp:key" {
		t.Fatalf("ops calls %q", got)
	}
	if *logins != 1 {
		t.Fatalf("logins %d: the first deploy logs in as mcpapp", *logins)
	}
	if strings.Contains(out, mcpAppReminder) {
		t.Error("a function is not a frontend change")
	}

	// Already logged in: no new login. deploy:false skips the deploy.
	callText(t, cs, "files_write", map[string]any{"path": "packages/hello/multi/__main__.py", "content": "x", "deploy": false})
	callText(t, cs, "files_write", map[string]any{"path": "packages/hello/multi/requirements.txt", "content": "x"})
	if got := opsLog(); len(got) != 2 || got[1] != "ide deploy packages/hello/multi AUTH_CHECK=mcpapp:key" || *logins != 1 {
		t.Fatalf("multi-file deploy: %q logins=%d", got, *logins)
	}

	// One file of a multi-file action: redeploy; the whole action: undeploy.
	callText(t, cs, "files_delete", map[string]any{"path": "packages/hello/multi/requirements.txt"})
	callText(t, cs, "files_delete", map[string]any{"path": "packages/hello/multi", "recursive": true})
	got := opsLog()
	if len(got) != 4 || got[2] != "ide deploy packages/hello/multi AUTH_CHECK=mcpapp:key" || got[3] != "action delete hello/multi AUTH_CHECK=mcpapp:key" {
		t.Fatalf("delete: %q", got)
	}

	// A package .env redeploys every action of the package.
	putFile(t, filepath.Join(dir, "packages", "hello", "other.js"), "x")
	callText(t, cs, "files_write", map[string]any{"path": "packages/hello/.env", "content": "A=1"})
	got = opsLog()
	if len(got) != 6 || got[4] != "ide deploy packages/hello/other.js AUTH_CHECK=mcpapp:key" || got[5] != "ide deploy packages/hello/world.py AUTH_CHECK=mcpapp:key" {
		t.Fatalf("package .env: %q", got)
	}

	// The UI logged ops in as another app meanwhile: log in again first.
	os.WriteFile(wskpropsPath(), []byte("AUTH=uiapp:key\n"), 0644)
	callText(t, cs, "action_deploy", map[string]any{"action": "hello/world"})
	if *logins != 2 {
		t.Fatalf("logins %d: a changed login must be redone", *logins)
	}

	// action_list reports the deploys.
	if out, _ := callText(t, cs, "action_list", nil); !strings.Contains(out, `"action": "hello/world"`) || !strings.Contains(out, `"changed_since": false`) {
		t.Fatalf("action_list: %s", out)
	}
}

func TestFilesWriteReportsDeployFailure(t *testing.T) {
	mcpTestEnv(t)
	fakeOps(t, "broken")
	cs := connectTestMCP(t)
	out, isErr := callText(t, cs, "files_write", map[string]any{"path": "packages/a/broken.py", "content": "x"})
	if !isErr || !strings.Contains(out, "deploying a/broken failed") || !strings.Contains(out, "❌") {
		t.Fatalf("a failed deploy must be an error with the output: %s", out)
	}
	if _, err := os.Stat(filepath.Join(mcpAppRoot(), "packages", "a", "broken.py")); err != nil {
		t.Fatal("the file must be written even when its deploy fails")
	}
}

func TestResolveActionArg(t *testing.T) {
	_, dir := mcpTestEnv(t)
	putFile(t, filepath.Join(dir, "packages", "hello", "world.py"), "x")
	putFile(t, filepath.Join(dir, "packages", "hello", "multi", "__main__.py"), "x")
	for arg, want := range map[string]actionTarget{
		"hello/world":             {Action: "packages/hello/world.py"},
		"packages/hello/world.py": {Action: "packages/hello/world.py"},
		"hello/multi":             {Action: "packages/hello/multi"},
		"hello":                   {Package: "hello"},
	} {
		if got, err := resolveActionArg(arg); err != nil || got != want {
			t.Errorf("%s: %+v %v", arg, got, err)
		}
	}
	for _, bad := range []string{"", "hello/missing", "nope", "../x/y"} {
		if _, err := resolveActionArg(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestActionInvoke(t *testing.T) {
	_, dir := mcpTestEnv(t)
	var got string
	ops := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Method + " " + r.URL.Path + " " + r.Header.Get("Content-Type")
		w.Write([]byte(`{"ok":true}`))
	}))
	defer ops.Close()
	putFile(t, filepath.Join(dir, ".env"), "OPS_HOST="+ops.URL+"\n")
	cs := connectTestMCP(t)
	out, isErr := callText(t, cs, "action_invoke", map[string]any{"action": "hello/world", "body": `{"a":1}`})
	if isErr || got != "POST /api/my/hello/world application/json" || !strings.Contains(out, `{\"ok\":true}`) {
		t.Fatalf("%s | %s", got, out)
	}
}

// TestBuildZipsAreNotActions: ops ide deploy leaves <name>.zip next to a
// folder action; listing it doubled the action, and a zip left behind by a
// deleted folder was redeployed, bringing the action back.
func TestBuildZipsAreNotActions(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "packages", "v1", "contacts"), 0755)
	for _, f := range []string{"v1/contacts/__main__.py", "v1/contacts.zip", "v1/myip.zip", "v1/hello.py"} {
		os.WriteFile(filepath.Join(root, "packages", filepath.FromSlash(f)), []byte("x"), 0644)
	}
	if got := strings.Join(listActions(root), " "); got != "packages/v1/contacts packages/v1/hello.py" {
		t.Fatalf("listActions: %s", got)
	}
	removeBuildZip(root, "v1/myip")
	removeBuildZip(root, "v1/contacts")
	if _, err := os.Stat(filepath.Join(root, "packages/v1/myip.zip")); !os.IsNotExist(err) {
		t.Fatal("the zip of a deleted folder stays")
	}
	if _, err := os.Stat(filepath.Join(root, "packages/v1/contacts.zip")); err != nil {
		t.Fatal("the zip of an existing folder was removed")
	}
}
