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
	"log"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	connectTimeout = 15 * time.Second
	initialWait    = 5 * time.Second
	maxFailures    = 3
	rejectedCode   = -32005 // the SDK's "rejected by transport": a failed POST, not a reply
	initPath       = "/api/v1/init"
	statusTool     = "trustant_status"

	offlineInstructions = `Trustant hosts full-stack OpenServerless apps and controls them for you.
Its VM was NOT ACTIVE when this session started. Before anything else call trustant_status; if it is
still not available, warn the user and recommend to start the VM with the command it gives. This
server stays active and reconnects by itself. Once it is up, read the resources trustant://instructions/openserverless and
trustant://instructions/contract before writing code.`
)

// localNote opens the instructions so the model can tell this server from the
// Trustant cloud connector (try.trustant.ai), which exposes the same tools.
const localNote = `This is trumcp, the user's LOCAL Trustant: their own Trustant VM on this machine, not
the Trustant cloud connector (try.trustant.ai). When the user says "local" or "trumcp", use these tools.

`

var retryInterval = 10 * time.Second // test seam

// progressGrace is how long a finished call still relays its progress.
const progressGrace = 2 * time.Second

// bridge mirrors Trustant's MCP server on the stdio one.
type bridge struct {
	v *vm

	initialized bool        // only maintain touches it
	failing     int         // only maintain: its failed attempts in a row
	told        bool        // only maintain: the client was told the VM is away
	logs        atomic.Bool // the client asked for log notifications

	server *mcp.Server

	connMu   sync.Mutex // one connect at a time; guards failures
	failures int
	mu       sync.Mutex
	sess     *mcp.ClientSession
	sessIP   string
	instr    string

	mirrorMu  sync.Mutex // guards the maps below
	tools     map[string]*mcp.Tool
	prompts   map[string]*mcp.Prompt
	resources map[string]*mcp.Resource
	templates map[string]*mcp.ResourceTemplate

	subMu sync.Mutex
	subs  map[string]bool // resources the client subscribed to

	progressID atomic.Int64
	progress   sync.Map // upstream token -> func(*mcp.ProgressNotificationParams)
	refresh    chan struct{}
}

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func serve(ctx context.Context, v *vm) error {
	return serveOn(ctx, v, &mcp.StdioTransport{})
}

func serveOn(ctx context.Context, v *vm, t mcp.Transport) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	b := &bridge{
		v: v, refresh: make(chan struct{}, 1), subs: map[string]bool{},
		tools: map[string]*mcp.Tool{}, prompts: map[string]*mcp.Prompt{},
		resources: map[string]*mcp.Resource{}, templates: map[string]*mcp.ResourceTemplate{},
	}
	defer b.drop(nil)

	// A first, bounded attempt, so that initialize carries the real
	// instructions and tools; then go on offline and retry in the background.
	first := make(chan error, 1)
	go func() {
		_, err := b.session(ctx)
		first <- err
	}()
	var err error
	select {
	case err = <-first:
	case <-time.After(initialWait):
		err = errors.New("Trustant is slow to answer, retrying")
	case <-ctx.Done():
		return ctx.Err()
	}
	if err != nil {
		log.Print(err)
	}
	b.mu.Lock()
	instr := b.instr
	b.mu.Unlock()
	if instr == "" {
		instr = offlineInstructions
	}
	b.newServer(instr)
	b.mirrorTools(b.loadCache(), false)
	if s := b.live(); s != nil {
		b.mirror(ctx, s)
	}
	go b.maintain(ctx)
	return b.server.Run(ctx, t)
}

