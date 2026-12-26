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
	"regexp"
	"slices"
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

// notice is a warning on stdout, printed under --up too: PowerShell 5.1 makes
// a redirected stderr line of start.ps1 a terminating error.
func notice(format string, a ...any) {
	end := "\n"
	if quiet {
		end = "\r\n" // --up: the terminal may be in raw mode
	}
	fmt.Printf("⚠ "+format+end, a...)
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

// accountNote: what a config file cannot tell (issue #371).
const accountNote = "A Trustant connector added in your claude.ai account is not in these files: if you have one, remove it in the claude.ai settings"

// registerAs registers (-c -d -x) and deregisters (-C -D -X) in each agent.
func registerAs(o options, exe string) error {
	args := []string{}
	if o.port != defaultPort {
		args = append(args, "--port", strconv.Itoa(o.port))
	}
	how := keepNone
	if o.local {
		how = keepCloud
	}
	var errs []error
	for _, a := range []struct {
		add, remove bool
		fn          func(mode, string, []string) error
	}{
		{o.claude, o.unClaude, claudeCode},
		{o.desktop, o.unDesktop, desktop},
		{o.code, o.unCode, codex},
	} {
		if a.add {
			errs = append(errs, a.fn(add, exe, args))
		}
		if a.remove {
			errs = append(errs, a.fn(how, "", nil))
		}
	}
	if (o.claude || o.desktop) && !quiet {
		fmt.Println("  " + accountNote)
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

// mode is what an agent function does.
type mode int

const (
	add       mode = iota // register: every other Trustant goes
	keepNone              // deregister: every Trustant goes, cloud ones included
	keepCloud             // deregister with --local: cloud ones stay
)

// server is one Trustant entry of a config file, under the name written there.
type server struct {
	name string
	entry
}

func isOneOf(name string, names ...string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) })
}

// isCloud: only the gateway uses cloudNames; serverName is shared (issue #369).
func (s server) isCloud() bool {
	return isOneOf(s.name, cloudNames...) || isOneOf(s.name, serverName) && s.cloud()
}

// ours finds the Trustant entries, whatever the capitals: the gateway
// registers as "Trustant" (issue #371).
func ours(all map[string]entry) []server {
	var found []server
	for name, e := range all {
		if isOneOf(name, serverName) || isOneOf(name, legacyNames...) || isOneOf(name, cloudNames...) {
			found = append(found, server{name, e})
		}
	}
	slices.SortFunc(found, func(a, b server) int { return strings.Compare(a.name, b.name) })
	return found
}

// split separates the entries that go from the ones --local keeps.
func split(found []server, m mode) (gone, kept []server) {
	for _, s := range found {
		if m == keepCloud && s.isCloud() {
			kept = append(kept, s)
		} else {
			gone = append(gone, s)
		}
	}
	return gone, kept
}

// report says what happened to the entries found, once it did.
func report(agent string, m mode, gone, kept []server, now entry) {
	for _, s := range gone {
		switch {
		case m == add && s.isCloud():
			notice("%s: the cloud %s (%s) was replaced by the local one; to use the cloud again, add it again", agent, s.name, s)
		case s.isCloud():
			done("%s: %s removed, the cloud version (%s)", agent, s.name, s)
		case m == add && isOneOf(s.name, serverName):
			if old := s.String(); old != "" && old != now.String() {
				done("%s: %s replaced (was: %s)", agent, s.name, old)
			}
		default:
			done("%s: %s removed", agent, s.name)
		}
	}
	for _, s := range kept {
		done("%s: %s is the cloud version (%s), kept", agent, s.name, s)
	}
}

func jsonEntries(servers map[string]json.RawMessage) map[string]entry {
	all := map[string]entry{}
	for name, raw := range servers {
		all[name] = jsonEntry(raw)
	}
	return all
}

