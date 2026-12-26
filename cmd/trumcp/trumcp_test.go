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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fake is a Trustant server: token API, current, MCP, app list and Vite.
type fake struct {
	mu     sync.Mutex
	token  string
	refuse bool
	puts   atomic.Int32
	calls  atomic.Int32
	starts atomic.Int32
	noAuto bool
	drops  [2]atomic.Int32        // connections to cut: init, /mcp
	init   atomic.Pointer[string] // GET/POST /api/v1/init body; initializing when nil
	status atomic.Pointer[string] // app_status text; the tool is absent when nil
	mcps   atomic.Pointer[http.Handler]
	ln     net.Listener
	srv    atomic.Pointer[mcp.Server]
	subs   chan string
}

func (f *fake) newMCP() {
	schema := map[string]any{"type": "object"}
	s := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, &mcp.ServerOptions{Instructions: "fake instructions",
		SubscribeHandler: func(_ context.Context, r *mcp.SubscribeRequest) error {
			select {
			case f.subs <- r.Params.URI:
			default:
			}
			return nil
		},
		UnsubscribeHandler: func(context.Context, *mcp.UnsubscribeRequest) error { return nil }})
	f.srv.Store(s)
	s.AddTool(&mcp.Tool{Name: "show", InputSchema: schema, Meta: mcp.Meta{"ui": map[string]any{"resourceUri": "ui://t/app.html"}}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "shown"}}}, nil
		})
	s.AddResource(&mcp.Resource{URI: "ui://t/app.html", Name: "view", MIMEType: "text/html;profile=mcp-app"},
		func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: "ui://t/app.html", MIMEType: "text/html;profile=mcp-app", Text: "<html>"}}}, nil
		})
	s.AddTool(&mcp.Tool{Name: "echo", InputSchema: schema}, func(ctx context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		f.calls.Add(1)
		if tok := r.Params.GetProgressToken(); tok != nil {
			r.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{ProgressToken: tok, Progress: 1, Message: "half"})
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(r.Params.Arguments)}}}, nil
	})
	s.AddTool(&mcp.Tool{Name: "die", InputSchema: schema}, func(ctx context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		f.calls.Add(1)
		return nil, fmt.Errorf("tool refused")
	})
	s.AddResource(&mcp.Resource{URI: "trustant://x", Name: "x"}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: "trustant://x", Text: "res"}}}, nil
	})
	s.AddPrompt(&mcp.Prompt{Name: "p"}, func(context.Context, *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return &mcp.GetPromptResult{Description: "prompt"}, nil
	})
	if st := f.status.Load(); st != nil {
		for _, name := range coreTools {
			s.AddTool(&mcp.Tool{Name: name, InputSchema: schema}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: *f.status.Load()}}}, nil
			})
		}
	}
	var h http.Handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s },
		&mcp.StreamableHTTPOptions{DisableLocalhostProtection: true})
	f.mcps.Store(&h)
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	token, refuse := f.token, f.refuse
	f.mu.Unlock()
	authed := r.Header.Get("Authorization") == "Bearer "+token
	host, _, _ := strings.Cut(r.Host, ":")
	if i := map[string]int{"/api/v1/init": 1, "/mcp": 2}[r.URL.Path]; i > 0 && f.drops[i-1].Add(-1) >= 0 {
		if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
			c.Close()
		}
		return
	}
	switch {
	case host != trustantHost:
		http.Error(w, "bad host "+r.Host, 400)
	case r.URL.Path == "/api/v1/token" && r.Method == "PUT":
		f.puts.Add(1)
		if refuse {
			w.WriteHeader(401)
			return
		}
		var b struct{ Token string }
		json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		f.token = b.Token
		f.mu.Unlock()
		f.newMCP() // like the server: sessions are closed
		w.Write([]byte(`{"ok":true}`))
	case r.URL.Path == "/api/v1/token":
		fmt.Fprintf(w, `{"set":true,"fingerprint":%q}`, fingerprint(token))
	case r.URL.Path == "/api/v1/init":
		if f.noAuto {
			w.WriteHeader(404)
			return
		}
		if !authed {
			w.WriteHeader(401)
			return
		}
		if r.Method == "POST" {
			f.starts.Add(1)
		}
		if body := f.init.Load(); body != nil {
			w.Write([]byte(*body))
			return
		}
		w.Write([]byte(`{"state":"initializing"}`))
	case r.URL.Path == "/mcp":
		if !authed {
			w.WriteHeader(401)
			return
		}
		(*f.mcps.Load()).ServeHTTP(w, r)
	case r.URL.Path == "/redirect":
		http.Redirect(w, r, "http://"+r.Host+"/next", 302)
	default:
		fmt.Fprintf(w, "trustant %s", r.URL.Path)
	}
}

func startFake(t *testing.T) (*fake, *vm) {
	t.Helper()
	f := &fake{token: strings.Repeat("s", 40), subs: make(chan string, 4)}
	f.newMCP()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.ln = ln
	srv := &http.Server{Handler: f}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return f, testVM(t, ln.Addr().(*net.TCPAddr).Port)
}

func testVM(t *testing.T, port int) *vm {
	t.Helper()
	v := newVM(port)
	v.dir, v.goos = t.TempDir(), "linux"
	if err := os.WriteFile(filepath.Join(v.dir, "current.ip"), []byte("127.0.0.1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	return v
}

// agent runs the bridge in memory and returns a client connected to it.
func agent(t *testing.T, v *vm, opts *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ct, st := mcp.NewInMemoryTransports()
	ended := make(chan struct{})
	go func() { serveOn(ctx, v, st); close(ended) }()
	s, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, opts).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(); cancel(); <-ended })
	return s
}

func call(t *testing.T, s *mcp.ClientSession, name string) (*mcp.CallToolResult, string) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: map[string]any{"k": 1}})
	if err != nil {
		return nil, err.Error()
	}
	return res, res.Content[0].(*mcp.TextContent).Text
}