func (b *bridge) newServer(instructions string) {
	caps := &mcp.ServerCapabilities{
		Tools:     &mcp.ToolCapabilities{ListChanged: true},
		Prompts:   &mcp.PromptCapabilities{ListChanged: true},
		Resources: &mcp.ResourceCapabilities{ListChanged: true, Subscribe: true},
		Logging:   &mcp.LoggingCapabilities{},
	}
	b.server = mcp.NewServer(&mcp.Implementation{Name: serverName, Title: "Trustant Local", Version: "1.0.0", Icons: serverIcons()},
		&mcp.ServerOptions{Instructions: localNote + instructions, Capabilities: caps, Logger: quietLogger(),
			SubscribeHandler: b.subscribe, UnsubscribeHandler: b.unsubscribe})
	b.server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if method == "logging/setLevel" && err == nil {
				b.logs.Store(true)
			}
			return res, err
		}
	})
	b.server.AddTool(&mcp.Tool{
		Name:        statusTool,
		Description: "Whether the Trustant VM is available (and what to do if not), and the state of the current app's initialization.",
		InputSchema: map[string]any{"type": "object"},
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, b.status)
}

func (b *bridge) status(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	out := map[string]any{"url": b.v.base(), "available": true}
	if ip, err := b.v.ip(); err == nil {
		out["vm"] = ip + ":" + strconv.Itoa(b.v.port)
	}
	_, err := b.session(ctx)
	if err == nil {
		if code, body, e := b.v.authed(ctx, http.MethodGet, initPath); e == nil && code == http.StatusOK && json.Valid(body) {
			out["init"] = json.RawMessage(body)
		}
	}
	if err != nil {
		out["available"], out["error"] = false, err.Error()
		var u *unavailable
		if errors.As(err, &u) && u.action != "" {
			out["error"], out["action"] = u.msg, u.action
		}
	}
	data, _ := json.MarshalIndent(out, "", "  ")
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}, nil
}

// --- Upstream session ---------------------------------------------------------

func (b *bridge) live() *mcp.ClientSession {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sess
}

// drop forgets s (any session when nil) and closes it.
func (b *bridge) drop(s *mcp.ClientSession) {
	b.mu.Lock()
	cur := b.sess
	if cur == nil || (s != nil && s != cur) {
		b.mu.Unlock()
		return
	}
	b.sess = nil
	b.mu.Unlock()
	b.v.http.CloseIdleConnections()
	go cur.Close() // it sends a DELETE, which can hang on a dead VM
}

// session returns a live upstream session, connecting when needed. It checks
// the VM first, so an unreachable one is reported in seconds.
func (b *bridge) session(ctx context.Context) (*mcp.ClientSession, error) {
	b.connMu.Lock()
	defer b.connMu.Unlock()
	if err := b.v.check(ctx); err != nil {
		// One slow check or a cancelled caller must not cut the other calls in
		// flight; a VM that stays away must not leave them hanging.
		if ctx.Err() == nil {
			if b.failures++; b.failures >= maxFailures {
				b.drop(nil)
			}
		}
		return nil, err
	}
	b.failures = 0
	ip, err := b.v.ip()
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	s, sameIP := b.sess, b.sessIP == ip
	b.mu.Unlock()
	if s != nil && sameIP {
		return s, nil
	}
	b.drop(nil)

	client := mcp.NewClient(&mcp.Implementation{Name: "trumcp", Version: "1.0.0"}, &mcp.ClientOptions{
		Logger:                      quietLogger(),
		Capabilities:                &mcp.ClientCapabilities{},
		ToolListChangedHandler:      func(context.Context, *mcp.ToolListChangedRequest) { b.askRefresh() },
		PromptListChangedHandler:    func(context.Context, *mcp.PromptListChangedRequest) { b.askRefresh() },
		ResourceListChangedHandler:  func(context.Context, *mcp.ResourceListChangedRequest) { b.askRefresh() },
		ProgressNotificationHandler: b.onProgress,
		ResourceUpdatedHandler:      b.onResourceUpdated,
	})
	// The timeout bounds the handshake only: the session must outlive it.
	cctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	timer := time.AfterFunc(connectTimeout, cancel)
	s, err = client.Connect(cctx, &mcp.StreamableClientTransport{
		Endpoint:   b.v.base() + "/mcp",
		HTTPClient: &http.Client{Transport: authTransport{b.v}},
	}, nil)
	if !timer.Stop() && err == nil {
		s.Close()
		err = context.DeadlineExceeded
	}
	if err != nil {
		cancel()
		return nil, asUnavailable(err)
	}
	b.mu.Lock()
	b.sess, b.sessIP = s, ip
	if r := s.InitializeResult(); r != nil && r.Instructions != "" {
		b.instr = r.Instructions
	}
	b.mu.Unlock()
	go b.resubscribe(s)
	go func() {
		s.Wait()
		cancel()
		b.drop(s)
	}()
	b.askRefresh()
	return s, nil
}