func claudeCode(m mode, exe string, args []string) error {
	// On PATH or in ~/.local/bin (issue #279).
	bin, err := claudeBin()
	if err != nil {
		if m != add {
			warn("Claude Code: %v, skipped", err)
			return nil
		}
		return fmt.Errorf("Claude Code: %w", err)
	}
	path := claudeCodeConfig()
	if m == add {
		if err := needConfig("Claude Code", path); err != nil {
			return err
		}
	}
	remove := func(name string) error {
		out, err := exec.Command(bin, "mcp", "remove", "--scope", "user", name).CombinedOutput()
		if err != nil {
			return fmt.Errorf("Claude Code: removing %s failed: %s", name, strings.TrimSpace(string(out)))
		}
		return nil
	}
	servers, err := jsonServers(path)
	if err != nil && !os.IsNotExist(err) {
		remove(serverName) // unreadable here: claude itself may still know it
	}
	found, kept := split(ours(jsonEntries(servers)), m)
	var gone []server
	var errs []error
	for _, s := range found {
		if err := remove(s.name); err != nil {
			errs = append(errs, err)
			continue
		}
		gone = append(gone, s)
	}
	now := entry{Command: exe, Args: args}
	if m == add {
		cmd := append([]string{"mcp", "add", "--scope", "user", serverName, "--", exe}, args...)
		if out, err := exec.Command(bin, cmd...).CombinedOutput(); err != nil {
			for _, s := range gone {
				notice("Claude Code: %s (%s) was removed", s.name, s)
			}
			return errors.Join(append(errs, fmt.Errorf("Claude Code: claude mcp add failed: %s", strings.TrimSpace(string(out))))...)
		}
	}
	report("Claude Code", m, gone, kept, now)
	if m == add {
		done("Claude Code: %s -> %s (%s mcp, user scope)", serverName, now, bin)
	}
	return errors.Join(errs...)
}

func desktop(m mode, exe string, args []string) error {
	path := desktopConfig()
	old, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if m != add {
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
	gone, kept := split(ours(jsonEntries(servers)), m)
	now := entry{Command: exe, Args: args}
	if m != add && len(gone) == 0 {
		report("Claude Desktop", m, gone, kept, now)
		return nil
	}
	for _, s := range gone {
		delete(servers, s.name)
	}
	if m == add {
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
	report("Claude Desktop", m, gone, kept, now)
	if m == add {
		done("Claude Desktop: %s -> %s (%s)", serverName, now, path)
	} else {
		done("Claude Desktop: %s updated", path)
	}
	return nil
}

// listRegistrations prints, for each agent, where trumcp is registered (-l). A
// cloud Trustant is not trumcp: alone, it counts as not registered.
func listRegistrations(w io.Writer) {
	show := func(agent, path string, read func() (map[string]entry, error)) {
		if _, err := os.Stat(path); err != nil {
			fmt.Fprintf(w, "%-15s no config (%s)\n", agent, path)
			return
		}
		all, err := read()
		if err != nil {
			fmt.Fprintf(w, "%-15s %s: %v\n", agent, path, err)
			return
		}
		var local, cloud []server
		for _, s := range ours(all) {
			if s.isCloud() {
				cloud = append(cloud, s)
			} else if isOneOf(s.name, serverName) {
				local = append(local, s)
			}
		}
		for _, s := range local {
			fmt.Fprintf(w, "%-15s %s -> %s (%s)\n", agent, s.name, s, path)
		}
		for _, s := range cloud {
			state := "not registered"
			if len(local) > 0 {
				state = "also there"
			}
			fmt.Fprintf(w, "%-15s %s: %s is the cloud version, %s (%s)\n", agent, state, s.name, s, path)
		}
		if len(local)+len(cloud) == 0 {
			fmt.Fprintf(w, "%-15s not registered (%s)\n", agent, path)
		}
	}
	fromJSON := func(path string) func() (map[string]entry, error) {
		return func() (map[string]entry, error) {
			servers, err := jsonServers(path)
			return jsonEntries(servers), err
		}
	}
	show("Claude Code", claudeCodeConfig(), fromJSON(claudeCodeConfig()))
	show("Claude Desktop", desktopConfig(), fromJSON(desktopConfig()))
	show("Codex", codexConfig(), func() (map[string]entry, error) {
		data, err := os.ReadFile(codexConfig())
		return codexEntries(string(data)), err
	})
}

// codexTable matches the header of [mcp_servers.<name>] and of its sub-tables;
// the name may be quoted.
var codexTable = regexp.MustCompile(`^\[\s*mcp_servers\s*\.\s*(?:"([^"]*)"|'([^']*)'|([A-Za-z0-9_-]+))\s*([.\]])`)

// codexName is the server a table header belongs to ("" for any other line).
func codexName(line string) (name string, sub bool) {
	m := codexTable.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return "", false
	}
	return m[1] + m[2] + m[3], m[4] == "."
}

// codexEntries reads the [mcp_servers.<name>] tables.
func codexEntries(text string) map[string]entry {
	all := map[string]entry{}
	lines := strings.Split(text, "\n")
	name, sub := "", false
	for i, line := range lines {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "[") {
			if name, sub = codexName(s); name != "" {
				all[name] = all[name] // a sub-table alone counts too
			}
			continue
		}
		k, v, ok := strings.Cut(s, "=")
		if !ok || name == "" || sub {
			continue
		}
		e := all[name]
		switch strings.Trim(strings.TrimSpace(k), `"'`) {
		case "command":
			codexValue(v, nil, &e.Command)
		case "args":
			codexValue(v, lines[i+1:], &e.Args)
		case "url":
			codexValue(v, nil, &e.URL)
		}
		all[name] = e
	}
	return all
}

