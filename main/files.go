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
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxFileListEntries caps the walk so a runaway tree cannot wedge the UI.
const maxFileListEntries = 5000

// maxViewableFileSize is the largest file the viewer will return or save. The
// viewer is for source files, not assets.
const maxViewableFileSize = 1 << 20 // 1 MB

// maxFileSaveBody bounds the JSON body of a save: escaping can make the content
// up to six times larger.
const maxFileSaveBody = 6*maxViewableFileSize + 4096

// binarySniffLen is how much of a file is inspected for NUL bytes before
// deciding it is binary.
const binarySniffLen = 8192

// skippedDirs are listed but never descended into: build output, dependencies,
// and the git database itself would swamp the listing with irrelevant entries.
// Dot-prefixed ones (.git, .venv, .next) are hidden anyway by the dotfile rule.
var skippedDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"dist":         true,
	"build":        true,
	".venv":        true,
	"__pycache__":  true,
	".next":        true,
}

// allowedDotEntries are the dot-prefixed entries worth showing; every other
// dotfile is hidden to keep the tree readable.
var allowedDotEntries = map[string]bool{
	".env":            true,
	".env.production": true,
	".agents":         true,
	".claude":         true,
}

// errInvalidPath is returned for any path that does not resolve to a location
// inside the requested workbench. The message is deliberately uniform so the
// response cannot be used to probe what exists outside the workbench.
var errInvalidPath = errors.New("Invalid path")

// FileEntry is one node of the workbench tree.
type FileEntry struct {
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size"`
	// Deletable is set only by /api/files, on the files and folders DELETE accepts.
	Deletable bool `json:"deletable,omitempty"`
}

// handleFiles handles /api/files/<name>.
//
// GET returns the workbench file tree or, with ?path=<relpath>, one file. With
// ?path=, POST creates an empty file, PUT overwrites an existing one and DELETE
// deletes a file or, with &dir=true, a folder. The files Trustant manages are
// refused.
func handleFiles(w http.ResponseWriter, r *http.Request) {

	switch r.Method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete:
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// The tree and contents change under the viewer (agent edits, git mv, rm);
	// a cached response would show deleted or moved files (issue #22).
	w.Header().Set("Cache-Control", "no-store")

	name := strings.TrimPrefix(r.URL.Path, "/api/files/")
	if name == "" || !namePattern.MatchString(name) {
		http.Error(w, "Invalid name", http.StatusBadRequest)
		return
	}

	workbenchPath := filepath.Join(WorkbenchDir, name)
	info, err := os.Stat(workbenchPath)
	if err != nil || !info.IsDir() {
		http.Error(w, "Workbench not found", http.StatusNotFound)
		return
	}

	rel := r.URL.Query().Get("path")
	switch {
	case r.Method == http.MethodPost:
		createFile(w, workbenchPath, rel)
	case r.Method == http.MethodPut:
		saveFile(w, r, workbenchPath, rel)
	case r.Method == http.MethodDelete:
		deletePath(w, workbenchPath, rel, r.URL.Query().Get("dir") == "true")
	case rel != "":
		serveFileContent(w, workbenchPath, rel)
	default:
		serveFileList(w, workbenchPath)
	}
}

// serveFileList walks the workbench and returns a flat, sorted entry list.
func serveFileList(w http.ResponseWriter, workbenchPath string) {
	entries := []FileEntry{}
	truncated := false

	err := filepath.WalkDir(workbenchPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// An unreadable subtree should not fail the whole listing.
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}

		if path == workbenchPath {
			return nil
		}

		base := d.Name()
		if strings.HasPrefix(base, ".") && !allowedDotEntries[base] {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}

		if len(entries) >= maxFileListEntries {
			truncated = true
			return fs.SkipAll
		}

		rel, relErr := filepath.Rel(workbenchPath, path)
		if relErr != nil {
			return nil
		}

		entry := FileEntry{Path: filepath.ToSlash(rel), Dir: d.IsDir()}
		if !d.IsDir() {
			if fi, statErr := d.Info(); statErr == nil {
				entry.Size = fi.Size()
			}
		}
		entry.Deletable = !undeletablePath(entry.Path)
		entries = append(entries, entry)
		// Heavy directories are listed, as `ls` shows them, but never descended.
		if d.IsDir() && skippedDirs[base] {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	sort.Slice(entries, func(i, j int) bool {
		return treeLess(entries[i], entries[j])
	})

	writeJSON(w, map[string]interface{}{
		"files":     entries,
		"truncated": truncated,
	})
}

// treeLess orders entries as a tree is drawn: each directory is followed by its
// own contents, and within a directory subdirectories come before files, both
// lexicographically. The viewer renders the list in this order.
func treeLess(x, y FileEntry) bool {
	a, b := strings.Split(x.Path, "/"), strings.Split(y.Path, "/")
	for k := 0; k < len(a) && k < len(b); k++ {
		if a[k] == b[k] {
			continue
		}
		// A segment that is not the last one is a directory.
		aDir := k < len(a)-1 || x.Dir
		bDir := k < len(b)-1 || y.Dir
		if aDir != bDir {
			return aDir
		}
		return a[k] < b[k]
	}
	return len(a) < len(b) // a directory before its contents
}

// serveFileContent returns a single file's content after verifying the resolved
// target really is inside the workbench.
func serveFileContent(w http.ResponseWriter, workbenchPath, rel string) {
	target, err := resolveWorkbenchPath(workbenchPath, rel)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	info, err := os.Stat(target)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "File not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if info.IsDir() {
		http.Error(w, "Not a file", http.StatusBadRequest)
		return
	}
	if info.Size() > maxViewableFileSize {
		http.Error(w, "File too large to view (limit 1 MB)", http.StatusRequestEntityTooLarge)
		return
	}

	content, err := os.ReadFile(target)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	cleanRel := filepath.ToSlash(filepath.Clean(rel))
	if isBinary(content) {
		writeJSON(w, map[string]interface{}{
			"path":    cleanRel,
			"content": "",
			"size":    len(content),
			"binary":  true,
		})
		return
	}

	writeJSON(w, map[string]interface{}{
		"path":    cleanRel,
		"content": string(content),
		"size":    len(content),
		"binary":  false,
		"hash":    contentHash(content),
		// Invalid UTF-8 reaches the browser altered: saving it would corrupt it.
		"editable": utf8.Valid(content) && !readOnlyFile(workbenchPath, rel, target),
	})
}