// --- Resource subscriptions (the app view's resources/updated) -----------------

func (b *bridge) subscribe(ctx context.Context, req *mcp.SubscribeRequest) error {
	b.subMu.Lock()
	b.subs[req.Params.URI] = true
	b.subMu.Unlock()
	if s := b.live(); s != nil {
		if err := s.Subscribe(ctx, &mcp.SubscribeParams{URI: req.Params.URI}); err != nil {
			log.Printf("subscribing to %s: %v", req.Params.URI, err)
		}
	}
	return nil
}

func (b *bridge) unsubscribe(ctx context.Context, req *mcp.UnsubscribeRequest) error {
	b.subMu.Lock()
	delete(b.subs, req.Params.URI)
	b.subMu.Unlock()
	if s := b.live(); s != nil {
		s.Unsubscribe(ctx, &mcp.UnsubscribeParams{URI: req.Params.URI})
	}
	return nil
}

// resubscribe renews the client's subscriptions on a new upstream session.
func (b *bridge) resubscribe(s *mcp.ClientSession) {
	b.subMu.Lock()
	uris := make([]string, 0, len(b.subs))
	for u := range b.subs {
		uris = append(uris, u)
	}
	b.subMu.Unlock()
	for _, u := range uris {
		ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
		if err := s.Subscribe(ctx, &mcp.SubscribeParams{URI: u}); err != nil {
			log.Printf("subscribing to %s: %v", u, err)
		}
		cancel()
	}
}

func (b *bridge) onResourceUpdated(ctx context.Context, req *mcp.ResourceUpdatedNotificationRequest) {
	if srv := b.server; srv != nil && req.Params != nil {
		srv.ResourceUpdated(ctx, &mcp.ResourceUpdatedNotificationParams{URI: req.Params.URI})
	}
}

func (b *bridge) askRefresh() {
	select {
	case b.refresh <- struct{}{}:
	default:
	}
}

// maintain reconnects when the VM comes back and refreshes the mirror.
func (b *bridge) maintain(ctx context.Context) {
	tick := time.NewTicker(retryInterval)
	defer tick.Stop()
	b.startInit(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			_, err := b.session(ctx)
			b.tell(ctx, err)
			b.startInit(ctx)
		case <-b.refresh:
			if s := b.live(); s != nil {
				b.mirror(ctx, s)
			}
		}
	}
}

// tell warns the client once when the VM goes away, and once when it is back
// (issue #371). One failure may be a restart of the server: two in a row count.
// Log notifications reach only a client that set a level, and it may not show
// them: the error of a tool call remains the warning that always arrives.
func (b *bridge) tell(ctx context.Context, err error) {
	if err == nil {
		b.failing = 0
	} else {
		b.failing++
	}
	away := b.failing >= 2
	if ctx.Err() != nil || !b.logs.Load() || away == b.told || (err != nil && !away) {
		return
	}
	b.told = away
	p := &mcp.LoggingMessageParams{Logger: "trumcp", Level: "info", Data: "Trustant is available again"}
	if away {
		p.Level, p.Data = "warning", err.Error()
	}
	for s := range b.server.Sessions() {
		s.Log(ctx, p)
	}
}

