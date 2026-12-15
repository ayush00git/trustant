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

const (
	serverName = "trumcp"
	// legacyName is what trumcp registered before issue #320. The cloud
	// gateway (#311) is added as "trustant" too, so only an entry whose
	// command is a trumcp binary is removed.
	legacyName  = "trustant"
	defaultPort = 80
)

type options struct {
	port                  int
	claude, desktop, code bool // code: Codex
	all, clean            bool
	up                    bool // --up: check, register, closing lines
}

func (o options) registering() bool {
	return !o.up && (o.claude || o.desktop || o.code || o.all || o.clean)
}

func usage(w io.Writer) {
	fmt.Fprintf(w, `Usage: trumcp [--port N] [-c|--claude-code] [-d|--claude-desktop] [-x|--codex] [--all] [--clean] [--up]

Without registration flags it is the Trustant MCP server on stdin/stdout,
launched by an agent.

  -c, --claude-code     register in Claude Code (user scope)
  -d, --claude-desktop  register in Claude Desktop
  -x, --codex           register in Codex
      --all             register in all of them
      --clean           deregister from all, or only from the ones given
      --up              wait for Trustant, check its MCP server and the current app,
                        then register in the ones given (run by start.sh/start.ps1)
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
	fs.BoolVar(&o.all, "all", false, "")
	fs.BoolVar(&o.clean, "clean", false, "")
	fs.BoolVar(&o.up, "up", false, "")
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
	if o.up && o.clean {
		err := errors.New("--up and --clean exclude each other")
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
	if o.registering() {
		if err := register(o); err != nil {
			fmt.Fprintf(os.Stderr, "✗ %v\n", err)
			os.Exit(1)
		}
		return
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
