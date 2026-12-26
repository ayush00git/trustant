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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newFilesWorkbench builds a workbench under a temp WorkbenchDir and returns the
// app name to address it with. The name must satisfy namePattern.
func newFilesWorkbench(t *testing.T) (name string, workbench string) {
	t.Helper()

	dir := t.TempDir()
	prev := WorkbenchDir
	WorkbenchDir = dir
	t.Cleanup(func() { WorkbenchDir = prev })

	name = "viewapp"
	workbench = filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Join(workbench, "src"), 0755); err != nil {
		t.Fatalf("mkdir workbench: %s", err)
	}
	return name, workbench
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir %s: %s", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %s", path, err)
	}
}

func getFiles(t *testing.T, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	handleFiles(rec, req)
	return rec
}

func TestFilesListSkipsNoise(t *testing.T) {
	name, workbench := newFilesWorkbench(t)

	writeFile(t, filepath.Join(workbench, "src", "App.tsx"), "export default 1\n")
	writeFile(t, filepath.Join(workbench, "package.json"), "{}\n")
	writeFile(t, filepath.Join(workbench, ".env"), "KEY=value\n")
	writeFile(t, filepath.Join(workbench, ".agents", "skills", "note.md"), "skill\n")
	// Noise that must not appear in the listing.
	writeFile(t, filepath.Join(workbench, ".git", "config"), "[core]\n")
	writeFile(t, filepath.Join(workbench, "node_modules", "left-pad", "index.js"), "module.exports=1\n")
	writeFile(t, filepath.Join(workbench, "dist", "bundle.js"), "bundled\n")
	writeFile(t, filepath.Join(workbench, ".DS_Store"), "junk\n")

	rec := getFiles(t, "/api/files/"+name)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	var resp struct {
		Files     []FileEntry `json:"files"`
		Truncated bool        `json:"truncated"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %s", err)
	}

	got := map[string]FileEntry{}
	for _, f := range resp.Files {
		got[f.Path] = f
	}

	for _, want := range []string{"src", "src/App.tsx", "package.json", ".env", ".agents"} {
		if _, ok := got[want]; !ok {
			t.Errorf("listing missing %q; got %v", want, got)
		}
	}
	// Heavy directories are listed like `ls` shows them, but not descended.
	for _, dir := range []string{"node_modules", "dist"} {
		if entry, ok := got[dir]; !ok || !entry.Dir {
			t.Errorf("listing should contain directory %q; got %+v", dir, entry)
		}
	}
	for _, unwanted := range []string{".git", ".git/config", "node_modules/left-pad", "node_modules/left-pad/index.js", "dist/bundle.js", ".DS_Store"} {
		if _, ok := got[unwanted]; ok {
			t.Errorf("listing should not contain %q", unwanted)
		}
	}

	if entry := got["src/App.tsx"]; entry.Dir || entry.Size == 0 {
		t.Errorf("src/App.tsx = %+v, want a file with non-zero size", entry)
	}
	if entry := got["src"]; !entry.Dir {
		t.Errorf("src = %+v, want a directory", entry)
	}

	if resp.Truncated {
		t.Errorf("truncated = true, want false for a small tree")
	}
}

// Files stay under their own directory, after its subdirectories, instead of
// being listed among the root files.
func TestFilesListIsInTreeOrder(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	for _, f := range []string{
		"public/robots.txt", "public/favicon.ico", "src/z/deep.ts", "src/App.tsx",
		"src-old/a.ts", "postcss.config.js", "small.txt", "a.txt",
	} {
		writeFile(t, filepath.Join(workbench, filepath.FromSlash(f)), "x\n")
	}

	rec := getFiles(t, "/api/files/"+name)
	var resp struct {
		Files []FileEntry `json:"files"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %s", err)
	}
	got := []string{}
	for _, f := range resp.Files {
		got = append(got, f.Path)
	}
	want := []string{
		"public", "public/favicon.ico", "public/robots.txt",
		"src", "src/z", "src/z/deep.ts", "src/App.tsx",
		"src-old", "src-old/a.ts",
		"a.txt", "postcss.config.js", "small.txt",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("order = %v\nwant    %v", got, want)
	}
}

