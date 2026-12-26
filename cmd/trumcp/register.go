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
	"io"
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
	if o.claude || o.desktop || o.code {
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

// registerAs registers (-c -d -x) and deregisters (-C -D -X) in each agent.
func registerAs(o options, exe string) error {
	args := []string{}
	if o.port != defaultPort {
		args = append(args, "--port", strconv.Itoa(o.port))
	}
	var errs []error
	for _, a := range []struct {
		add, remove bool
		fn          func(bool, string, []string) error
	}{
		{o.claude, o.unClaude, claudeCode},
		{o.desktop, o.unDesktop, desktop},
		{o.code, o.unCode, codex},
	} {
		if a.add {
			errs = append(errs, a.fn(false, exe, args))
		}
		if a.remove {
			errs = append(errs, a.fn(true, "", nil))
		}
	}
	return errors.Join(errs...)
}

// needConfig is the rule of issue #320: trumcp registers only in an agent
// whose config file already exists, so it never creates one.
func needConfig(agent, path string) error {
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("%s: %s not found, not registered (start %s once first)", agent, path, agent)
	}
	return nil
}

// claudeCodeConfig is where Claude Code keeps its user-scope MCP servers.
func claudeCodeConfig() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, ".claude.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude.json")
}

// jsonServers reads the mcpServers object of a JSON config ({} when absent).
func jsonServers(path string) (map[string]json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return cfg.Servers, nil
}

// entry is what an agent runs for one MCP server.
type entry struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
	URL     string   `json:"url"`
}

func jsonEntry(raw json.RawMessage) entry {
	var e entry
	json.Unmarshal(raw, &e)
	return e
}

// cloud tells a cloud Trustant registered as serverName from ours (issue
// #369): it has a url, or runs a bridge to one (npx mcp-remote <url>).
func (e entry) cloud() bool {
	if e.URL != "" {
		return true
	}
	for _, a := range e.Args {
		if strings.HasPrefix(a, "http://") || strings.HasPrefix(a, "https://") {
			return true
		}
	}
	return false
}

func (e entry) String() string {
	if e.URL != "" {
		return e.URL
	}
	return strings.Join(append([]string{e.Command}, e.Args...), " ")
}

// replaced says that registering overwrote a different serverName entry.
func replaced(agent string, old entry, exe string, args []string) {
	switch {
	case old.cloud():
		done("%s: %s replaced (was the cloud version: %s)", agent, serverName, old)
	case old.String() != (entry{Command: exe, Args: args}).String():
		done("%s: %s replaced (was: %s)", agent, serverName, old)
	}
}

// kept says that deregistering left a cloud serverName entry alone.
func kept(agent string, e entry) {
	done("%s: %s is the cloud version (%s), kept", agent, serverName, e)
}

// staleNames are the entries removed besides serverName: the legacy names
// always, the cloud ones only when registering.
func staleNames(clean bool) []string {
	if clean {
		return legacyNames
	}
	return append(append([]string{}, legacyNames...), cloudNames...)
}

func claudeCode(clean bool, exe string, args []string) error {
	// On PATH or in ~/.local/bin (issue #279).
	bin, err := claudeBin()
	if err != nil {
		if clean {
			warn("Claude Code: %v, skipped", err)
			return nil
		}
		return fmt.Errorf("Claude Code: %w", err)
	}
	path := claudeCodeConfig()
	if !clean {
		if err := needConfig("Claude Code", path); err != nil {
			return err
		}
	}
	// Legacy entries are removed whatever they run (see legacyNames), and the
	// cloud one too when registering (see cloudNames).
	var old entry
	had := false
	if servers, err := jsonServers(path); err == nil {
		for _, name := range staleNames(clean) {
			if _, ok := servers[name]; ok {
				if exec.Command(bin, "mcp", "remove", "--scope", "user", name).Run() == nil {
					done("Claude Code: %s removed", name)
				}
			}
		}
		if raw, ok := servers[serverName]; ok {
			old, had = jsonEntry(raw), true
		}
	}
	if clean && had && old.cloud() {
		kept("Claude Code", old)
		return nil
	}
	out, err := exec.Command(bin, "mcp", "remove", "--scope", "user", serverName).CombinedOutput()
	if clean {
		if err != nil {
			warn("Claude Code: %s", strings.TrimSpace(string(out)))
		} else {
			done("Claude Code: %s removed (%s mcp, user scope)", serverName, bin)
		}
		return nil
	}
	cmd := append([]string{"mcp", "add", "--scope", "user", serverName, "--", exe}, args...)
	if out, err := exec.Command(bin, cmd...).CombinedOutput(); err != nil {
		return fmt.Errorf("Claude Code: claude mcp add failed: %s", strings.TrimSpace(string(out)))
	}
	if had {
		replaced("Claude Code", old, exe, args)
	}
	done("Claude Code: %s -> %s (%s mcp, user scope)", serverName, strings.Join(append([]string{exe}, args...), " "), bin)
	return nil
}