// contentHash identifies a version of a file, so that a save can tell whether
// the file changed since it was read.
func contentHash(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// readOnlyFile reports whether a file is managed by Trustant, by the path asked
// for or by the one it resolves to (a link to .env is as read-only as .env).
// The list is the one of the MCP file tools.
func readOnlyFile(workbenchPath, rel, resolved string) bool {
	if mcpReadOnly(rel) {
		return true
	}
	root, err := filepath.EvalSymlinks(workbenchPath)
	return err != nil || mcpReadOnly(relSlash(root, resolved))
}

// undeletablePath adds to the managed paths the two files that hold a managed
// block, the assistant's session data, and .agents, which .claude links to.
// Everything managed is at the root of the app, so no other folder contains any.
func undeletablePath(rel string) bool {
	clean := filepath.ToSlash(filepath.Clean(rel))
	switch clean {
	case ".", "AGENTS.md", ".gitignore", ".agents", ".acp-data":
		return true
	}
	return mcpReadOnly(clean)
}

// createFile creates an empty file, and the folders of its path that are
// missing. It never replaces anything: an existing path is a 409.
func createFile(w http.ResponseWriter, workbenchPath, rel string) {
	if rel == "" || strings.HasSuffix(rel, "/") || strings.ContainsRune(rel, '\\') || strings.ContainsFunc(rel, unicode.IsControl) {
		writeJSONError(w, http.StatusBadRequest, "Invalid file name")
		return
	}
	target, err := resolveWritablePath(workbenchPath, rel)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if mcpReadOnly(rel) || managedLocation(workbenchPath, target) {
		writeJSONError(w, http.StatusForbidden, "This path is managed by Trustant")
		return
	}
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// O_EXCL also refuses a dangling symlink instead of writing through it.
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if os.IsExist(err) {
		writeJSONError(w, http.StatusConflict, "A file or folder with this name already exists")
		return
	}
	if err == nil {
		err = f.Close()
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"path": filepath.ToSlash(filepath.Clean(rel))})
}

// managedLocation reports whether target, which may not exist yet, really lies
// in a managed folder: a folder of its path can be a link to one.
func managedLocation(workbenchPath, target string) bool {
	root, err := filepath.EvalSymlinks(workbenchPath)
	if err != nil {
		return true
	}
	dir, rest := filepath.Dir(target), filepath.Base(target)
	for {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return mcpReadOnly(relSlash(root, filepath.Join(real, rest)))
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return true
		}
		dir, rest = parent, filepath.Join(filepath.Base(dir), rest)
	}
}