func TestSupportDir(t *testing.T) {
	for _, c := range [][5]string{
		{"darwin", "/h", "", "", "/h/Library/Application Support/Trustant"},
		{"windows", "/h", "/ad", "", "/ad/Trustant"},
		{"linux", "/h", "", "", "/h/.config/trustant"},
		{"linux", "/h", "", "/x", "/x/trustant"},
	} {
		if got := filepath.ToSlash(supportDirFor(c[0], c[1], c[2], c[3])); got != c[4] {
			t.Errorf("%v: got %s", c, got)
		}
	}
}

func TestDesktopConfig(t *testing.T) {
	appData, local := t.TempDir(), t.TempDir()
	classic := filepath.Join(appData, "Claude", "claude_desktop_config.json")
	// No Claude Desktop at all: the classic path, as before.
	if got := desktopConfigFor("windows", "", appData, local, ""); got != classic {
		t.Error(got)
	}
	// The Store build: its package names the config under Claude-Data.
	os.MkdirAll(filepath.Join(local, "Packages", "Claude_pzs8sxrjxfjjc"), 0755)
	store := filepath.Join(local, "Claude-Data", "claude_pzs8sxrjxfjjc", "claude_desktop_config.json")
	if got := desktopConfigFor("windows", "", appData, local, ""); got != store {
		t.Error(got)
	}
	// Only its data folder left: still the Store path.
	os.RemoveAll(filepath.Join(local, "Packages"))
	os.MkdirAll(filepath.Dir(store), 0755)
	if got := desktopConfigFor("windows", "", appData, local, ""); got != store {
		t.Error(got)
	}
	// The classic file, when present, wins.
	os.MkdirAll(filepath.Dir(classic), 0755)
	os.WriteFile(classic, []byte("{}"), 0644)
	if got := desktopConfigFor("windows", "", appData, local, ""); got != classic {
		t.Error(got)
	}
	if got := filepath.ToSlash(desktopConfigFor("linux", "/h", "", "", "")); got != "/h/.config/Claude/claude_desktop_config.json" {
		t.Error(got)
	}
	if got := filepath.ToSlash(desktopConfigFor("darwin", "/h", "", "", "")); got != "/h/Library/Application Support/Claude/claude_desktop_config.json" {
		t.Error(got)
	}
}