func desktop(clean bool, exe string, args []string) error {
	path := desktopConfig()
	old, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if clean {
			return nil
		}
		return needConfig("Claude Desktop", path)
	}
	if err != nil {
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
	for _, name := range staleNames(clean) {
		if _, ok := servers[name]; ok {
			delete(servers, name)
			legacy = true
			if !clean {
				done("Claude Desktop: %s removed", name)
			}
		}
	}
	raw, had := servers[serverName]
	prev := jsonEntry(raw)
	ours := had && !prev.cloud() // what deregistering removes
	if clean {
		if had && !ours {
			kept("Claude Desktop", prev)
		}
		if !ours && !legacy {
			return nil
		}
		if ours {
			delete(servers, serverName)
		}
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
	switch {
	case !clean:
		if had {
			replaced("Claude Desktop", prev, exe, args)
		}
		done("Claude Desktop: %s -> %s (%s)", serverName, strings.Join(append([]string{exe}, args...), " "), path)
	case ours:
		done("Claude Desktop: %s removed (%s)", serverName, path)
	default:
		done("Claude Desktop: legacy entries removed (%s)", path)
	}
	return nil
}

// listRegistrations prints, for each agent, where trumcp is registered (-l).
func listRegistrations(w io.Writer) {
	show := func(agent, path string, find func() (entry, bool, error)) {
		if _, err := os.Stat(path); err != nil {
			fmt.Fprintf(w, "%-15s no config (%s)\n", agent, path)
			return
		}
		e, ok, err := find()
		switch {
		case err != nil:
			fmt.Fprintf(w, "%-15s %s: %v\n", agent, path, err)
		case !ok:
			fmt.Fprintf(w, "%-15s not registered (%s)\n", agent, path)
		case e.cloud(): // the name is taken by a cloud Trustant, not by trumcp
			fmt.Fprintf(w, "%-15s not registered: %s is the cloud version, %s (%s)\n", agent, serverName, e, path)
		default:
			fmt.Fprintf(w, "%-15s %s -> %s (%s)\n", agent, serverName, e, path)
		}
	}
	fromJSON := func(path string) func() (entry, bool, error) {
		return func() (entry, bool, error) {
			servers, err := jsonServers(path)
			if err != nil {
				return entry{}, false, err
			}
			raw, ok := servers[serverName]
			return jsonEntry(raw), ok, nil
		}
	}
	show("Claude Code", claudeCodeConfig(), fromJSON(claudeCodeConfig()))
	show("Claude Desktop", desktopConfig(), fromJSON(desktopConfig()))
	show("Codex", codexConfig(), func() (entry, bool, error) {
		data, err := os.ReadFile(codexConfig())
		if err != nil {
			return entry{}, false, err
		}
		e, ok := codexEntry(string(data))
		return e, ok, nil
	})
}

// codexEntry reads the [mcp_servers.<serverName>] table.
func codexEntry(text string) (entry, bool) {
	var e entry
	in, found := false, false
	for _, line := range strings.Split(text, "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "[") {
			in = s == "[mcp_servers."+serverName+"]"
			found = found || in
			continue
		}
		if !in {
			continue
		}
		k, v, ok := strings.Cut(s, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "command":
			json.Unmarshal([]byte(strings.TrimSpace(v)), &e.Command)
		case "args":
			json.Unmarshal([]byte(strings.TrimSpace(v)), &e.Args)
		case "url":
			json.Unmarshal([]byte(strings.TrimSpace(v)), &e.URL)
		}
	}
	return e, found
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
	if os.IsNotExist(err) {
		if clean {
			return nil
		}
		return needConfig("Codex", path)
	}
	if err != nil {
		return fmt.Errorf("Codex: %w", err)
	}
	prev, had := codexEntry(string(old))
	names := staleNames(clean)
	ours := !clean || !had || !prev.cloud() // false: a cloud entry deregistering keeps
	if ours {
		names = append(names, serverName)
	} else {
		kept("Codex", prev)
	}
	text := codexStrip(string(old), names...)
	if clean {
		if text == string(old) {
			return nil
		}
	} else {
		if had {
			replaced("Codex", prev, exe, args)
		}
		if strings.TrimSpace(text) != "" {
			text += "\n"
		}
		text += codexBlock(exe, args)
		for _, name := range cloudNames {
			if strings.Contains(string(old), "[mcp_servers."+name+"]") {
				done("Codex: %s removed", name)
			}
		}
	}
	if err := backup(path, old); err != nil {
		return fmt.Errorf("Codex: %w", err)
	}
	if err := writeAtomic(path, []byte(text), 0600); err != nil {
		return fmt.Errorf("Codex: %w", err)
	}
	switch {
	case !clean:
		done("Codex: %s -> %s (%s)", serverName, strings.Join(append([]string{exe}, args...), " "), path)
	case ours:
		done("Codex: %s removed (%s)", serverName, path)
	default:
		done("Codex: legacy entries removed (%s)", path)
	}
	return nil
}

func codexBlock(exe string, args []string) string {
	// A JSON string or array of strings is valid TOML too.
	command, _ := json.Marshal(exe)
	list, _ := json.Marshal(args)
	return fmt.Sprintf("%s\n[mcp_servers.%s]\ncommand = %s\nargs = %s\n%s\n", codexBegin, serverName, command, list, codexEnd)
}

// codexStrip drops the managed block (whatever table it holds) and any other
// [mcp_servers.<name>] table of the given names.
func codexStrip(text string, names ...string) string {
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
			table = false
			for _, name := range names {
				prefix := "[mcp_servers." + name
				table = table || strings.HasPrefix(s, prefix+"]") || strings.HasPrefix(s, prefix+".")
			}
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
