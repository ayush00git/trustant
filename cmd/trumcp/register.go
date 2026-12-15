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
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	codexBegin = "# >>> trustant mcp >>>"
	codexEnd   = "# <<< trustant mcp <<<"
)

// quiet silences done: --up prints its own lines.
var quiet bool

func done(format string, a ...any) {
	if !quiet {
		fmt.Printf("✓ "+format+"\n", a...)
	}
}
func warn(format string, a ...any) { fmt.Fprintf(os.Stderr, "⚠ "+format+"\n", a...) }

func register(o options) error {
	exe := ""
	if !o.clean {
		var err error
		if exe, err = os.Executable(); err != nil {
			return err
		}
		if exe, err = filepath.Abs(exe); err != nil {
			return err
		}
		if isGoRun(exe) {
			return errors.New("cannot register a `go run` binary, its path is temporary: build trumcp first (./start.sh does)")
		}
	}
	return registerAs(o, exe)
}

func isGoRun(exe string) bool {
	return strings.Contains(filepath.ToSlash(exe), "/go-build")
}

func registerAs(o options, exe string) error {
	picked := o.claude || o.desktop || o.code
	all := o.all || (o.clean && !picked)
	args := []string{}
	if o.port != defaultPort {
		args = append(args, "--port", strconv.Itoa(o.port))
	}
	var errs []error
	if o.claude || all {
		if _, err := exec.LookPath("claude"); err != nil {
			if o.claude {
				errs = append(errs, errors.New("Claude Code: the claude command is not on PATH"))
			} else {
				warn("Claude Code: the claude command is not on PATH, skipped")
			}
		} else {
			errs = append(errs, claudeCode(o.clean, exe, args))
		}
	}
	if o.desktop || all {
		errs = append(errs, desktop(o.clean, exe, args))
	}
	if o.code || all {
		errs = append(errs, codex(o.clean, exe, args))
	}
	return errors.Join(errs...)
}

func claudeCode(clean bool, exe string, args []string) error {
	// A legacy entry is removed only when it runs trumcp (see legacyName).
	if out, err := exec.Command("claude", "mcp", "get", legacyName).CombinedOutput(); err == nil && isTrumcp(string(out)) {
		if exec.Command("claude", "mcp", "remove", "--scope", "user", legacyName).Run() == nil {
			done("Claude Code: legacy %s removed", legacyName)
		}
	}
	out, err := exec.Command("claude", "mcp", "remove", "--scope", "user", serverName).CombinedOutput()
	if clean {
		if err != nil {
			warn("Claude Code: %s", strings.TrimSpace(string(out)))
		} else {
			done("Claude Code: %s removed", serverName)
		}
		return nil
	}
	cmd := append([]string{"mcp", "add", "--scope", "user", serverName, "--", exe}, args...)
	if out, err := exec.Command("claude", cmd...).CombinedOutput(); err != nil {
		return fmt.Errorf("Claude Code: claude mcp add failed: %s", strings.TrimSpace(string(out)))
	}
	done("Claude Code: %s -> %s", serverName, strings.Join(append([]string{exe}, args...), " "))
	return nil
}