func TestArgs(t *testing.T) {
	o, err := parseArgs(nil, io.Discard)
	if err != nil || o.port != 80 || o.registering() {
		t.Fatalf("defaults: %+v %v", o, err)
	}
	o, err = parseArgs([]string{"-c", "--claude-desktop", "-x", "--port", "8910"}, io.Discard)
	if err != nil || !o.claude || !o.desktop || !o.code || o.port != 8910 {
		t.Fatalf("%+v %v", o, err)
	}
	o, err = parseArgs([]string{"-C", "-D", "-X", "-l"}, io.Discard)
	if err != nil || !o.unClaude || !o.unDesktop || !o.unCode || !o.list || o.claude || !o.registering() {
		t.Fatalf("%+v %v", o, err)
	}
	if o, _ = parseArgs([]string{"--clean"}, io.Discard); !o.unClaude || !o.unDesktop || !o.unCode || o.claude {
		t.Fatalf("--clean: %+v", o)
	}
	if o, _ = parseArgs([]string{"--clean", "-x"}, io.Discard); o.unClaude || !o.unCode || o.code {
		t.Fatalf("--clean -x: %+v", o)
	}
	if o, _ = parseArgs([]string{"--all"}, io.Discard); !o.claude || !o.desktop || !o.code {
		t.Fatalf("--all: %+v", o)
	}
	if o, _ = parseArgs([]string{"-l"}, io.Discard); !o.list || o.registering() {
		t.Fatalf("-l: %+v", o)
	}
	if o, err = parseArgs([]string{"--proxy", "--port", "8910"}, io.Discard); err != nil || !o.proxy || o.registering() {
		t.Fatalf("--proxy: %+v %v", o, err)
	}
	for _, bad := range [][]string{{"start"}, {"--nope"}, {"--port", "0"}, {"-c", "-C"}, {"--up", "-X"}, {"--up", "-l"},
		{"--proxy", "--up"}, {"--proxy", "-c"}, {"--proxy", "-l"}, {"--proxy", "-D"}} {
		if _, err := parseArgs(bad, io.Discard); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if got := newVM(80).base(); got != "http://trustant.miniops.me" {
		t.Error(got)
	}
}

func TestHealthErrors(t *testing.T) {
	expect := func(name string, v *vm, want string) {
		t.Helper()
		if err := v.check(context.Background()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
	v := testVM(t, 1)
	v.dir = t.TempDir()
	expect("missing", v, "never started")
	v.goos = "windows"
	if ip, err := v.ip(); ip != "localhost" || err != nil {
		t.Errorf("windows fallback: %s %v", ip, err)
	}
	v = testVM(t, 1)
	os.WriteFile(filepath.Join(v.dir, "current.ip"), []byte("what"), 0644)
	expect("corrupt", v, "does not hold an IP")

	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	expect("refused", testVM(t, port), "nothing listens on port "+strconv.Itoa(port))

	s := httptest.NewServer(http.NotFoundHandler())
	defer s.Close()
	u, _ := url.Parse(s.URL)
	port, _ = strconv.Atoi(u.Port())
	expect("not trustant", testVM(t, port), "not deployed")

	f, v := startFake(t)
	f.refuse = true
	expect("token refused", v, "local login")
	if v.bearer() != "" {
		t.Error("a refused token must not be used")
	}

	_, v = startFake(t)
	os.WriteFile(filepath.Join(v.dir, "token.mcp"), []byte("short"), 0600)
	expect("bad token", v, "valid token")
}

func TestTokenConcurrentCreation(t *testing.T) {
	dir := t.TempDir()
	got := make([]string, 20)
	var wg sync.WaitGroup
	for i := range got {
		wg.Add(1)
		go func() { defer wg.Done(); got[i], _ = loadToken(dir) }()
	}
	wg.Wait()
	for _, g := range got {
		if g == "" || g != got[0] {
			t.Fatalf("tokens differ: %v", got)
		}
	}
	if st, _ := os.Stat(filepath.Join(dir, "token.mcp")); runtime.GOOS != "windows" && st.Mode().Perm() != 0600 {
		t.Errorf("mode %v", st.Mode())
	}
}

func TestPutOnlyOnMismatch(t *testing.T) {
	f, v := startFake(t)
	for range 3 {
		if err := v.check(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.puts.Load(); n != 1 {
		t.Errorf("%d PUTs, want 1", n)
	}
}

func TestBridgeForwards(t *testing.T) {
	_, v := startFake(t)
	progress := make(chan string, 1)
	s := agent(t, v, &mcp.ClientOptions{ProgressNotificationHandler: func(_ context.Context, r *mcp.ProgressNotificationClientRequest) {
		progress <- fmt.Sprint(r.Params.ProgressToken, r.Params.Message)
	}})
	if in := s.InitializeResult().Instructions; in != localNote+"fake instructions" {
		t.Errorf("instructions %q", in)
	}
	if ic := s.InitializeResult().ServerInfo.Icons; len(ic) != 1 || !strings.HasPrefix(ic[0].Source, "data:image/png;base64,iVBOR") {
		t.Errorf("server icon %v", ic)
	}
	p := &mcp.CallToolParams{Name: "echo", Arguments: map[string]any{"k": 1}}
	p.SetProgressToken("mine")
	res, err := s.CallTool(context.Background(), p)
	if err != nil || res.Content[0].(*mcp.TextContent).Text != `{"k":1}` {
		t.Fatalf("%+v %v", res, err)
	}
	select {
	case got := <-progress:
		if got != "minehalf" {
			t.Errorf("progress %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Error("no progress")
	}
	if _, msg := call(t, s, "die"); !strings.Contains(msg, "tool refused") {
		t.Errorf("protocol error lost: %s", msg)
	}
	r, err := s.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: "trustant://x"})
	if err != nil || r.Contents[0].Text != "res" {
		t.Errorf("%v %v", r, err)
	}
	g, err := s.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: "p"})
	if err != nil || g.Description != "prompt" {
		t.Errorf("%v %v", g, err)
	}
	res, text := call(t, s, statusTool)
	if res.IsError || !strings.Contains(text, `"available": true`) {
		t.Error(text)
	}
}

func TestSessionLossAndTokenChange(t *testing.T) {
	f, v := startFake(t)
	s := agent(t, v, nil)
	call(t, s, "echo")
	f.newMCP() // Trustant restarted
	if _, text := call(t, s, "echo"); text != `{"k":1}` {
		t.Fatalf("after session loss: %s", text)
	}
	f.mu.Lock()
	f.token = strings.Repeat("o", 40)
	f.mu.Unlock()
	if _, text := call(t, s, "echo"); text != `{"k":1}` {
		t.Fatalf("after token change: %s", text)
	}
	if n := f.calls.Load(); n != 3 {
		t.Errorf("%d calls reached the tool, want 3", n)
	}
}

func TestOfflineThenOnline(t *testing.T) {
	old := retryInterval
	retryInterval = 50 * time.Millisecond
	t.Cleanup(func() { retryInterval = old })
	f, v := startFake(t)
	ipFile := filepath.Join(v.dir, "current.ip")
	os.Remove(ipFile)
	os.WriteFile(filepath.Join(v.dir, "mcp-tools-client.json"),
		[]byte(`[{"name":"cached","inputSchema":{"type":"object"}},{"name":"broken"}]`), 0600)
	s := agent(t, v, nil)
	res, text := call(t, s, "cached")
	if res == nil || !res.IsError || !strings.Contains(text, "never started") {
		t.Fatalf("offline call: %s", text)
	}
	if _, text := call(t, s, statusTool); !strings.Contains(text, `"available": false`) {
		t.Error(text)
	}
	os.WriteFile(ipFile, []byte("127.0.0.1"), 0644)
	deadline := time.Now().Add(10 * time.Second)
	for {
		l, err := s.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		names := ""
		for _, x := range l.Tools {
			names += x.Name + " "
		}
		if strings.Contains(names, "echo") && !strings.Contains(names, "cached") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("never came online: %s", names)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, text := call(t, s, "echo"); text != `{"k":1}` || f.calls.Load() != 1 {
		t.Error(text)
	}
	// Gone again: no hang, a clear error.
	os.Remove(ipFile)
	if res, text := call(t, s, "echo"); res == nil || !res.IsError || f.calls.Load() != 1 {
		t.Error(text)
	}
}

func TestNoRetryWhenMaybeProcessed(t *testing.T) {
	f, v := startFake(t)
	s := agent(t, v, nil)
	var hits atomic.Int32
	inner := f.mcps.Load()
	var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "tools/call") {
			hits.Add(1)
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		(*inner).ServeHTTP(w, r)
	})
	f.mcps.Store(&h)
	res, text := call(t, s, "echo")
	if res == nil || !res.IsError || !strings.Contains(text, "may or may not") || hits.Load() != 1 {
		t.Errorf("hits %d: %s", hits.Load(), text)
	}
}

func TestStdoutCarriesOnlyProtocol(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "trumcp.exe")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	home := t.TempDir()
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+home, "APPDATA="+home)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(in, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	var msg map[string]any
	if err := json.NewDecoder(out).Decode(&msg); err != nil || msg["result"] == nil {
		t.Errorf("first stdout message: %v %v", msg, err)
	}
	in.Close()
	if err := cmd.Wait(); err != nil {
		t.Errorf("stdin EOF must end the process cleanly: %v", err)
	}
}

func TestRegister(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	t.Setenv("PATH", home+":/bin:/usr/bin")
	os.WriteFile(filepath.Join(home, "claude"), []byte("#!/bin/sh\necho \"$@\" >> "+home+"/claude.log\n"), 0755)
	dp, cp := desktopConfig(), codexConfig()
	os.MkdirAll(filepath.Dir(dp), 0755)
	os.MkdirAll(filepath.Dir(cp), 0755)
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }

	// No config file: registration fails and creates none (#320).
	if err := registerAs(options{claude: true, desktop: true, code: true, port: 80}, "/x"); err == nil ||
		!strings.Contains(err.Error(), "Claude Code") || !strings.Contains(err.Error(), "Claude Desktop") || !strings.Contains(err.Error(), "Codex") {
		t.Errorf("missing configs must fail: %v", err)
	}
	for _, p := range []string{dp, cp, claudeCodeConfig()} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s created", p)
		}
	}
	if err := registerAs(options{unDesktop: true, unCode: true, port: 80}, ""); err != nil {
		t.Errorf("deregistering without config: %v", err)
	}
	os.WriteFile(claudeCodeConfig(), []byte(`{"mcpServers":{"trustant":{"type":"stdio","command":"/old/trumcp","args":[]},"trustant-cloud":{"type":"http","url":"https://try.trustant.ai/mcp"}}}`), 0644)
	// The legacy names trumcp and trustant-desktop go whatever they run,
	// registering removes trustant-cloud too (#341) and replaces trustant,
	// cloud or local (#369): only ours is left.
	os.WriteFile(dp, []byte(`{"keep":1,"mcpServers":{"other":{"command":"o"},"trustant":{"command":"npx","args":["mcp-remote","https://try.trustant.ai/mcp"]},"trumcp":{"command":"npx"},"trustant-desktop":{"command":"/old/desk"},"trustant-cloud":{"command":"cloud"}}}`), 0644)
	os.WriteFile(cp, []byte("model = \"m\"\n\n"+codexBegin+"\n[mcp_servers.trustant]\ncommand = \"/old/trumcp\"\n"+codexEnd+"\n\n[mcp_servers.trustant.env]\nX = \"1\"\n\n[mcp_servers.trumcp]\nurl = \"http://127.0.0.1:8912/mcp\"\n\n[mcp_servers.trustant-desktop]\ncommand = \"/old/desk\"\n\n[mcp_servers.trustant-cloud]\nurl = \"https://try.trustant.ai/mcp\"\n\n[mcp_servers.trustant-cloud.http_headers]\nA = \"cloudhdr\"\n\n[mcp_servers.other]\ncommand = \"o\"\n"), 0644)

	var said []string
	for range 2 { // idempotent
		said = append(said, stdout(t, func() {
			if err := registerAs(options{claude: true, desktop: true, code: true, port: 8910}, "/opt/tru mcp"); err != nil {
				t.Fatal(err)
			}
		}))
	}
	for _, want := range []string{
		"Claude Code: trustant replaced (was: /old/trumcp)",
		"⚠ Claude Desktop: the cloud trustant (npx mcp-remote https://try.trustant.ai/mcp) was replaced by the local one",
		"Codex: trustant replaced (was: /old/trumcp)",
	} {
		if !strings.Contains(said[0], want) {
			t.Errorf("missing %q in:\n%s", want, said[0])
		}
	}
	if strings.Contains(said[1], "Desktop: trustant replaced") || strings.Contains(said[1], "Codex: trustant replaced") {
		t.Error("registering the same entry again is not a replacement:", said[1])
	}
	if l := read(home + "/claude.log"); !strings.Contains(l, "mcp add --scope user trustant -- /opt/tru mcp --port 8910") || !strings.Contains(l, "mcp remove --scope user trustant\n") || !strings.Contains(l, "mcp remove --scope user trustant-cloud\n") {
		t.Error(l)
	}
	if d := read(dp); !strings.Contains(d, `"/opt/tru mcp"`) || !strings.Contains(d, "8910") || !strings.Contains(d, `"other"`) || !strings.Contains(d, `"keep"`) || strings.Contains(d, "npx") || !strings.Contains(d, `"trustant"`) || strings.Contains(d, `"trumcp"`) || strings.Contains(d, `"trustant-desktop"`) || strings.Contains(d, `"trustant-cloud"`) {
		t.Error(d)
	}
	c := read(cp)
	if strings.Count(c, "[mcp_servers.trustant]") != 1 || strings.Contains(c, "/old/desk") || strings.Contains(c, "[mcp_servers.trumcp]") || strings.Contains(c, "8912") || strings.Contains(c, "/old/trumcp") || strings.Contains(c, "[mcp_servers.trustant.env]") || !strings.Contains(c, "[mcp_servers.other]") || !strings.Contains(c, `args = ["--port","8910"]`) || strings.Contains(c, "trustant-cloud") || strings.Contains(c, "cloudhdr") {
		t.Error(c)
	}
	registerAs(options{code: true, port: 80}, "/opt/x")
	if c := read(cp); !strings.Contains(c, "args = []") {
		t.Error(c)
	}
	var lst strings.Builder
	listRegistrations(&lst)
	if l := lst.String(); !strings.Contains(l, "Codex           trustant -> /opt/x (") || !strings.Contains(l, `trustant -> /opt/tru mcp --port 8910`) || !strings.Contains(l, "Claude Code     trustant -> /old/trumcp (") {
		t.Error(l) // the claude stub does not write ~/.claude.json: the old entry stays
	}
	if err := registerAs(options{unCode: true, port: 80}, ""); err != nil {
		t.Fatal(err)
	}
	if c := read(cp); strings.Contains(c, "mcp_servers.trustant") || !strings.Contains(c, "model = ") || !strings.Contains(c, "[mcp_servers.other]") {
		t.Error(c)
	}
	if !strings.Contains(read(dp), `"trustant"`) {
		t.Error("--clean -x must leave the others")
	}
	if err := registerAs(options{unClaude: true, unDesktop: true, unCode: true, port: 80}, ""); err != nil {
		t.Fatal(err)
	}
	if d := read(dp); strings.Contains(d, `"trustant"`) || !strings.Contains(d, "other") {
		t.Error(d)
	}
	os.WriteFile(dp, []byte(`{"mcpServers":{"trustant-desktop":{"command":"npx"},"trumcp":{"command":"x"},"trustant-cloud":{"command":"cloud"}}}`), 0644)
	if err := registerAs(options{unDesktop: true, port: 80}, ""); err != nil {
		t.Fatal(err)
	}
	if d := read(dp); strings.Contains(d, "trustant") || strings.Contains(d, `"trumcp"`) {
		t.Error("deregistering must drop the legacy names and trustant-cloud:", d)
	}
	os.WriteFile(dp, []byte("{bad"), 0644)
	if err := registerAs(options{desktop: true, port: 80}, "/x"); err == nil || read(dp) != "{bad" {
		t.Error("invalid JSON must be refused and left untouched")
	}
	t.Setenv("PATH", t.TempDir())
	if err := registerAs(options{claude: true, port: 80}, "/x"); err == nil {
		t.Error("-c without claude must fail")
	}
	if !isGoRun("/tmp/go-build123/b001/exe/trumcp") || isGoRun("/usr/local/bin/trumcp") {
		t.Error("isGoRun")
	}
}