// saveFile overwrites an existing text file with {"content", "hash"}, where hash
// is the one its content was read with. The assistant edits the same files: when
// the hash is no longer current the answer is 409 with the current one, and
// sending that back overwrites the other change knowingly.
func saveFile(w http.ResponseWriter, r *http.Request, workbenchPath, rel string) {
	if rel == "" {
		writeJSONError(w, http.StatusBadRequest, errInvalidPath.Error())
		return
	}
	target, err := resolveWorkbenchPath(workbenchPath, rel)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if readOnlyFile(workbenchPath, rel, target) {
		writeJSONError(w, http.StatusForbidden, "This file is managed by Trustant and cannot be edited")
		return
	}

	var req struct {
		Content *string `json:"content"`
		Hash    string  `json:"hash"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxFileSaveBody)).Decode(&req); err != nil || req.Content == nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	content := *req.Content

	info, err := os.Stat(target)
	if os.IsNotExist(err) {
		writeJSONError(w, http.StatusNotFound, "The file no longer exists")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !info.Mode().IsRegular() {
		writeJSONError(w, http.StatusBadRequest, "Not a file")
		return
	}
	if info.Size() > maxViewableFileSize || len(content) > maxViewableFileSize {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "File too large to edit (limit 1 MB)")
		return
	}
	current, err := os.ReadFile(target)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if isBinary(current) || !utf8.Valid(current) {
		writeJSONError(w, http.StatusBadRequest, "Not a text file")
		return
	}
	if hash := contentHash(current); hash != req.Hash {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]string{"error": "The file changed on disk since it was opened", "hash": hash})
		return
	}

	if root, err := filepath.EvalSymlinks(workbenchPath); err == nil {
		switch relSlash(root, target) {
		case "AGENTS.md":
			content = mergeManagedAppAgents(content)
		case ".gitignore":
			content = mergeManagedGitignore(content)
		}
	}
	if err := os.WriteFile(target, []byte(content), info.Mode().Perm()); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]interface{}{"content": content, "hash": contentHash([]byte(content))})
}

// deletePath deletes a file, or a folder with everything in it. The last path
// element is not resolved and links inside a folder are not followed, so a
// symlink is removed itself and its target is left alone.
//
// folder says what the caller listed. When a folder took the place of a file since,
// or a file that of a folder, nothing is deleted: the user never agreed to lose
// what is there now (issue #375).
func deletePath(w http.ResponseWriter, workbenchPath, rel string, folder bool) {
	if rel == "" {
		writeJSONError(w, http.StatusBadRequest, errInvalidPath.Error())
		return
	}
	if _, err := resolveWorkbenchPath(workbenchPath, rel); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == "." { // the whole app
		writeJSONError(w, http.StatusBadRequest, errInvalidPath.Error())
		return
	}
	dir, err := resolveWorkbenchPath(workbenchPath, filepath.Dir(clean))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	target := filepath.Join(dir, filepath.Base(clean))
	root, err := filepath.EvalSymlinks(workbenchPath)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, errInvalidPath.Error())
		return
	}
	if undeletablePath(clean) || undeletablePath(relSlash(root, target)) {
		writeJSONError(w, http.StatusForbidden, "This is managed by Trustant and cannot be deleted")
		return
	}

	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		writeJSONError(w, http.StatusNotFound, "It no longer exists")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if info.IsDir() != folder {
		message := "It is now a folder"
		if folder {
			message = "It is no longer a folder"
		}
		writeJSONError(w, http.StatusConflict, message)
		return
	}
	// Remove, unlike RemoveAll, fails on a folder that is not empty: one that
	// takes the place of the file from here on keeps its content too.
	remove := os.Remove
	if folder {
		remove = os.RemoveAll
	}
	if err := remove(target); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// resolveWorkbenchPath validates that rel stays inside workbenchPath.
//
// Both lexical traversal and symlink escape are rejected: a generated symlink
// pointing at ~/.ssh or the host .env must not be readable through the viewer,
// so the resolved target is compared against the resolved root.
func resolveWorkbenchPath(workbenchPath, rel string) (string, error) {
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) {
		return "", errInvalidPath
	}
	// Windows-style volume names would defeat the containment check below.
	if filepath.VolumeName(rel) != "" {
		return "", errInvalidPath
	}
	for _, part := range strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return "", errInvalidPath
		}
	}

	target := filepath.Join(workbenchPath, filepath.FromSlash(rel))

	root, err := filepath.EvalSymlinks(workbenchPath)
	if err != nil {
		return "", errInvalidPath
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		if os.IsNotExist(err) {
			// Report a missing file as such rather than as a traversal attempt,
			// but only once we know the path is lexically contained. Join against
			// the resolved root: comparing the unresolved target against it fails
			// whenever the workbench itself sits under a symlink (macOS /var).
			if missing := filepath.Join(root, filepath.FromSlash(rel)); withinRoot(root, missing) {
				return missing, nil
			}
		}
		return "", errInvalidPath
	}
	if !withinRoot(root, resolved) {
		return "", errInvalidPath
	}
	return resolved, nil
}

// withinRoot reports whether path is root itself or lives beneath it.
func withinRoot(root, path string) bool {
	if path == root {
		return true
	}
	return strings.HasPrefix(path, root+string(os.PathSeparator))
}

// isBinary reports whether content looks like a binary file, so the viewer can
// refuse it instead of dumping bytes into the browser.
func isBinary(content []byte) bool {
	head := content
	if len(head) > binarySniffLen {
		head = head[:binarySniffLen]
	}
	for _, b := range head {
		if b == 0 {
			return true
		}
	}
	// Truncating a multi-byte rune at the sniff boundary would look invalid, so
	// only full content is checked for UTF-8 validity.
	if len(content) <= binarySniffLen && !utf8.Valid(content) {
		return true
	}
	return false
}

func writeJSON(w http.ResponseWriter, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(payload)
}