func listPaths(t *testing.T, name string) map[string]bool {
	t.Helper()
	rec := getFiles(t, "/api/files/"+name)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	var resp struct {
		Files []FileEntry `json:"files"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %s", err)
	}
	paths := map[string]bool{}
	for _, f := range resp.Files {
		paths[f.Path] = true
	}
	return paths
}

// Issue #22: the listing must follow the disk, like `ls`, after moves/deletes.
func TestFilesListReflectsMovesAndDeletes(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	writeFile(t, filepath.Join(workbench, "src", "old.ts"), "a\n")
	writeFile(t, filepath.Join(workbench, "gone.txt"), "b\n")

	if p := listPaths(t, name); !p["src/old.ts"] || !p["gone.txt"] {
		t.Fatalf("initial listing missing files: %v", p)
	}

	if err := os.MkdirAll(filepath.Join(workbench, "lib"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(workbench, "src", "old.ts"), filepath.Join(workbench, "lib", "new.ts")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(workbench, "gone.txt")); err != nil {
		t.Fatal(err)
	}

	p := listPaths(t, name)
	for _, stale := range []string{"src/old.ts", "gone.txt"} {
		if p[stale] {
			t.Errorf("listing still shows %q after it was moved/deleted", stale)
		}
	}
	if !p["lib"] || !p["lib/new.ts"] {
		t.Errorf("listing missing moved file: %v", p)
	}
}

func TestFilesResponsesAreNotCached(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	writeFile(t, filepath.Join(workbench, "a.txt"), "a\n")

	for _, target := range []string{"/api/files/" + name, "/api/files/" + name + "?path=a.txt"} {
		if got := getFiles(t, target).Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s Cache-Control = %q, want no-store", target, got)
		}
	}
}

func TestFilesReadReturnsContent(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	writeFile(t, filepath.Join(workbench, "src", "App.tsx"), "export default 1\n")

	rec := getFiles(t, "/api/files/"+name+"?path=src/App.tsx")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	var resp struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		Binary  bool   `json:"binary"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %s", err)
	}
	if resp.Content != "export default 1\n" {
		t.Errorf("content = %q, want the file contents", resp.Content)
	}
	if resp.Path != "src/App.tsx" {
		t.Errorf("path = %q, want src/App.tsx", resp.Path)
	}
	if resp.Binary {
		t.Errorf("binary = true, want false for a text file")
	}
}

func TestFilesRejectsTraversal(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	// A secret living next to the workbench, i.e. what traversal would target.
	writeFile(t, filepath.Join(filepath.Dir(workbench), "secret.txt"), "top secret\n")

	for _, rel := range []string{
		"../secret.txt",
		"src/../../secret.txt",
		"..%2Fsecret.txt",
		"/etc/passwd",
		"src/../..",
	} {
		rec := getFiles(t, "/api/files/"+name+"?path="+rel)
		if rec.Code == http.StatusOK {
			t.Errorf("path=%q returned 200, want rejection (body %q)", rel, rec.Body.String())
			continue
		}
		if strings.Contains(rec.Body.String(), "top secret") {
			t.Errorf("path=%q leaked the out-of-workbench file", rel)
		}
	}
}

func TestFilesRejectsSymlinkEscape(t *testing.T) {
	name, workbench := newFilesWorkbench(t)

	outside := filepath.Join(filepath.Dir(workbench), "outside-secret.txt")
	writeFile(t, outside, "ssh private key\n")

	// A symlink the generated app could plausibly contain.
	link := filepath.Join(workbench, "escape.txt")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %s", err)
	}

	rec := getFiles(t, "/api/files/"+name+"?path=escape.txt")
	if rec.Code == http.StatusOK {
		t.Fatalf("symlink escape returned 200, want rejection (body %q)", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "ssh private key") {
		t.Fatalf("symlink escape leaked the target file")
	}
}

func TestFilesAllowsSymlinkInsideWorkbench(t *testing.T) {
	name, workbench := newFilesWorkbench(t)

	writeFile(t, filepath.Join(workbench, "src", "real.txt"), "inside content\n")
	link := filepath.Join(workbench, "alias.txt")
	if err := os.Symlink(filepath.Join(workbench, "src", "real.txt"), link); err != nil {
		t.Skipf("symlinks unavailable: %s", err)
	}

	rec := getFiles(t, "/api/files/"+name+"?path=alias.txt")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for a symlink that stays inside (body %q)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "inside content") {
		t.Errorf("body = %q, want the linked file's content", rec.Body.String())
	}
}

func TestFilesRejectsOversizeFile(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	writeFile(t, filepath.Join(workbench, "big.txt"), strings.Repeat("a", maxViewableFileSize+1))

	rec := getFiles(t, "/api/files/"+name+"?path=big.txt")
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 (body %q)", rec.Code, rec.Body.String())
	}
}