// A cloud Trustant in any capitals (issue #371): listed as not registered,
// replaced with a warning, removed by deregistering unless --local.
func TestCloudTrustant(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub")
	}
	const url = "https://try.trustant.ai/mcp"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	t.Setenv("PATH", home+":/bin:/usr/bin")
	os.WriteFile(filepath.Join(home, "claude"), []byte("#!/bin/sh\necho \"$@\" >> "+home+"/claude.log\n"), 0755)
	dp, cp, log := desktopConfig(), codexConfig(), home+"/claude.log"
	os.MkdirAll(filepath.Dir(dp), 0755)
	os.MkdirAll(filepath.Dir(cp), 0755)
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	run := func(o options) string {
		return stdout(t, func() {
			if err := registerAs(o, "/opt/trumcp"); err != nil {
				t.Error(err)
			}
		})
	}
	on := options{claude: true, desktop: true, code: true, port: 80}
	off := options{unClaude: true, unDesktop: true, unCode: true, port: 80}
	for name, table := range map[string]string{"Trustant": "Trustant", "trustant": `"trustant"`, "TRUSTANT": "'TRUSTANT'"} {
		seed := func() {
			os.Remove(log)
			j := fmt.Sprintf(`{"keep":1,"mcpServers":{"other":{"command":"o"},%q:{"type":"http","url":%q}}}`, name, url)
			os.WriteFile(claudeCodeConfig(), []byte(j), 0644)
			os.WriteFile(dp, []byte(j), 0644)
			os.WriteFile(cp, []byte("[mcp_servers."+table+"] # cloud\nurl = '"+url+"' # here\n\n[mcp_servers."+table+".http_headers]\nA = \"hdr\"\n\n[mcp_servers.other]\ncommand = \"o\"\n"), 0644)
		}
		others := func(when string) {
			t.Helper()
			if d, c := read(dp), read(cp); !strings.Contains(d, `"other"`) || !strings.Contains(d, `"keep"`) || !strings.Contains(c, "[mcp_servers.other]") {
				t.Errorf("%s: other settings lost: %s %s", when, d, c)
			}
		}
		seed()
		var l strings.Builder
		listRegistrations(&l)
		if strings.Count(l.String(), "not registered: "+name+" is the cloud version, "+url) != 3 {
			t.Errorf("%s: list:\n%s", name, &l)
		}

		o := off
		o.local = true
		if out := run(o); strings.Count(out, name+" is the cloud version ("+url+"), kept") != 3 || read(log) != "" ||
			!strings.Contains(read(dp), url) || !strings.Contains(read(cp), url) || !strings.Contains(read(cp), "hdr") {
			t.Errorf("%s: --local must keep it: %s", name, out)
		}

		out := run(on)
		if strings.Count(out, ": the cloud "+name+" ("+url+") was replaced by the local one") != 3 || strings.Count(out, accountNote) != 1 {
			t.Errorf("%s: no warning:\n%s", name, out)
		}
		if g := read(log); !strings.Contains(g, "mcp remove --scope user "+name+"\nmcp add --scope user trustant -- /opt/trumcp\n") {
			t.Errorf("%s: claude: %s", name, g)
		}
		if d, c := read(dp), read(cp); strings.Contains(d+c, url) || strings.Contains(c, "hdr") || strings.Count(strings.ToLower(d), `"trustant"`) != 1 || strings.Count(strings.ToLower(c), "trustant]") != 1 {
			t.Errorf("%s: not replaced: %s %s", name, d, c)
		}
		others("replace")

		seed()
		if out := run(off); strings.Count(out, name+" removed, the cloud version ("+url+")") != 3 || strings.Contains(read(dp)+read(cp), url) || strings.Contains(read(cp), "hdr") || !strings.Contains(read(log), "remove --scope user "+name+"\n") {
			t.Errorf("%s: -C -D -X must remove it: %s", name, out)
		}
		others("remove")

		seed()
		quiet = true
		out = run(on)
		quiet = false
		if strings.Count(out, "was replaced by the local one") != 3 || strings.Contains(out, "✓") {
			t.Errorf("%s: --up must print the warnings only: %s", name, out)
		}
	}

	// Side by side: the local one is listed, --local removes only that one.
	both := `{"mcpServers":{"Trustant":{"url":"` + url + `"},"trustant":{"command":"/opt/trumcp"}}}`
	os.WriteFile(dp, []byte(both), 0644)
	var l strings.Builder
	listRegistrations(&l)
	if !strings.Contains(l.String(), "trustant -> /opt/trumcp (") || !strings.Contains(l.String(), "also there: Trustant is the cloud version") {
		t.Error(l.String())
	}
	run(options{unDesktop: true, local: true, port: 80})
	if d := read(dp); !strings.Contains(d, `"Trustant"`) || strings.Contains(d, `"trustant"`) {
		t.Error(d)
	}
	// A bridge to the cloud, its arguments on several lines.
	e := codexEntries("[mcp_servers.Trustant]\ncommand = \"npx\"\nargs = [\n  'mcp-remote', # ]\n  \"" + url + "\",\n]\n")["Trustant"]
	if !e.cloud() || e.String() != "npx mcp-remote "+url {
		t.Errorf("%+v", e)
	}
	if _, err := parseArgs([]string{"-c", "--local"}, io.Discard); err == nil {
		t.Error("-c --local accepted")
	}
}