func desktop(clean bool, exe string, args []string) error {
	path := desktopConfig()
	old, err := os.ReadFile(path)
	if os.IsNotExist(err) && clean {
		return nil
	}
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("Claude Desktop: %w", err)
	}
	// RawMessage keeps everything we do not touch exactly as it is.
	cfg, servers := map[string]json.RawMessage{}, map[string]json.RawMessage{}
	if strings.TrimSpace(string(old)) != "" {
		if err := json.Unmarshal(old, &cfg); err != nil {
			return fmt.Errorf("Claude Desktop: %s is not valid, left untouched: %w", path, err)
		}
		if raw, ok := cfg["mcpServers"]; ok {
			if err := json.Unmarshal(raw, &servers); err != nil {
				return fmt.Errorf("Claude Desktop: mcpServers in %s is not valid, left untouched: %w", path, err)
			}
		}
	}
	if cfg == nil || servers == nil {
		return fmt.Errorf("Claude Desktop: unexpected null in %s, left untouched", path)
	}
	legacy := false
	if raw, ok := servers[legacyName]; ok {
		var e struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(raw, &e) == nil && isTrumcp(filepath.Base(e.Command)) {
			delete(servers, legacyName)
			legacy = true
		}
	}
	if clean {
		if _, ok := servers[serverName]; !ok && !legacy {
			return nil
		}
		delete(servers, serverName)
	} else {
		servers[serverName], _ = json.Marshal(map[string]any{"command": exe, "args": args})
	}
	cfg["mcpServers"], _ = json.Marshal(servers)
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := backup(path, old); err != nil {
		return fmt.Errorf("Claude Desktop: %w", err)
	}
	if err := writeAtomic(path, append(data, '\n'), 0600); err != nil {
		return fmt.Errorf("Claude Desktop: %w", err)
	}
	if clean {
		done("Claude Desktop: %s removed (restart Claude Desktop)", serverName)
	} else {
		done("Claude Desktop: %s -> %s (restart Claude Desktop)", serverName, exe)
	}
	return nil
}

// isTrumcp tells whether a command (or `claude mcp get` output) runs trumcp.
func isTrumcp(s string) bool {
	return strings.Contains(strings.ToLower(s), "trumcp")
}

func backup(path string, old []byte) error {
	if len(old) == 0 {
		return nil
	}
	return writeAtomic(path+".bak", old, 0600)
}

func codex(clean bool, exe string, args []string) error {
	path := codexConfig()
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("Codex: %w", err)
	}
	text := codexStrip(string(old))
	if clean {
		if text == string(old) {
			return nil
		}
	} else {
		if strings.TrimSpace(text) != "" {
			text += "\n"
		}
		text += codexBlock(exe, args)
	}
	if err := backup(path, old); err != nil {
		return fmt.Errorf("Codex: %w", err)
	}
	if err := writeAtomic(path, []byte(text), 0600); err != nil {
		return fmt.Errorf("Codex: %w", err)
	}
	if clean {
		done("Codex: %s removed", serverName)
	} else {
		done("Codex: %s -> %s", serverName, exe)
	}
	return nil
}

func codexBlock(exe string, args []string) string {
	// A JSON string or array of strings is valid TOML too.
	command, _ := json.Marshal(exe)
	list, _ := json.Marshal(args)
	return fmt.Sprintf("%s\n[mcp_servers.%s]\ncommand = %s\nargs = %s\n%s\n", codexBegin, serverName, command, list, codexEnd)
}

// codexStrip drops the managed block (a legacy "trustant" one included) and any
// other [mcp_servers.trumcp] table.
func codexStrip(text string) string {
	lines := strings.Split(text, "\n")
	hasEnd := func(from int) bool {
		for _, l := range lines[from:] {
			if strings.TrimSpace(l) == codexEnd {
				return true
			}
		}
		return false
	}
	var out []string
	skip, table, changed := false, false, false
	for i, line := range lines {
		s := strings.TrimSpace(line)
		switch {
		case s == codexBegin:
			skip, changed = hasEnd(i), true // an unterminated block drops only its table
			continue
		case s == codexEnd:
			skip, table, changed = false, false, true
			continue
		case skip:
			continue
		}
		if strings.HasPrefix(s, "[") {
			prefix := "[mcp_servers." + serverName
			table = strings.HasPrefix(s, prefix+"]") || strings.HasPrefix(s, prefix+".")
		}
		if table {
			changed = true
			continue
		}
		out = append(out, line)
	}
	if !changed {
		return text
	}
	if t := strings.TrimRight(strings.Join(out, "\n"), "\n"); t != "" {
		return t + "\n"
	}
	return ""
}
