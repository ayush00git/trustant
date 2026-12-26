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

// trumcp is the Trustant MCP server agents launch over stdio
// (spec/22-mcpserver.md). It forwards to the /mcp endpoint of the Trustant VM,
// and owns the bearer token. stdout carries
// the MCP protocol only; everything else goes to stderr.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"
)

// legacyNames are the names trumcp registered under before (trumcp of issue
// #320, trustant-desktop of #322): registering and deregistering remove them
// whatever they run, so an agent never lists the server twice.
var legacyNames = []string{"trumcp", "trustant-desktop"}

// cloudNames is the cloud gateway of issue #311. It has the same tools as
// this server, so registering removes it (issue #341): with both, an agent
// cannot tell which Trustant to build on. Deregistering removes it too, unless
// --local is given (issue #371).
var cloudNames = []string{"trustant-cloud"}

const (
	serverName  = "trustant" // issue #369; a cloud Trustant may use it too, see entry.cloud
	defaultPort = 80
)

type options struct {
	port                  int
	claude, desktop, code bool // -c -d -x: register (code: Codex)
	unClaude, unDesktop   bool // -C -D: deregister
	unCode                bool // -X
	local                 bool // --local: deregistering keeps the cloud entries
	list                  bool // -l: show the registrations
	all, clean            bool // --all = -c -d -x; --clean = -C -D -X
	up                    bool // --up: check, register, closing lines
	proxy                 bool // --proxy: reverse proxy on 127.0.0.1:port
}

func (o options) registering() bool {
	return !o.up && !o.proxy && (o.claude || o.desktop || o.code || o.unClaude || o.unDesktop || o.unCode)
}

func usage(w io.Writer) {
	fmt.Fprintf(w, `Usage: trumcp [--port N] [-c] [-d] [-x] [-C] [-D] [-X] [--local] [-l] [--all] [--clean] [--up] [--proxy]

Without flags it is the Trustant MCP server on stdin/stdout, launched by an
agent. It registers as "trustant", replacing an entry of that name (also the
cloud one, with a warning; "Trustant" in any capitals), and removes any "trumcp",
"trustant-desktop" or "trustant-cloud" entry. Deregistering removes the cloud
ones too.
Registering needs the agent's config file to exist already.

  -c, --claude-code     register in Claude Code (user scope, ~/.claude.json)
  -d, --claude-desktop  register in Claude Desktop (claude_desktop_config.json)
  -x, --codex           register in Codex (~/.codex/config.toml)
  -C, -D, -X            deregister from Claude Code, Claude Desktop, Codex
      --local           with -C, -D, -X: keep the cloud version
  -l, --list            show where it is registered
      --all             register in all of them (-c -d -x)
      --clean           deregister from all of them (-C -D -X)
      --up              wait for Trustant, check its MCP server and the current app,
                        then register in the ones given (run by start.sh/start.ps1)
      --proxy           reverse proxy on 127.0.0.1:N: http://<name>.127.0.0.1.nip.io:N
                        reaches <name>.miniops.me in the VM (run by start.sh on macOS)
      --port N          Trustant port (default %d; development uses 8910)
  -h, --help            this help
`, defaultPort)
}

func parseArgs(args []string, stderr io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("trumcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { usage(stderr) }
	for _, n := range []string{"c", "claude-code"} {
		fs.BoolVar(&o.claude, n, false, "")
	}
	for _, n := range []string{"d", "claude-desktop"} {
		fs.BoolVar(&o.desktop, n, false, "")
	}
	for _, n := range []string{"x", "codex"} {
		fs.BoolVar(&o.code, n, false, "")
	}
	fs.BoolVar(&o.unClaude, "C", false, "")
	fs.BoolVar(&o.unDesktop, "D", false, "")
	fs.BoolVar(&o.unCode, "X", false, "")
	for _, n := range []string{"l", "list"} {
		fs.BoolVar(&o.list, n, false, "")
	}
	fs.BoolVar(&o.all, "all", false, "")
	fs.BoolVar(&o.clean, "clean", false, "")
	fs.BoolVar(&o.local, "local", false, "")
	fs.BoolVar(&o.up, "up", false, "")
	fs.BoolVar(&o.proxy, "proxy", false, "")
	fs.IntVar(&o.port, "port", defaultPort, "")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		err := fmt.Errorf("unexpected argument %q", fs.Arg(0))
		fmt.Fprintln(stderr, err)
		usage(stderr)
		return o, err
	}
	if o.all {
		o.claude, o.desktop, o.code = true, true, true
	}
	if o.clean {
		// --clean with -c/-d/-x (as before #320) deregisters only those.
		if !o.claude && !o.desktop && !o.code {
			o.claude, o.desktop, o.code = true, true, true
		}
		o.unClaude, o.unDesktop, o.unCode = o.unClaude || o.claude, o.unDesktop || o.desktop, o.unCode || o.code
		o.claude, o.desktop, o.code = false, false, false
	}
	bad := ""
	switch {
	case (o.claude && o.unClaude) || (o.desktop && o.unDesktop) || (o.code && o.unCode):
		bad = "cannot register and deregister the same agent"
	case o.local && !(o.unClaude || o.unDesktop || o.unCode):
		bad = "--local only goes with -C, -D, -X or --clean"
	case o.up && (o.unClaude || o.unDesktop || o.unCode || o.list):
		bad = "--up only takes -c, -d, -x"
	case o.proxy && (o.up || o.list || o.claude || o.desktop || o.code || o.unClaude || o.unDesktop || o.unCode):
		bad = "--proxy only takes --port"
	}
	if bad != "" {
		err := errors.New(bad)
		fmt.Fprintln(stderr, err)
		return o, err
	}
	if o.port < 1 || o.port > 65535 {
		err := fmt.Errorf("invalid port %d", o.port)
		fmt.Fprintln(stderr, err)
		return o, err
	}
	return o, nil
}

func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("trumcp: ")
	o, err := parseArgs(os.Args[1:], os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		os.Exit(2)
	}
	if o.up {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		code := up(ctx, o, newVM(o.port), os.Stdout, register)
		stop()
		os.Exit(code)
	}
	if o.proxy {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		code := runProxy(ctx, newVM(o.port), os.Stderr)
		stop()
		os.Exit(code)
	}
	if o.registering() || o.list {
		code := 0
		if o.registering() {
			if err := register(o); err != nil {
				fmt.Fprintf(os.Stderr, "✗ %v\n", err)
				code = 1
			}
		}
		if o.list {
			listRegistrations(os.Stdout)
		}
		os.Exit(code)
	}
	if isTerminal(os.Stdin) {
		usage(os.Stderr)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, newVM(o.port)); err != nil && ctx.Err() == nil && !errors.Is(err, io.EOF) {
		log.Fatal(err)
	}
}