// The VM goes away and comes back in a session (issue #371): trumcp stays up,
// says which command starts it, and notifies once per change.
func TestVMNotActive(t *testing.T) {
	old := retryInterval
	retryInterval = 30 * time.Millisecond
	t.Cleanup(func() { retryInterval = old })
	_, v := startFake(t)
	notes := make(chan *mcp.LoggingMessageParams, 20)
	s := agent(t, v, &mcp.ClientOptions{LoggingMessageHandler: func(_ context.Context, r *mcp.LoggingMessageRequest) { notes <- r.Params }})
	if err := s.SetLoggingLevel(context.Background(), &mcp.SetLoggingLevelParams{Level: "info"}); err != nil {
		t.Fatal(err)
	}
	next := func(level, text string) {
		t.Helper()
		select {
		case n := <-notes:
			if string(n.Level) != level || !strings.Contains(fmt.Sprint(n.Data), text) {
				t.Fatalf("got %s %v, want %s %s", n.Level, n.Data, level, text)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no notification: " + text)
		}
	}
	ipFile := filepath.Join(v.dir, "current.ip")
	os.Remove(ipFile)
	next("warning", "./start.sh")
	time.Sleep(10 * retryInterval)
	if len(notes) != 0 {
		t.Error("one notification per change, not per retry")
	}
	if res, text := call(t, s, "echo"); res == nil || !res.IsError || !strings.Contains(text, "recommend to start it: run ./start.sh") {
		t.Error(text)
	}
	if _, text := call(t, s, statusTool); !strings.Contains(text, `"action": "Tell the user`) || !strings.Contains(text, `"available": false`) {
		t.Error(text)
	}
	os.WriteFile(ipFile, []byte("127.0.0.1"), 0644)
	next("info", "available again")
	if _, text := call(t, s, "echo"); text != `{"k":1}` {
		t.Error(text)
	}
	if w := (&vm{goos: "windows"}).startVM(); !strings.Contains(w, `.\start.ps1`) {
		t.Error(w)
	}
	// Nothing listens: the port hint and the command.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := testVM(t, ln.Addr().(*net.TCPAddr).Port)
	ln.Close()
	if err := closed.check(context.Background()); err == nil || !strings.Contains(err.Error(), "./start.sh") || !strings.Contains(err.Error(), "--port") {
		t.Error(err)
	}
}

func TestInitOnce(t *testing.T) {
	old := retryInterval
	retryInterval = 20 * time.Millisecond
	t.Cleanup(func() { retryInterval = old })
	f, v := startFake(t)
	ipFile := filepath.Join(v.dir, "current.ip")
	os.Remove(ipFile)
	s := agent(t, v, nil)
	if f.starts.Load() != 0 {
		t.Fatal("started while offline")
	}
	os.WriteFile(ipFile, []byte("127.0.0.1"), 0644)
	for end := time.Now().Add(5 * time.Second); f.starts.Load() == 0 && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	f.newMCP() // reconnect
	call(t, s, "echo")
	time.Sleep(150 * time.Millisecond)
	if n := f.starts.Load(); n != 1 {
		t.Errorf("%d inits, want 1", n)
	}
	if _, text := call(t, s, statusTool); !strings.Contains(text, `"state": "initializing"`) {
		t.Error(text)
	}
}

func TestInitMissingOnServer(t *testing.T) {
	f, v := startFake(t)
	f.noAuto = true
	s := agent(t, v, nil)
	if _, text := call(t, s, statusTool); !strings.Contains(text, `"available": true`) || strings.Contains(text, `"init"`) {
		t.Error(text)
	}
}

// Every module here must be pinned as in main/go.mod, which legal/deps.sh reads.
func TestModulesMatchMain(t *testing.T) {
	mods := func(p string) map[string]string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		for _, l := range strings.Split(string(b), "\n") {
			f := strings.Fields(strings.TrimPrefix(strings.TrimSpace(l), "require "))
			if len(f) >= 2 && strings.HasPrefix(f[1], "v") {
				m[f[0]] = f[1]
			}
		}
		return m
	}
	main := mods("../../main/go.mod")
	for k, v := range mods("go.mod") {
		if main[k] != v {
			t.Errorf("%s: %s here, %q in main/go.mod", k, v, main[k])
		}
	}
}