// codexValue decodes a TOML string or array of strings, which is JSON but for
// 'literal' strings and a trailing comma. A comment may follow it; an array may
// go on in the next lines.
func codexValue(v string, more []string, to any) {
	v = strings.TrimSpace(v)
	if s, ok := to.(*string); ok && strings.HasPrefix(v, "'") {
		*s, _, _ = strings.Cut(v[1:], "'")
		return
	}
	if list, ok := to.(*[]string); ok {
		v = strings.Join(append([]string{v}, more...), "\n")
		*list = nil
		for _, m := range codexItem.FindAllString(v, -1) {
			if m == "]" {
				return
			}
			var item string
			if m[0] == '\'' {
				item = strings.Trim(m, "'")
			} else if m[0] == '"' {
				json.Unmarshal([]byte(m), &item)
			} else {
				continue // a comment
			}
			*list = append(*list, item)
		}
		return
	}
	json.NewDecoder(strings.NewReader(v)).Decode(to)
}

var codexItem = regexp.MustCompile(`"(?:[^"\\\n]|\\.)*"|'[^'\n]*'|#[^\n]*|\]`)

func backup(path string, old []byte) error {
	if len(old) == 0 {
		return nil
	}
	return writeAtomic(path+".bak", old, 0600)
}

func codex(m mode, exe string, args []string) error {
	path := codexConfig()
	old, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if m != add {
			return nil
		}
		return needConfig("Codex", path)
	}
	if err != nil {
		return fmt.Errorf("Codex: %w", err)
	}
	gone, kept := split(ours(codexEntries(string(old))), m)
	names := make([]string, len(gone))
	for i, s := range gone {
		names[i] = s.name
	}
	now := entry{Command: exe, Args: args}
	text := codexStrip(string(old), names...)
	if m == add {
		if strings.TrimSpace(text) != "" {
			text += "\n"
		}
		text += codexBlock(exe, args)
	} else if text == string(old) {
		report("Codex", m, gone, kept, now)
		return nil
	}
	if err := backup(path, old); err != nil {
		return fmt.Errorf("Codex: %w", err)
	}
	if err := writeAtomic(path, []byte(text), 0600); err != nil {
		return fmt.Errorf("Codex: %w", err)
	}
	report("Codex", m, gone, kept, now)
	if m == add {
		done("Codex: %s -> %s (%s)", serverName, now, path)
	} else {
		done("Codex: %s updated", path)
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
			name, _ := codexName(s)
			table = name != "" && slices.Contains(names, name)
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