// startInit asks Trustant, once per process, to prepare the current app (POST
// /api/v1/init). It is repeated only until Trustant takes it.
func (b *bridge) startInit(ctx context.Context) {
	if b.initialized || b.live() == nil {
		return
	}
	code, _, err := b.v.authed(ctx, http.MethodPost, initPath)
	if err != nil || code == http.StatusUnauthorized || code >= 500 {
		return
	}
	b.initialized = true
	if code >= 400 {
		log.Printf("this Trustant cannot initialize the current app (HTTP %d)", code)
	}
}

// forward runs one upstream request. It is retried only when the server
// certainly did not process it: tools such as app_publish are not idempotent.
func forward[R any](ctx context.Context, b *bridge, call func(*mcp.ClientSession) (R, error)) (R, error) {
	var zero R
	for attempt := 0; ; attempt++ {
		s, err := b.session(ctx)
		if err != nil {
			return zero, err
		}
		res, err := call(s)
		if err == nil {
			return res, nil
		}
		var wire *jsonrpc.Error
		if ctx.Err() != nil || (errors.As(err, &wire) && wire.Code != rejectedCode && !errors.Is(err, mcp.ErrSessionMissing)) {
			return zero, err
		}
		if errors.Is(err, mcp.ErrSessionMissing) || errors.Is(err, mcp.ErrConnectionClosed) {
			b.drop(s)
		}
		if (errors.Is(err, mcp.ErrSessionMissing) || neverSent(err)) && attempt == 0 {
			continue
		}
		var u *unavailable
		if errors.As(err, &u) && !u.reached {
			return zero, u
		}
		return zero, &unavailable{msg: fmt.Sprintf("the connection to Trustant was lost during the request, which may or may not have completed: %v", err), reached: true}
	}
}

// neverSent reports a call the SDK refused before writing it, because the
// session was already closing (Trustant restarted and the SDK noticed first).
// The SDK does not export that error, only its text.
func neverSent(err error) bool {
	return errors.Is(err, mcp.ErrConnectionClosed) && strings.Contains(err.Error(), "client is closing")
}

// --- Mirror -------------------------------------------------------------------

func (b *bridge) mirror(ctx context.Context, s *mcp.ClientSession) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var tools []*mcp.Tool
	for t, err := range s.Tools(ctx, nil) {
		if err != nil {
			log.Printf("listing tools: %v", err)
			return
		}
		tools = append(tools, t)
	}
	b.mirrorTools(tools, true)
	b.saveCache(tools)

	var prompts []*mcp.Prompt
	for p, err := range s.Prompts(ctx, nil) {
		if err != nil {
			log.Printf("listing prompts: %v", err)
			return
		}
		prompts = append(prompts, p)
	}
	var resources []*mcp.Resource
	for r, err := range s.Resources(ctx, nil) {
		if err != nil {
			log.Printf("listing resources: %v", err)
			return
		}
		resources = append(resources, r)
	}
	var templates []*mcp.ResourceTemplate
	for t, err := range s.ResourceTemplates(ctx, nil) {
		if err != nil {
			log.Printf("listing resource templates: %v", err)
			return
		}
		templates = append(templates, t)
	}
	b.mirrorMu.Lock()
	defer b.mirrorMu.Unlock()
	syncMap(b.prompts, prompts, func(p *mcp.Prompt) string { return p.Name }, b.server.RemovePrompts, func(p *mcp.Prompt) {
		b.server.AddPrompt(p, func(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			return forward(ctx, b, func(s *mcp.ClientSession) (*mcp.GetPromptResult, error) {
				return s.GetPrompt(ctx, &mcp.GetPromptParams{Name: req.Params.Name, Arguments: req.Params.Arguments})
			})
		})
	})
	syncMap(b.resources, resources, func(r *mcp.Resource) string { return r.URI }, b.server.RemoveResources, func(r *mcp.Resource) {
		b.server.AddResource(r, b.readResource)
	})
	syncMap(b.templates, templates, func(t *mcp.ResourceTemplate) string { return t.URITemplate }, b.server.RemoveResourceTemplates, func(t *mcp.ResourceTemplate) {
		b.server.AddResourceTemplate(t, b.readResource)
	})
}

