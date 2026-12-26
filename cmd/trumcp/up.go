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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// --up (issue #281): what start.sh / start.ps1 run in the background next to
// run.sh. It waits for Trustant, makes sure the MCP entry point works on a
// ready current app with all its tools, registers trumcp in the agents given
// and prints the closing lines of a start. See spec/22-mcpserver.md §2.

// Test seams.
var (
	upServerWait  = 5 * time.Minute  // for Trustant to listen
	upInitWait    = 10 * time.Minute // for init to be ready
	upServersWait = 60 * time.Second // for the app's MCP servers
	upPoll        = time.Second
	upSettle      = 2 * time.Second  // lets run.sh print its URL first
	upQuiet       = 90 * time.Second // then say what it is waiting for
	upFlap        = 30 * time.Second // connection errors tolerated once Trustant answered
)

// coreTools must be listed by a working MCP entry point.
var coreTools = []string{"app_status", "app_save", "files_list", "files_read", "files_write"}

type upAgent struct {
	name string
	pick func(*options)
}

func (o options) agents() []upAgent {
	var a []upAgent
	if o.claude || o.all {
		a = append(a, upAgent{"Claude Code", func(o *options) { o.claude = true }})
	}
	if o.desktop || o.all {
		a = append(a, upAgent{"Claude Desktop", func(o *options) { o.desktop = true }})
	}
	if o.code || o.all {
		a = append(a, upAgent{"Codex", func(o *options) { o.code = true }})
	}
	return a
}

func restartCommand() string { return startCommand(runtime.GOOS) }

func startCommand(goos string) string {
	if goos == "windows" {
		return `.\start.ps1`
	}
	return "./start.sh"
}

// up returns the process exit code. reg registers one agent (registerAs).
func up(ctx context.Context, o options, v *vm, out io.Writer, reg func(options) error) int {
	// \r\n: on macOS the terminal is in raw mode while `limactl shell` runs.
	say := func(format string, a ...any) { fmt.Fprintf(out, format+"\r\n", a...) }
	closing := func() {
		// Control-C stops the VM as well (issue #360). Native Linux has none.
		if runtime.GOOS != "linux" {
			say("Interrupt with ^C (stops the VM too)")
		} else {
			say("Interrupt with ^C")
		}
		say("Restart with %s", restartCommand())
		say("")
	}
	// The one closing block of a start (run.sh prints none under start.sh):
	// how to open Trustant, then the MCP server, then how to stop.
	urlLines := func(running bool) {
		say("")
		if running {
			say("Trustant is running. Open this URL in your browser:")
		} else {
			say("Trustant is NOT running: nothing answers on port %d.", v.port)
			say("Look for a build error above; air rebuilds when a .go file changes. Then open:")
		}
		say("    %s", v.browserURL())
	}
	summary, running, err := upCheck(ctx, v, say)
	if ctx.Err() != nil {
		return 130
	}
	if err != nil {
		say("✗ MCP server check failed: %v", err)
		urlLines(running)
		say("MCP server not registered")
		closing()
		return 1
	}
	say("✓ MCP server ready: %s", summary)

	quiet = true
	var names []string
	for _, a := range o.agents() {
		say("%s found - adding MCP server", a.name)
		one := options{port: o.port}
		a.pick(&one)
		if err := reg(one); err != nil {
			say("⚠ %v", err)
			continue
		}
		names = append(names, a.name)
	}
	if slices.Contains(names, "Claude Code") || slices.Contains(names, "Claude Desktop") {
		say("%s", accountNote)
	}
	urlLines(true)
	if len(names) == 0 {
		say("MCP server not registered: no agent (Claude Code, Claude Desktop, Codex)")
		closing()
		return 1
	}
	verb := "is"
	if len(names) > 1 {
		verb = "are"
	}
	say("MCP server for %s %s available", strings.Join(names, ", "), verb)
	say("Please ask your agent to list Trustant apps")
	closing()
	return 0
}