func TestFilesReportsBinaryWithoutContent(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	if err := os.WriteFile(filepath.Join(workbench, "logo.png"), []byte{0x89, 'P', 'N', 'G', 0x00, 0x1a, 0x0a}, 0644); err != nil {
		t.Fatalf("write binary: %s", err)
	}

	rec := getFiles(t, "/api/files/"+name+"?path=logo.png")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	var resp struct {
		Content string `json:"content"`
		Binary  bool   `json:"binary"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %s", err)
	}
	if !resp.Binary {
		t.Errorf("binary = false, want true for PNG bytes")
	}
	if resp.Content != "" {
		t.Errorf("content = %q, want empty for a binary file", resp.Content)
	}
}

func TestFilesRejectsBadNameAndMissingWorkbench(t *testing.T) {
	_, _ = newFilesWorkbench(t)

	if rec := getFiles(t, "/api/files/bad"); rec.Code != http.StatusBadRequest {
		t.Errorf("short name status = %d, want 400", rec.Code)
	}
	if rec := getFiles(t, "/api/files/"); rec.Code != http.StatusBadRequest {
		t.Errorf("empty name status = %d, want 400", rec.Code)
	}
	if rec := getFiles(t, "/api/files/../../etc"); rec.Code != http.StatusBadRequest {
		t.Errorf("traversal in name status = %d, want 400", rec.Code)
	}
	if rec := getFiles(t, "/api/files/missingapp"); rec.Code != http.StatusNotFound {
		t.Errorf("missing workbench status = %d, want 404", rec.Code)
	}
}

func TestFilesRejectsOtherMethods(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	writeFile(t, filepath.Join(workbench, "src", "App.tsx"), "export default 1\n")

	for _, method := range []string{http.MethodHead, http.MethodPatch} {
		if rec := sendFile(t, method, name, "src/App.tsx", "{}"); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s status = %d, want 405", method, rec.Code)
		}
	}
	wantFile(t, filepath.Join(workbench, "src", "App.tsx"), "export default 1\n")
}

func sendFile(t *testing.T, method, name, rel, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/api/files/"+name+"?path="+url.QueryEscape(rel), strings.NewReader(body))
	rec := httptest.NewRecorder()
	handleFiles(rec, req)
	return rec
}

// deleteFolder is the request sent after the user agreed to delete a folder.
func deleteFolder(t *testing.T, name, rel string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, "/api/files/"+name+"?path="+url.QueryEscape(rel)+"&dir=true", nil)
	rec := httptest.NewRecorder()
	handleFiles(rec, req)
	return rec
}

func saveFileReq(t *testing.T, name, rel, content, hash string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]string{"content": content, "hash": hash})
	if err != nil {
		t.Fatal(err)
	}
	return sendFile(t, http.MethodPut, name, rel, string(body))
}

func wantFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("read %s: %s", path, err)
	} else if string(got) != want {
		t.Errorf("%s = %q, want %q", path, got, want)
	}
}

func decodeFile(t *testing.T, rec *httptest.ResponseRecorder) (res struct {
	Content  string
	Hash     string
	Editable bool
}) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode %q: %s", rec.Body.String(), err)
	}
	return res
}

func TestFilesSave(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	path := filepath.Join(workbench, "src", "run.sh")
	writeFile(t, path, "one\n")
	if err := os.Chmod(path, 0755); err != nil {
		t.Fatal(err)
	}

	read := decodeFile(t, getFiles(t, "/api/files/"+name+"?path=src/run.sh"))
	if !read.Editable || read.Hash == "" {
		t.Fatalf("read = %+v, want editable with a hash", read)
	}
	rec := saveFileReq(t, name, "src/run.sh", "two\n", read.Hash)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (body %q)", rec.Code, rec.Body.String())
	}
	wantFile(t, path, "two\n")
	if info, _ := os.Stat(path); info.Mode().Perm() != 0755 {
		t.Errorf("mode = %v, want it kept", info.Mode().Perm())
	}

	// The hash read first is now stale: nothing is written, and the current
	// hash in the answer allows an explicit overwrite.
	rec = saveFileReq(t, name, "src/run.sh", "three\n", read.Hash)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale status = %d, want 409", rec.Code)
	}
	wantFile(t, path, "two\n")
	if rec = saveFileReq(t, name, "src/run.sh", "three\n", decodeFile(t, rec).Hash); rec.Code != http.StatusOK {
		t.Fatalf("overwrite status = %d", rec.Code)
	}
	wantFile(t, path, "three\n")
}

func TestFilesSaveRefusals(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	writeFile(t, filepath.Join(workbench, "a.txt"), "a")
	writeFile(t, filepath.Join(workbench, "logo.png"), "\x89PNG\x00")
	writeFile(t, filepath.Join(workbench, "latin1.txt"), strings.Repeat("x", binarySniffLen)+"\xe8")

	if decodeFile(t, getFiles(t, "/api/files/"+name+"?path=latin1.txt")).Editable {
		t.Error("a file that is not UTF-8 must not be editable")
	}
	for rel, want := range map[string]int{
		"":           http.StatusBadRequest,
		"src":        http.StatusBadRequest,
		"logo.png":   http.StatusBadRequest,
		"latin1.txt": http.StatusBadRequest,
		"new.txt":    http.StatusNotFound,
	} {
		if rec := saveFileReq(t, name, rel, "x", ""); rec.Code != want {
			t.Errorf("PUT %q status = %d, want %d", rel, rec.Code, want)
		}
	}
	if rec := saveFileReq(t, name, "a.txt", strings.Repeat("x", maxViewableFileSize+1), contentHash([]byte("a"))); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversize status = %d, want 413", rec.Code)
	}
	if rec := sendFile(t, http.MethodPut, name, "a.txt", "{}"); rec.Code != http.StatusBadRequest {
		t.Errorf("missing content status = %d, want 400", rec.Code)
	}
	wantFile(t, filepath.Join(workbench, "a.txt"), "a")
	if _, err := os.Stat(filepath.Join(workbench, "new.txt")); !os.IsNotExist(err) {
		t.Error("PUT created a file")
	}
}

func TestFilesManagedFilesAreProtected(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	managed := []string{".env", ".env.production", ".mcp.json", "CLAUDE.md", ".git/config", "node_modules/x/index.js"}
	for _, rel := range managed {
		writeFile(t, filepath.Join(workbench, filepath.FromSlash(rel)), "keep")
	}
	if err := os.Symlink(".env", filepath.Join(workbench, "alias.txt")); err != nil {
		t.Skipf("symlinks unavailable: %s", err)
	}
	hash := contentHash([]byte("keep"))
	for _, rel := range append(managed, "./.env", "alias.txt") {
		if rec := saveFileReq(t, name, rel, "x", hash); rec.Code != http.StatusForbidden {
			t.Errorf("PUT %s status = %d, want 403", rel, rec.Code)
		}
	}
	for _, rel := range append(managed, "./.env") {
		if rec := sendFile(t, http.MethodDelete, name, rel, ""); rec.Code != http.StatusForbidden {
			t.Errorf("DELETE %s status = %d, want 403", rel, rec.Code)
		}
	}
	for _, rel := range managed {
		wantFile(t, filepath.Join(workbench, filepath.FromSlash(rel)), "keep")
	}
	if decodeFile(t, getFiles(t, "/api/files/"+name+"?path=.env")).Editable {
		t.Error(".env must not be editable")
	}
}

func TestFilesAgentsKeepsManagedBlock(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	path := filepath.Join(workbench, "AGENTS.md")
	writeFile(t, path, managedAppAgentsContent())

	rec := saveFileReq(t, name, "AGENTS.md", "my notes\n", contentHash([]byte(managedAppAgentsContent())))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (body %q)", rec.Code, rec.Body.String())
	}
	saved := decodeFile(t, rec)
	if !strings.Contains(saved.Content, trustantAgentsBegin) || !strings.Contains(saved.Content, "my notes") {
		t.Error("AGENTS.md must keep both the managed block and the notes")
	}
	wantFile(t, path, saved.Content)
	if rec := sendFile(t, http.MethodDelete, name, "AGENTS.md", ""); rec.Code != http.StatusForbidden {
		t.Errorf("DELETE AGENTS.md status = %d, want 403", rec.Code)
	}
}

// Text written above the managed block must not be lost (PR #308 review).
func TestFilesAgentsKeepsTextAroundManagedBlock(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	path := filepath.Join(workbench, "AGENTS.md")
	block := managedAppAgentsContent()
	notes := "\n## App-local notes\n\n"
	for sent, want := range map[string]string{
		"above\n\n" + block:                                       block + notes + "above\n",
		"above\n\n" + block + notes + "below\n":                   block + notes + "above\n\nbelow\n",
		"above\n" + block + "below\n":                             block + notes + "above\n\nbelow\n",
		"## App-local notes\n\nabove\n" + block + notes + "below": block + notes + "above\n\nbelow\n",
		block + notes + "below\n":                                 block + notes + "below\n",
	} {
		writeFile(t, path, block)
		rec := saveFileReq(t, name, "AGENTS.md", sent, contentHash([]byte(block)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d (body %q)", rec.Code, rec.Body.String())
		}
		wantFile(t, path, want)
		if again := mergeManagedAppAgents(want); again != want {
			t.Errorf("a second merge changed the file: %q", again)
		}
	}
}

func TestFilesDelete(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	writeFile(t, filepath.Join(workbench, "src", "a.ts"), "a")
	writeFile(t, filepath.Join(workbench, "src", "b.ts"), "b")
	if err := os.Symlink("b.ts", filepath.Join(workbench, "src", "link.ts")); err != nil {
		t.Skipf("symlinks unavailable: %s", err)
	}

	for rel, want := range map[string]int{
		"src/a.ts":    http.StatusOK,
		"src/link.ts": http.StatusOK,
		"src/nope.ts": http.StatusNotFound,
		".":           http.StatusBadRequest,
		"":            http.StatusBadRequest,
	} {
		if rec := sendFile(t, http.MethodDelete, name, rel, ""); rec.Code != want {
			t.Errorf("DELETE %q status = %d, want %d (%s)", rel, rec.Code, want, rec.Body.String())
		}
	}
	p := listPaths(t, name)
	if p["src/a.ts"] || p["src/link.ts"] || !p["src/b.ts"] {
		t.Errorf("after deletes: %v, want only src/b.ts; a link's target must survive", p)
	}
}

func TestFilesWritesStayInsideWorkbench(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	outside := filepath.Join(filepath.Dir(workbench), "outside")
	writeFile(t, filepath.Join(outside, "secret.txt"), "keep")
	if err := os.Symlink(outside, filepath.Join(workbench, "escape")); err != nil {
		t.Skipf("symlinks unavailable: %s", err)
	}
	hash := contentHash([]byte("keep"))
	for _, rel := range []string{"../outside/secret.txt", "src/../../outside/secret.txt", "escape/secret.txt", filepath.Join(outside, "secret.txt")} {
		if rec := saveFileReq(t, name, rel, "x", hash); rec.Code != http.StatusBadRequest {
			t.Errorf("PUT %s status = %d, want 400", rel, rec.Code)
		}
		if rec := sendFile(t, http.MethodDelete, name, rel, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("DELETE %s status = %d, want 400", rel, rec.Code)
		}
	}
	wantFile(t, filepath.Join(outside, "secret.txt"), "keep")
}

func TestFilesMissingFileReturns404(t *testing.T) {
	name, _ := newFilesWorkbench(t)

	rec := getFiles(t, "/api/files/"+name+"?path=src/nope.tsx")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body %q)", rec.Code, rec.Body.String())
	}
}

func TestFilesRejectsDirectoryRead(t *testing.T) {
	name, _ := newFilesWorkbench(t)

	rec := getFiles(t, "/api/files/"+name+"?path=src")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for a directory (body %q)", rec.Code, rec.Body.String())
	}
}

func TestFilesDeleteFolder(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	outside := filepath.Join(t.TempDir(), "keep.txt")
	writeFile(t, outside, "keep")
	writeFile(t, filepath.Join(workbench, "src", "deep", "a.ts"), "a")
	writeFile(t, filepath.Join(workbench, "lib", "b.ts"), "b")
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(workbench, "src", "out")); err != nil {
		t.Skipf("symlinks unavailable: %s", err)
	}
	if err := os.Symlink(".", filepath.Join(workbench, "self")); err != nil {
		t.Fatal(err)
	}

	if rec := deleteFolder(t, name, "src"); rec.Code != http.StatusOK {
		t.Fatalf("DELETE src status = %d (%s)", rec.Code, rec.Body.String())
	}
	if _, err := os.Lstat(filepath.Join(workbench, "src")); !os.IsNotExist(err) {
		t.Error("src was not deleted")
	}
	wantFile(t, outside, "keep") // links are not followed
	wantFile(t, filepath.Join(workbench, "lib", "b.ts"), "b")

	for _, dir := range []string{".git", ".trustant", "node_modules", ".agents", ".acp-data"} {
		writeFile(t, filepath.Join(workbench, dir, "x"), "keep")
		for _, rel := range []string{dir, "./" + dir + "/", "self/" + dir} {
			if rec := deleteFolder(t, name, rel); rec.Code != http.StatusForbidden {
				t.Errorf("DELETE %s status = %d, want 403", rel, rec.Code)
			}
		}
		wantFile(t, filepath.Join(workbench, dir, "x"), "keep")
	}
	for _, rel := range []string{"./", "lib/..", "../" + name} {
		if rec := deleteFolder(t, name, rel); rec.Code != http.StatusBadRequest {
			t.Errorf("DELETE %q status = %d, want 400", rel, rec.Code)
		}
	}
	wantFile(t, filepath.Join(workbench, "lib", "b.ts"), "b")
}

// A file can be replaced by a folder after the viewer listed it: deleting it must
// not take the folder, which the user was never asked about (issue #375).
func TestFilesDeleteKeepsFolderThatReplacedFile(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	writeFile(t, filepath.Join(workbench, "scratch", "new.txt"), "new")
	if err := os.Mkdir(filepath.Join(workbench, "empty"), 0755); err != nil {
		t.Fatal(err)
	}

	for _, rel := range []string{"scratch", "empty"} {
		if rec := sendFile(t, http.MethodDelete, name, rel, ""); rec.Code != http.StatusConflict {
			t.Errorf("DELETE %s status = %d, want 409 (%s)", rel, rec.Code, rec.Body.String())
		}
		if _, err := os.Stat(filepath.Join(workbench, rel)); err != nil {
			t.Errorf("%s was deleted: %s", rel, err)
		}
	}
	wantFile(t, filepath.Join(workbench, "scratch", "new.txt"), "new")

	if rec := deleteFolder(t, name, "scratch"); rec.Code != http.StatusOK {
		t.Errorf("DELETE scratch with dir=true status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if _, err := os.Lstat(filepath.Join(workbench, "scratch")); !os.IsNotExist(err) {
		t.Error("scratch was not deleted with dir=true")
	}
}

// The other way round: the user agreed to delete a folder, and a file took its place.
func TestFilesDeleteKeepsFileThatReplacedFolder(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	writeFile(t, filepath.Join(workbench, "scratch"), "new")

	if rec := deleteFolder(t, name, "scratch"); rec.Code != http.StatusConflict {
		t.Errorf("DELETE scratch with dir=true status = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}
	wantFile(t, filepath.Join(workbench, "scratch"), "new")
}

func TestFilesCreate(t *testing.T) {
	name, workbench := newFilesWorkbench(t)
	outside := t.TempDir()
	writeFile(t, filepath.Join(workbench, "a.txt"), "a")
	writeFile(t, filepath.Join(workbench, ".git", "config"), "x")
	for link, to := range map[string]string{"out": outside, "dangling.txt": filepath.Join(outside, "new.txt"), "repo": ".git"} {
		if err := os.Symlink(to, filepath.Join(workbench, link)); err != nil {
			t.Skipf("symlinks unavailable: %s", err)
		}
	}

	for rel, want := range map[string]int{
		"index.html":        http.StatusOK,
		"src/deep/new.ts":   http.StatusOK,
		"a.txt":             http.StatusConflict,
		"src":               http.StatusConflict,
		"dangling.txt":      http.StatusConflict,
		"":                  http.StatusBadRequest,
		".":                 http.StatusBadRequest,
		"folder/":           http.StatusBadRequest,
		"a\\b.txt":          http.StatusBadRequest,
		"a\nb.txt":          http.StatusBadRequest,
		"a.txt/b.txt":       http.StatusBadRequest,
		"../x.txt":          http.StatusBadRequest,
		"/x.txt":            http.StatusBadRequest,
		"out/x.txt":         http.StatusBadRequest,
		"out/deep/x.txt":    http.StatusBadRequest,
		".env":              http.StatusForbidden,
		".git/hooks/x":      http.StatusForbidden,
		"repo/hooks/x":      http.StatusForbidden,
		"node_modules/x.js": http.StatusForbidden,
	} {
		if rec := sendFile(t, http.MethodPost, name, rel, ""); rec.Code != want {
			t.Errorf("POST %q status = %d, want %d (%s)", rel, rec.Code, want, rec.Body.String())
		}
	}
	wantFile(t, filepath.Join(workbench, "index.html"), "")
	wantFile(t, filepath.Join(workbench, "src", "deep", "new.ts"), "")
	wantFile(t, filepath.Join(workbench, "a.txt"), "a")
	if left, _ := os.ReadDir(outside); len(left) != 0 {
		t.Errorf("POST wrote outside the workbench: %v", left)
	}
}