func TestBridgeAppView(t *testing.T) {
	f, v := startFake(t)
	updated := make(chan string, 1)
	s := agent(t, v, &mcp.ClientOptions{ResourceUpdatedHandler: func(_ context.Context, r *mcp.ResourceUpdatedNotificationRequest) {
		updated <- r.Params.URI
	}})
	ctx := context.Background()
	var meta any
	for tool, err := range s.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		if tool.Name == "show" {
			meta = tool.Meta["ui"]
		}
	}
	if m, _ := meta.(map[string]any); m["resourceUri"] != "ui://t/app.html" {
		t.Fatalf("tool _meta not passed through: %v", meta)
	}
	res, err := s.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ui://t/app.html"})
	if err != nil || res.Contents[0].MIMEType != "text/html;profile=mcp-app" {
		t.Fatalf("%v %+v", err, res)
	}
	if !s.InitializeResult().Capabilities.Resources.Subscribe {
		t.Fatal("subscribe not advertised")
	}
	if err := s.Subscribe(ctx, &mcp.SubscribeParams{URI: "ui://t/app.html"}); err != nil {
		t.Fatal(err)
	}
	select {
	case u := <-f.subs:
		if u != "ui://t/app.html" {
			t.Fatal(u)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not subscribed upstream")
	}
	// The SDK records a subscription only after the handler that signalled
	// f.subs returns, so an update sent at once can reach nobody: resend.
	deadline := time.After(5 * time.Second)
	for {
		f.srv.Load().ResourceUpdated(ctx, &mcp.ResourceUpdatedNotificationParams{URI: "ui://t/app.html"})
		select {
		case u := <-updated:
			if u != "ui://t/app.html" {
				t.Fatal(u)
			}
			return
		case <-time.After(50 * time.Millisecond):
		case <-deadline:
			t.Fatal("resources/updated not relayed")
		}
	}
}