// upCheck waits for Trustant, runs init and checks the tools. It returns a
// one-line description of what is ready, and whether Trustant answered at all.
func upCheck(ctx context.Context, v *vm, say func(string, ...any)) (summary string, running bool, err error) {
	sleep := func(d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	// 1. Trustant listens and holds our token.
	start, told := time.Now(), false
	for end := start.Add(upServerWait); ; {
		if err = v.check(ctx); err == nil {
			break
		}
		if !told && time.Since(start) > upQuiet {
			told = true
			say("Waiting for Trustant on port %d before registering the MCP server...", v.port)
		}
		if time.Now().After(end) || !sleep(upPoll) {
			return "", false, err
		}
	}
	if !sleep(upSettle) {
		return "", true, ctx.Err()
	}
	say("")
	say("✓ Trustant is running on port %d", v.port)
	say("Checking the MCP server...")

	// 2. Init: the last app used, or mcpapp (created when missing).
	var st struct{ State, App, Message, Error string }
	post, last := true, ""
	var down time.Time // since when requests fail (issue #290)
	for end := time.Now().Add(upInitWait); ; {
		method := http.MethodGet
		if post {
			method = http.MethodPost
		}
		code, body, err := v.authed(ctx, method, initPath)
		if err != nil {
			if down.IsZero() {
				down = time.Now()
			}
			if time.Since(down) > upFlap || !sleep(upPoll) {
				return "", true, err
			}
			continue
		}
		down = time.Time{}
		if code != http.StatusOK && code != http.StatusAccepted || json.Unmarshal(body, &st) != nil {
			return "", true, fmt.Errorf("init answered HTTP %d: %s", code, strings.TrimSpace(string(body)))
		}
		post = st.State == "idle" // reset by an app switch: start it again
		if st.State == "ready" {
			break
		}
		if st.State == "failed" {
			return "", true, fmt.Errorf("init of %q failed: %s", st.App, st.Error)
		}
		if line := strings.TrimSpace(st.State + " " + st.App + ": " + st.Message); line != last && st.State != "idle" {
			say("  %s", line)
			last = line
		}
		if time.Now().After(end) {
			return "", true, fmt.Errorf("init of %q is still %s after %s", st.App, st.State, upInitWait)
		}
		if !sleep(upPoll) {
			return "", true, ctx.Err()
		}
	}

	// 3. The MCP entry point lists the tools and the app's servers are up.
	for start := time.Now(); ; {
		summary, err := upTools(ctx, v, sleep)
		var f flap
		if err == nil || !errors.As(err, &f) || time.Since(start) > upFlap || !sleep(upPoll) {
			return summary, true, err
		}
	}
}

// flap marks a transport error, worth another try (issue #290).
type flap struct{ error }

func (f flap) Unwrap() error { return f.error }

func upTools(ctx context.Context, v *vm, sleep func(time.Duration) bool) (string, error) {
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	timer := time.AfterFunc(connectTimeout, cancel)
	s, err := mcp.NewClient(&mcp.Implementation{Name: "trumcp", Version: "1.0.0"}, &mcp.ClientOptions{Logger: quietLogger()}).
		Connect(cctx, &mcp.StreamableClientTransport{
			Endpoint:   v.base() + "/mcp",
			HTTPClient: &http.Client{Transport: authTransport{v}},
		}, nil)
	if !timer.Stop() && err == nil {
		s.Close()
		err = errors.New("timeout")
	}
	if err != nil {
		return "", flap{fmt.Errorf("cannot connect to %s/mcp: %w", v.base(), err)}
	}
	defer s.Close()

	var status struct {
		App     string            `json:"app"`
		Servers map[string]string `json:"mcp_servers"`
	}
	for end := time.Now().Add(upServersWait); ; {
		res, err := s.CallTool(cctx, &mcp.CallToolParams{Name: "app_status", Arguments: map[string]any{}})
		if err != nil {
			return "", flap{fmt.Errorf("app_status: %w", err)}
		}
		text := ""
		if len(res.Content) > 0 {
			if t, ok := res.Content[0].(*mcp.TextContent); ok {
				text = t.Text
			}
		}
		if res.IsError || json.Unmarshal([]byte(text), &status) != nil {
			return "", fmt.Errorf("app_status: %s", text)
		}
		var bad []string
		for name, state := range status.Servers {
			if !strings.HasPrefix(state, "ok") {
				bad = append(bad, name+": "+state)
			}
		}
		if len(bad) == 0 {
			break
		}
		if time.Now().After(end) {
			sort.Strings(bad)
			return "", fmt.Errorf("MCP servers of %q not available: %s", status.App, strings.Join(bad, "; "))
		}
		if !sleep(upPoll) {
			return "", ctx.Err()
		}
	}

	have := map[string]bool{}
	for t, err := range s.Tools(cctx, nil) {
		if err != nil {
			return "", flap{fmt.Errorf("listing tools: %w", err)}
		}
		have[t.Name] = true
	}
	var missing []string
	for _, name := range coreTools {
		if !have[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return "", fmt.Errorf("tools missing: %s", strings.Join(missing, ", "))
	}
	servers := make([]string, 0, len(status.Servers))
	for name := range status.Servers {
		servers = append(servers, name)
	}
	sort.Strings(servers)
	summary := fmt.Sprintf("app %q, %d tools", status.App, len(have))
	if len(servers) > 0 {
		summary += ", MCP servers: " + strings.Join(servers, ", ")
	}
	return summary, nil
}