// syncMap makes have equal to want, adding only what changed.
func syncMap[T any](have map[string]*T, want []*T, key func(*T) string, remove func(...string), add func(*T)) {
	seen := map[string]bool{}
	for _, t := range want {
		k := key(t)
		seen[k] = true
		if old, ok := have[k]; ok && reflect.DeepEqual(old, t) {
			continue
		}
		have[k] = t
		safely(k, func() { add(t) })
	}
	for k := range have {
		if !seen[k] {
			delete(have, k)
			remove(k)
		}
	}
}

// safely keeps an entry the SDK refuses (it panics) from killing the bridge.
func safely(name string, f func()) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("skipping %s: %v", name, r)
		}
	}()
	f()
}

func (b *bridge) mirrorTools(tools []*mcp.Tool, live bool) {
	b.mirrorMu.Lock()
	defer b.mirrorMu.Unlock()
	want := tools[:0:0]
	for _, t := range tools {
		if t != nil && t.Name != statusTool {
			want = append(want, t)
		}
	}
	if !live && len(want) == 0 {
		return
	}
	syncMap(b.tools, want, func(t *mcp.Tool) string { return t.Name }, b.server.RemoveTools, func(t *mcp.Tool) {
		b.server.AddTool(t, b.callTool)
	})
}

func (b *bridge) callTool(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	params := &mcp.CallToolParams{Name: req.Params.Name}
	if len(req.Params.Arguments) > 0 {
		params.Arguments = req.Params.Arguments
	}
	if tok := req.Params.GetProgressToken(); tok != nil {
		id := "p" + strconv.FormatInt(b.progressID.Add(1), 10)
		params.SetProgressToken(id)
		b.progress.Store(id, func(p *mcp.ProgressNotificationParams) {
			q := *p
			q.ProgressToken = tok
			req.Session.NotifyProgress(context.WithoutCancel(ctx), &q)
		})
		// Not at once: the SDK delivers notifications on their own goroutine,
		// so the last progress of a call can arrive just after its result.
		defer time.AfterFunc(progressGrace, func() { b.progress.Delete(id) })
	}
	res, err := forward(ctx, b, func(s *mcp.ClientSession) (*mcp.CallToolResult, error) {
		return s.CallTool(ctx, params)
	})
	var u *unavailable
	if errors.As(err, &u) {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: u.Error()}}}, nil
	}
	return res, err
}

func (b *bridge) onProgress(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
	if id, ok := req.Params.ProgressToken.(string); ok {
		if f, ok := b.progress.Load(id); ok {
			f.(func(*mcp.ProgressNotificationParams))(req.Params)
		}
	}
}

func (b *bridge) readResource(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	return forward(ctx, b, func(s *mcp.ClientSession) (*mcp.ReadResourceResult, error) {
		return s.ReadResource(ctx, &mcp.ReadResourceParams{URI: req.Params.URI})
	})
}

// --- Offline tool list (metadata only) ----------------------------------------

func (b *bridge) cachePath() string { return filepath.Join(b.v.dir, "mcp-tools-client.json") }

func (b *bridge) loadCache() []*mcp.Tool {
	data, err := os.ReadFile(b.cachePath())
	if err != nil {
		return nil
	}
	var tools []*mcp.Tool
	if err := json.Unmarshal(data, &tools); err != nil {
		log.Printf("ignoring %s: %v", b.cachePath(), err)
		return nil
	}
	return tools
}

func (b *bridge) saveCache(tools []*mcp.Tool) {
	data, err := json.Marshal(tools)
	if err == nil {
		err = writeAtomic(b.cachePath(), data, 0600)
	}
	if err != nil {
		log.Printf("saving the tool list: %v", err)
	}
}