func TestUp(t *testing.T) {
	for name, d := range map[string]*time.Duration{"server": &upServerWait, "init": &upInitWait, "servers": &upServersWait, "poll": &upPoll, "settle": &upSettle, "flap": &upFlap} {
		old := *d
		t.Cleanup(func() { *d = old })
		*d = 300 * time.Millisecond
		if name == "poll" || name == "settle" {
			*d = 5 * time.Millisecond
		}
	}
	str := func(s string) *string { return &s }
	run := func(f *fake, v *vm, o options) (int, string, []string) {
		if f != nil {
			f.newMCP()
		}
		var out bytes.Buffer
		var reg []string
		code := up(context.Background(), o, v, &out, func(o options) error {
			if o.code {
				return errors.New("Codex: broken")
			}
			reg = append(reg, fmt.Sprintf("%v%v:%d", o.claude, o.desktop, o.port))
			return nil
		})
		return code, out.String(), reg
	}
	ready, okStatus := `{"state":"ready","app":"shop"}`, `{"app":"shop","mcp_servers":{"postgres":"ok (3 tools)","s3":"ok (1 tools)"}}`
	all := options{claude: true, desktop: true, code: true, port: 8910}

	f, v := startFake(t)
	f.init.Store(str(ready))
	f.status.Store(str(okStatus))
	code, out, reg := run(f, v, all)
	if code != 0 || len(reg) != 2 || reg[0] != "truefalse:8910" || reg[1] != "falsetrue:8910" {
		t.Fatalf("code=%d reg=%v\n%s", code, reg, out)
	}
	for _, want := range []string{`MCP server ready: app "shop"`, "MCP servers: postgres, s3", "Claude Code found - adding MCP server",
		"Codex found - adding MCP server", "Codex: broken", "Please ask your agent to list Trustant apps",
		"MCP server for Claude Code, Claude Desktop are available\r\n", "Interrupt with ^C", "Restart with " + restartCommand()} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	// Control-C stops the VM too: said where there is one (issue #360).
	note := "Interrupt with ^C (stops the VM too)\r\nRestart with"
	if strings.Contains(out, note) != (runtime.GOOS != "linux") {
		t.Errorf("VM note, want %v, in\n%s", runtime.GOOS != "linux", out)
	}
	if f.starts.Load() != 1 {
		t.Errorf("%d init POSTs, want 1", f.starts.Load())
	}
	// One closing block, in this order: the server, the MCP check, the
	// registrations, the URL, the MCP server, how to stop.
	last := -1
	for _, want := range []string{"✓ Trustant is running on port", "Checking the MCP server...", "✓ MCP server ready",
		"Claude Code found", "Trustant is running. Open this URL in your browser:", "    " + v.browserURL() + "\r\n",
		"MCP server for Claude Code", "Please ask your agent", "Interrupt with ^C", "Restart with"} {
		at := strings.Index(out, want)
		if at <= last {
			t.Errorf("%q is missing or out of order in\n%s", want, out)
		}
		last = at
	}
	if !strings.HasPrefix(v.browserURL(), "http://trustant.127.0.0.1.nip.io:") {
		t.Errorf("browser URL = %s", v.browserURL())
	}

	// Issue #290: connections cut once Trustant answered are tried again.
	f.drops[0].Store(2)
	f.drops[1].Store(1)
	if code, out, reg := run(f, v, all); code != 0 || len(reg) != 2 || f.drops[0].Load() >= 0 || f.drops[1].Load() >= 0 {
		t.Fatalf("flapping: code=%d reg=%v drops=%d,%d\n%s", code, reg, f.drops[0].Load(), f.drops[1].Load(), out)
	}
	f.drops[0].Store(1 << 20)
	if code, out, reg := run(f, v, all); code != 1 || len(reg) != 0 || !strings.Contains(out, "MCP server check failed") {
		t.Fatalf("down for good: code=%d reg=%v\n%s", code, reg, out)
	}
	f.drops[0].Store(0)

	// Nothing is registered when the check fails; the closing lines still come.
	for name, c := range map[string]struct{ init, status *string }{
		"init failed":  {str(`{"state":"failed","app":"shop","error":"OPENAI_KEY is not set"}`), str(okStatus)},
		"init slow":    {nil, str(okStatus)},
		"server down":  {str(ready), str(`{"app":"shop","mcp_servers":{"postgres":"exited"}}`)},
		"tool missing": {str(ready), nil},
	} {
		f.init.Store(c.init)
		f.status.Store(c.status)
		code, out, reg := run(f, v, all)
		if code != 1 || len(reg) != 0 || !strings.Contains(out, "MCP server check failed") || !strings.Contains(out, "Interrupt with ^C") ||
			!strings.Contains(out, "Trustant is running. Open this URL") || !strings.Contains(out, "MCP server not registered") {
			t.Errorf("%s: code=%d reg=%v\n%s", name, code, reg, out)
		}
	}
	if code, out, reg := run(nil, testVM(t, 1), all); code != 1 || len(reg) != 0 || !strings.Contains(out, "check failed") ||
		!strings.Contains(out, "Trustant is NOT running") || strings.Contains(out, "Trustant is running") {
		t.Errorf("unreachable: code=%d\n%s", code, out)
	}
	f.init.Store(str(ready))
	f.status.Store(str(okStatus))
	if code, out, _ := run(f, v, options{port: 8910}); code != 1 || !strings.Contains(out, "MCP server ready") || !strings.Contains(out, "not registered: no agent") {
		t.Errorf("no agent: code=%d\n%s", code, out)
	}

	o, err := parseArgs([]string{"--up", "-c"}, io.Discard)
	if err != nil || !o.up || o.registering() {
		t.Errorf("--up: %+v %v", o, err)
	}
	if _, err := parseArgs([]string{"--up", "--clean"}, io.Discard); err == nil {
		t.Error("--up --clean accepted")
	}
}

func TestClaudeBinFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix layout")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	if _, err := claudeBin(); err == nil {
		t.Error("no claude anywhere must fail")
	}
	bin := filepath.Join(home, ".local", "bin", "claude")
	os.MkdirAll(filepath.Dir(bin), 0755)
	os.WriteFile(bin, []byte("#!/bin/sh\n"), 0755)
	if got, err := claudeBin(); err != nil || got != bin {
		t.Errorf("fallback: %q %v", got, err)
	}
}

// Issue #361: `trumcp --proxy` forwards <label>.<anything> to the VM as
// <label>.miniops.me, with the browser's name in X-Forwarded-Host.
func TestProxy(t *testing.T) {
	up := http.NewServeMux()
	up.HandleFunc("/host", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s|%s|%s", r.Host, r.Header.Get("X-Forwarded-Host"), r.Header.Get("X-Forwarded-Proto"))
	})
	up.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://vite."+strings.SplitN(r.Host, ".", 2)[1]+"/next", http.StatusFound)
	})
	up.HandleFunc("/away", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.com/x", http.StatusFound)
	})
	up.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		c, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: echo\r\nConnection: Upgrade\r\n\r\n")
		rw.Flush()
		io.Copy(c, rw)
	})
	upstream := httptest.NewServer(up)
	defer upstream.Close()
	port := upstream.Listener.Addr().(*net.TCPAddr).Port
	v := testVM(t, port)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveProxy(ctx, v, ln) }()
	addr := ln.Addr().String()
	_, lport, _ := net.SplitHostPort(addr)

	get := func(host, path string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", "http://"+addr+path, nil)
		req.Host = host
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp, string(body)
	}
	suffix := ".miniops.me:" + strconv.Itoa(port)
	for host, label := range map[string]string{
		"trustant.127.0.0.1.nip.io:" + lport: "trustant",
		"vite.127.0.0.1.nip.io:" + lport:     "vite",
		"MyApp.example.com":                  "myapp",
		"truacp.miniops.me:" + lport:         "truacp",
	} {
		if _, body := get(host, "/host"); body != label+suffix+"|"+host+"|http" {
			t.Errorf("%s: upstream saw %q", host, body)
		}
	}
	// A bare name or an IP has no label: redirected to the trustant one.
	for _, host := range []string{"localhost:" + lport, "127.0.0.1:" + lport, "[::1]:" + lport} {
		resp, _ := get(host, "/host?a=1")
		if want := "http://trustant.127.0.0.1.nip.io:" + lport + "/host?a=1"; resp.StatusCode != http.StatusTemporaryRedirect || resp.Header.Get("Location") != want {
			t.Errorf("%s: %d Location %q, want 307 %q", host, resp.StatusCode, resp.Header.Get("Location"), want)
		}
	}

	// A redirect to a miniops.me name comes back on the browser's domain.
	from := "trustant.127.0.0.1.nip.io:" + lport
	if resp, _ := get(from, "/redirect"); resp.Header.Get("Location") != "http://vite.127.0.0.1.nip.io:"+lport+"/next" {
		t.Errorf("Location = %q", resp.Header.Get("Location"))
	}
	if resp, _ := get(from, "/away"); resp.Header.Get("Location") != "https://example.com/x" {
		t.Errorf("foreign Location = %q", resp.Header.Get("Location"))
	}
	if got := browserLocation("http://trustant.miniops.me/x", "127.0.0.1:8910"); got != "http://trustant.miniops.me/x" {
		t.Errorf("Location for an IP host = %q", got)
	}

	// A WebSocket upgrade passes through, both ways.
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(c, "GET /ws HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n", from)
	buf := make([]byte, 512)
	n, _ := c.Read(buf)
	if !strings.HasPrefix(string(buf[:n]), "HTTP/1.1 101") {
		t.Fatalf("upgrade answered %q", buf[:n])
	}
	c.Write([]byte("ping"))
	if _, err := io.ReadFull(c, buf[:4]); err != nil || string(buf[:4]) != "ping" {
		t.Errorf("echo through the upgrade: %q %v", buf[:4], err)
	}

	// The proxy listens, so the URL to open is the local one.
	pv := testVM(t, ln.Addr().(*net.TCPAddr).Port)
	os.WriteFile(filepath.Join(pv.dir, "current.ip"), []byte("192.0.2.1\n"), 0644)
	if got := pv.browserURL(); got != "http://trustant.127.0.0.1.nip.io:"+lport+"/" {
		t.Errorf("browser URL with the proxy = %s", got)
	}

	// The VM down: 502 with a text that says so.
	upstream.Close()
	if resp, body := get(from, "/host"); resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, "port") {
		t.Errorf("VM down: %d %q", resp.StatusCode, body)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("serveProxy: %v", err)
	}
	if pv.local() {
		t.Error("the proxy still listens after its context ended")
	}
}

// stdout runs f and returns what it printed on os.Stdout.
func stdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stdout
	os.Stdout = w
	out := make(chan string)
	go func() { b, _ := io.ReadAll(r); out <- string(b) }()
	func() {
		defer func() { os.Stdout = saved; w.Close() }()
		f()
	}()
	return <-out
}
