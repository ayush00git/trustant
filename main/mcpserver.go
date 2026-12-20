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

// mcpserver.go is the Trustant MCP entry point (spec/22-mcpserver.md): an MCP
// server at /mcp on the trustant.<domain> host through which an external agent
// builds the current app (mcpapps.go): it edits its files (functions are deployed on write,
// mcpdeploy.go), shows its frontend as an MCP App (mcpapp.go), uses the app's
// own MCP servers through proxies (mcpproxy.go), and reads the OpenServerless
// build instructions. No TruACP, Pi or Vite runs for it (mcpinit.go).
//
// app_save and app_publish drive the existing /api handlers in process, so the
// MCP surface and the web UI share one implementation and cannot drift.

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ---------------------------------------------------------------------------
// Token
// ---------------------------------------------------------------------------

// mcpTokenFileName is the server-side copy of the bearer token, in the
// workspace root. trumcp owns the value (it generates it on the client
// and PUTs it to /api/v1/token); the server only stores it.
const mcpTokenFileName = "token.mcp"

// mcpTokenPattern bounds what PUT /api/v1/token accepts: long enough to be a
// real secret, and limited to characters that survive a shell, a header and a
// TOML/JSON string without quoting.
var mcpTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{32,256}$`)

type mcpTokenStore struct {
	mu    sync.Mutex
	path  string // test override; empty means $WORKSPACE_DIR/token.mcp
	token string
	mtime time.Time
}

var mcpTokens = &mcpTokenStore{}

func (s *mcpTokenStore) filePath() string {
	if s.path != "" {
		return s.path
	}
	return filepath.Join(WorkspaceDir, mcpTokenFileName)
}

// current returns the active token. The file is re-read when its mtime
// changes, so an installer or a manual edit takes effect without a restart.
// With no file (or an empty one) a random token is generated and stored, so
// /mcp is never open: it stays unusable until a client PUTs its own value.
func (s *mcpTokenStore) current() (string, error) {
	if hosted.Enabled {
		return hosted.Token, nil // the gateway owns it
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.filePath()
	if info, err := os.Stat(p); err == nil {
		if s.token != "" && info.ModTime().Equal(s.mtime) {
			return s.token, nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return "", err
		}
		if tok := strings.TrimSpace(string(data)); tok != "" {
			s.token, s.mtime = tok, info.ModTime()
			return tok, nil
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	tok, err := randomToken(rand.Reader, 32)
	if err != nil {
		return "", err
	}
	if err := s.writeLocked(tok); err != nil {
		return "", err
	}
	return tok, nil
}

func (s *mcpTokenStore) set(tok string) error {
	if !mcpTokenPattern.MatchString(tok) {
		return errors.New("token must be 32-256 characters of [A-Za-z0-9_-]")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeLocked(tok)
}

func (s *mcpTokenStore) writeLocked(tok string) error {
	p := s.filePath()
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".token.mcp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(tok + "\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return err
	}
	info, err := os.Stat(p)
	if err != nil {
		return err
	}
	s.token, s.mtime = tok, info.ModTime()
	return nil
}

func mcpTokenFingerprint(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])[:8]
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func validMCPBearer(r *http.Request) bool {
	want, err := mcpTokens.current()
	got := bearerToken(r)
	return err == nil && got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// requestBaseURL is scheme://host of the request as the client addressed it.
func requestBaseURL(r *http.Request) string {
	scheme := "http"
	if requestIsHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// handleMCPToken serves /api/v1/token.
//
//   - GET never returns the token, only whether one is set, its fingerprint
//     and the MCP URL (for the Configure page).
//   - PUT {"token": "..."} replaces it and closes every MCP session.
//
// /api/v1/token is public in the auth middleware because trumcp cannot
// hold a browser session. With local auth disabled (the default) it is as open
// as every other trustant.<domain> API. With local auth enabled a PUT needs
// either a UI session with a valid CSRF header, or the current token as bearer
// (trumcp sends it).
func handleMCPToken(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		tok, err := mcpTokens.current()
		if err != nil {
			writeJSONStatus(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSONStatus(w, http.StatusOK, map[string]any{
			"set":         true,
			"url":         requestBaseURL(r) + "/mcp",
			"fingerprint": mcpTokenFingerprint(tok),
		})
	case http.MethodPut:
		if !mcpTokenPutAllowed(r) {
			writeJSONStatus(w, http.StatusUnauthorized, map[string]any{"error": "authentication required: log in to the UI or send the current token as bearer"})
			return
		}
		var req struct {
			Token string `json:"token"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
			return
		}
		if err := mcpTokens.set(strings.TrimSpace(req.Token)); err != nil {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		closeMCPSessions()
		writeJSONStatus(w, http.StatusOK, map[string]any{"ok": true})
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// appAuth is the auth manager main() installed; nil in tests.
var appAuth *authManager

func mcpTokenPutAllowed(r *http.Request) bool {
	if appAuth == nil || !appAuth.enabled {
		return true
	}
	if validMCPBearer(r) {
		return true
	}
	session := appAuth.requestSession(r)
	return session != nil && appAuth.validCSRFRequest(r, session)
}

func writeJSONStatus(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(payload)
}

// ---------------------------------------------------------------------------
// /mcp endpoint
// ---------------------------------------------------------------------------

var (
	mcpServerOnce sync.Once
	mcpServer     *mcp.Server
	mcpHTTP       http.Handler
	// mcpBase is scheme://host of the latest authenticated /mcp request: the
	// in-process API calls and the app URLs are built against it.
	mcpBase atomic.Value
)

func trustantMCPServer() (*mcp.Server, http.Handler) {
	mcpServerOnce.Do(func() {
		mcpServer = newTrustantMCPServer()
		mcpHTTP = mcp.NewStreamableHTTPHandler(
			func(*http.Request) *mcp.Server { return mcpServer },
			// The bearer check in handleMCP already defeats DNS rebinding (a
			// rebinding page cannot know the token), and the default protection
			// would refuse a trustant.127.0.0.1.nip.io client on WSL.
			&mcp.StreamableHTTPOptions{DisableLocalhostProtection: true},
		)
	})
	return mcpServer, mcpHTTP
}

func closeMCPSessions() {
	if mcpServer == nil {
		return
	}
	for ss := range mcpServer.Sessions() {
		ss.Close()
	}
}

func handleMCP(w http.ResponseWriter, r *http.Request) {
	if !validMCPBearer(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="trustant"`)
		writeJSONStatus(w, http.StatusUnauthorized, map[string]any{"error": "missing or invalid bearer token (see trumcp)"})
		return
	}
	mcpBase.Store(requestBaseURL(r))
	_, handler := trustantMCPServer()
	mcpProxies.maybeSync()
	handler.ServeHTTP(w, r)
}

func currentMCPBase() string {
	if v, ok := mcpBase.Load().(string); ok && v != "" {
		return v
	}
	return "http://trustant.127.0.0.1.nip.io:8910"
}

// ---------------------------------------------------------------------------
// Server definition
// ---------------------------------------------------------------------------

const mcpIntro = `Trustant hosts full-stack OpenServerless apps. Through this server you build one app at a time, the
current app, in its Trustant workbench: mcpapp (created the first time) unless the user chose another one.
app_status shows it. To work on another app, call apps_list: it shows the user a view where they pick an app
or create a new one from a starter or a template (app_select / app_create do the same directly). The app is
prepared when the agent starts and when it changes (checked out, logged in, tools installed): the first
tool call waits for that.
`

const mcpIntroHosted = `Trustant hosts full-stack OpenServerless apps. Through this server you build the user's one app, in its
Trustant workbench. app_status shows it. There are no other apps and none can be created. The app is prepared
when the agent starts (checked out, logged in, tools installed): the first tool call waits for that.
`

const mcpBody = `
Layout: packages/<pkg>/<name>.<ext> or packages/<pkg>/<name>/ are the functions (OpenServerless actions),
src/ is the React frontend.

Every app that keeps data MUST have a backend; never build it as a frontend alone:
- First create the backend API functions (public actions in package v1, openserverless__action_new), then the
  frontend that calls them with fetch("/api/my/v1/<name>").
- Use PostgreSQL (openserverless__action_add_postgresql), never the browser's internal database (IndexedDB),
  for everything the user creates or edits: tasks, notes, orders. Create the tables in a setup action.
- Use Redis (openserverless__action_add_redis) through a function, never localStorage or sessionStorage, for
  preferences, drafts, cached values and sessions. Only the opaque login token stays in the browser.
- Data that belongs to one user needs a login: without it all visitors share the same data.
- Skip the backend only when the user explicitly asks for an app without one.

- Edit with files_list / files_read / files_write / files_delete / files_search.
- Writing a function deploys it at once (ops ide deploy packages/<pkg>/<name>) and the result gives its URL
  $OPS_HOST/api/my/<pkg>/<name>; a failed deploy is an error with the output. Use deploy:false while writing
  several files of one function, then action_deploy. action_list shows the functions, action_invoke tests one.
- The user sees the app in one Trustant view with the tabs APP ENV API SQL CACHE VECTORDB WEB DATA CODE;
  each view tool opens it on its own tab: app_show (APP), db_postgres, db_redis, db_milvus,
  bucket_web, bucket_data (the data tabs), app_api (API, where the user calls the functions),
  app_code (CODE, the app's files) and app_env (ENV, where the user edits the environment variables: you
  get their names, never their values; saving there redeploys the functions).
- Call app_show after every change to the frontend (src/, package.json, ...): it bundles the frontend into one
  page and shows it to the user in the APP tab. The page's fetch() to /api/my/... goes through Trustant to the
  deployed functions (app_fetch).
- Frontend quality is a primary goal: own the design (tokens, layout, type, color, motion), build responsive,
  accessible screens with complete states, add npm packages to package.json when useful (app_show installs
  them), and use app_show to inspect the result visually and refine it (see "Frontend Design And Quality" in
  trustant://instructions/openserverless).
- The app's own MCP servers are proxied as <server>__<tool> (postgres__*, redis__*, s3__*, ...).
- Create a function with openserverless__action_new, then connect it to a service with
  openserverless__action_add_postgresql, openserverless__action_add_redis, openserverless__action_add_s3,
  openserverless__action_add_milvus or openserverless__action_add_secret. The instructions and skills call
  them action-new, action-add-postgresql, ...: they are the same tools.
- db_postgres, db_redis, db_milvus, bucket_web and bucket_data show the user an interactive browser of the
  app's data (database, keys, collections, the web and data buckets); call one when the user wants to look at
  or check their data.
`

const mcpPublishing = `- app_save commits the work. app_publish opens the PUBLISH tab of the view, where the user installs the license,
  creates the app on the licensed host or enters a production apihost, and publishes; never ask the user
  for a license, token or password in the conversation. publish_status reports the outcome.
`

const mcpPublishingHosted = `- app_save commits the work. app_publish puts the app online and returns its public URL; until then the
  frontend is visible only through app_show. It makes the app public: call it when the user asks to publish.
  If it answers state "running", call publish_status for the URL.
`

// mcpWalkthrough answers the first question Claude proposes once the
// connector is added ("I have the Trustant plugin. Please walk me through
// what it can do."): show the app, then invite the user to build theirs.
const mcpWalkthrough = `
When the user asks what Trustant can do, or to be walked through it: first call app_show, so they see the
live preview of the current app in the APP tab. Then explain in a few lines what you can do with it: build
the React frontend and the backend functions, store data (PostgreSQL, Redis, vector search, files), show
every change live, browse the data in the other tabs, save and publish. End by inviting them to build the
app they want: "Describe the app you want, and I will build it here, step by step."
`

const mcpReadFirst = `
Before writing code read the resources trustant://instructions/openserverless and
trustant://instructions/contract (or use the build_fullstack_app prompt): they are the rules
every Trustant app must follow. trustant://app/agents is the current app's AGENTS.md.`

// mcpServerIcons is the Trustant logo, as a data URI, that agents show next
// to the server.
func mcpServerIcons() []mcp.Icon {
	png, err := embeddedWeb.ReadFile("web/trustant-logo-small.png")
	if err != nil {
		return nil
	}
	return []mcp.Icon{{Source: "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), MIMEType: "image/png", Sizes: []string{"50x50"}}}
}

// mcpInstructions is the server's instructions, in the mode it runs in.
func mcpInstructions() string {
	if hosted.Enabled {
		return mcpIntroHosted + hostedRemovalText() + "\n" + mcpBody + mcpPublishingHosted + mcpWalkthrough + mcpReadFirst
	}
	return mcpIntro + mcpBody + mcpPublishing + mcpWalkthrough + mcpReadFirst
}

func newTrustantMCPServer() *mcp.Server {
	version := appVersion
	if version == "" {
		version = "dev"
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "trustant", Title: "Trustant", Version: version, Icons: mcpServerIcons()},
		&mcp.ServerOptions{Instructions: mcpInstructions(), SubscribeHandler: mcpAppSubscribe, UnsubscribeHandler: mcpAppUnsubscribe})
	registerMCPLifecycleTools(s)
	registerMCPFileTools(s)
	registerMCPActionTools(s)
	registerMCPResources(s)
	registerMCPAppTools(s)
	if hosted.Enabled {
		registerHostedPublishTools(s)
	} else {
		registerMCPAppsTools(s)
		registerMCPPublishTools(s)
		registerMCPPushTools(s)
	}
	registerMCPBrowseTools(s)
	registerMCPWorkbenchView(s)
	registerMCPEnvTools(s)
	return s
}

// ---------------------------------------------------------------------------
// In-process API calls
// ---------------------------------------------------------------------------

// mcpAPIResult is what an in-process /api call produced. For a streaming
// endpoint Body is the terminal done/error payload and Output the command
// output lines it emitted.
type mcpAPIResult struct {
	Status int
	Body   json.RawMessage
	Output []string
}

// mcpAPIHandler serves the in-process /api calls; main() registers every
// route on http.DefaultServeMux. Tests substitute their own mux.
var mcpAPIHandler http.Handler = http.DefaultServeMux

// mcpOutputLimit keeps a long launch from flooding the agent's context.
const mcpOutputLimit = 200

// callAPI runs method path against http.DefaultServeMux in process, with the
// Host of the MCP client so handlers build the same URLs the UI would see. The
// auth middleware wraps the mux, not the handlers, so it is not re-applied:
// the caller already passed the bearer check. stream asks the handler for
// server-sent events, which are relayed as MCP progress notifications.
func callAPI(ctx context.Context, req *mcp.CallToolRequest, method, path string, body any, stream bool) (*mcpAPIResult, error) {
	return callAPIHooked(ctx, req, method, path, body, stream, nil)
}

// apiHooks receive a streaming call's progress and output as they happen
// (the publish view's background jobs).
type apiHooks struct {
	progress func(stage, total float64, message string)
	output   func(line string)
}

func callAPIHooked(ctx context.Context, req *mcp.CallToolRequest, method, path string, body any, stream bool, hooks *apiHooks) (*mcpAPIResult, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	base := currentMCPBase()
	httpReq, err := http.NewRequestWithContext(ctx, method, base+path, reader)
	if err != nil {
		return nil, err
	}
	if u, err := url.Parse(base); err == nil {
		httpReq.Host = u.Host
	}
	if body != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	if stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	}
	rec := newMCPEventRecorder(ctx, req)
	rec.hooks = hooks
	mcpAPIHandler.ServeHTTP(rec, httpReq)
	return rec.result(), nil
}

// mcpEventRecorder is an http.ResponseWriter that understands the progress
// SSE format of progress.go ("event: X\ndata: Y\n\n"). progress events become
// MCP progress notifications, output lines are kept (bounded), and the
// done/error event is the result. A non-SSE response is kept verbatim.
type mcpEventRecorder struct {
	ctx     context.Context
	req     *mcp.CallToolRequest
	header  http.Header
	status  int
	buf     bytes.Buffer
	pending bytes.Buffer
	sse     bool
	final   []byte
	output  []string
	step    float64
	hooks   *apiHooks
}

func newMCPEventRecorder(ctx context.Context, req *mcp.CallToolRequest) *mcpEventRecorder {
	return &mcpEventRecorder{ctx: ctx, req: req, header: http.Header{}}
}

func (e *mcpEventRecorder) Header() http.Header { return e.header }
func (e *mcpEventRecorder) Flush()              {}

func (e *mcpEventRecorder) WriteHeader(status int) {
	if e.status == 0 {
		e.status = status
		e.sse = strings.HasPrefix(e.header.Get("Content-Type"), "text/event-stream")
	}
}

func (e *mcpEventRecorder) Write(p []byte) (int, error) {
	if e.status == 0 {
		e.WriteHeader(http.StatusOK)
	}
	if !e.sse {
		return e.buf.Write(p)
	}
	e.pending.Write(p)
	for {
		data := e.pending.Bytes()
		i := bytes.Index(data, []byte("\n\n"))
		if i < 0 {
			break
		}
		block := string(data[:i])
		e.pending.Next(i + 2)
		e.handleEvent(block)
	}
	return len(p), nil
}

func (e *mcpEventRecorder) handleEvent(block string) {
	var name string
	var data []string
	for _, line := range strings.Split(block, "\n") {
		switch {
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "event:"):
			name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	payload := strings.Join(data, "\n")
	switch name {
	case "done", "error":
		e.final = []byte(payload)
	case "progress":
		var p struct {
			Stage   float64 `json:"stage"`
			Total   float64 `json:"total"`
			Message string  `json:"message"`
		}
		if json.Unmarshal([]byte(payload), &p) == nil {
			e.notify(p.Stage, p.Total, p.Message)
			if e.hooks != nil && e.hooks.progress != nil {
				e.hooks.progress(p.Stage, p.Total, p.Message)
			}
		}
	case "output":
		var o struct {
			Line string `json:"line"`
		}
		if json.Unmarshal([]byte(payload), &o) == nil {
			if e.hooks != nil && e.hooks.output != nil {
				e.hooks.output(o.Line)
			}
			e.output = append(e.output, o.Line)
			if len(e.output) > mcpOutputLimit {
				e.output = e.output[len(e.output)-mcpOutputLimit:]
			}
		}
	}
}

func (e *mcpEventRecorder) notify(stage, total float64, message string) {
	if e.req == nil || e.req.Session == nil || e.req.Params == nil {
		return
	}
	tok := e.req.Params.GetProgressToken()
	if tok == nil {
		return
	}
	// Progress must increase; stages can repeat (sub-steps of one stage).
	if stage <= e.step {
		stage = e.step + 0.01
	}
	e.step = stage
	e.req.Session.NotifyProgress(e.ctx, &mcp.ProgressNotificationParams{
		ProgressToken: tok, Progress: stage, Total: total, Message: message,
	})
}

func (e *mcpEventRecorder) result() *mcpAPIResult {
	status := e.status
	if status == 0 {
		status = http.StatusOK
	}
	body := e.buf.Bytes()
	if e.sse {
		body = e.final
	}
	if len(bytes.TrimSpace(body)) == 0 {
		body = []byte("{}")
	}
	if !json.Valid(body) {
		quoted, _ := json.Marshal(strings.TrimSpace(string(body)))
		body = quoted
	}
	return &mcpAPIResult{Status: status, Body: json.RawMessage(body), Output: e.output}
}

// failed reports whether the API call failed: an HTTP error status, or a
// JSON object carrying an "error" key (the SSE path is always 200).
func (r *mcpAPIResult) failed() bool {
	if r.Status >= 400 {
		return true
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(r.Body, &obj) == nil {
		_, has := obj["error"]
		return has
	}
	return false
}

func mcpText(v any) *mcp.CallToolResult {
	var text string
	switch t := v.(type) {
	case string:
		text = t
	case json.RawMessage:
		var pretty bytes.Buffer
		if json.Indent(&pretty, t, "", "  ") == nil {
			text = pretty.String()
		} else {
			text = string(t)
		}
	default:
		data, _ := json.MarshalIndent(v, "", "  ")
		text = string(data)
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

func mcpError(format string, args ...any) *mcp.CallToolResult {
	res := mcpText(fmt.Sprintf(format, args...))
	res.IsError = true
	return res
}

// apiToolResult turns an API result into a tool result, flagging errors and
// appending the bounded command output.
func apiToolResult(r *mcpAPIResult) *mcp.CallToolResult {
	payload := map[string]any{"result": r.Body}
	if len(r.Output) > 0 {
		payload["output"] = r.Output
	}
	res := mcpText(payload)
	res.IsError = r.failed()
	return res
}

// mcpNotReady waits for the current app's init and returns the error to give the
// agent if it is not ready.
func mcpNotReady(ctx context.Context) *mcp.CallToolResult {
	if err := mcpInit.ready(ctx); err != nil {
		return mcpError("%s", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Lifecycle tools
// ---------------------------------------------------------------------------

type mcpNoArgs struct{}

type mcpSaveArgs struct {
	Message string `json:"message,omitempty" jsonschema:"commit message"`
}

func registerMCPLifecycleTools(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "app_status", Description: "Status of the current app: init state, apihost and OPS_HOST, its functions with their deploy state, the frontend bundle, its proxied MCP servers and git status."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ mcpNoArgs) (*mcp.CallToolResult, any, error) {
			status := map[string]any{"app": mcpApp(), "init": mcpInit.snapshot()}
			if hosted.Enabled {
				status["removal"] = hostedRemovalText()
			}
			if mcpInit.snapshot().State != "ready" {
				return mcpText(status), nil, nil
			}
			env := mcpAppEnv()
			status["apihost"] = env["OPS_APIHOST"]
			if host, err := publicAppHost(mcpApp()); err == nil {
				status["ops_host"] = host
			}
			status["actions"] = actionStatus()
			status["bundle"] = bundleStatus(mcpApp())
			status["mcp_servers"] = mcpProxies.statusSnapshot()
			if r, err := callAPI(ctx, req, http.MethodGet, "/api/git/status/"+mcpApp(), nil, false); err == nil {
				status["git"] = r.Body
			}
			return mcpText(status), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "app_save", Description: "Commit the current app's changes into its Trustant repository (the UI's Save), so the UI and publishing see them."},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpSaveArgs) (*mcp.CallToolResult, any, error) {
			if bad := mcpNotReady(ctx); bad != nil {
				return bad, nil, nil
			}
			msg := a.Message
			if msg == "" {
				msg = "Saved from MCP"
			}
			r, err := callAPI(ctx, req, http.MethodPost, "/api/git/save", map[string]any{"name": mcpApp(), "message": msg}, false)
			if err != nil {
				return nil, nil, err
			}
			return apiToolResult(r), nil, nil
		})
}

// ---------------------------------------------------------------------------
// File tools
// ---------------------------------------------------------------------------

// mcpMaxWriteSize bounds files_write; it is for source files, not assets.
const mcpMaxWriteSize = 5 << 20

// mcpMaxListEntries bounds files_list.
const mcpMaxListEntries = 2000

// mcpReadOnlyPaths are regenerated by init/launch or belong to its contract
// (spec/13-gitignore.md); an external agent editing them would be overwritten
// or break the app's MCP/env wiring.
var mcpReadOnlyPaths = map[string]bool{
	".git":                        true,
	".trustant":                   true,
	"node_modules":                true,
	".mcp.json":                   true,
	".env":                        true,
	".env.production":             true,
	".openserverless-contract.md": true,
	"CLAUDE.md":                   true,
	".claude":                     true,
}

var mcpReadOnlyPrefixes = []string{".git/", ".trustant/", "node_modules/", ".acp-data/", ".claude/"}

// mcpSecretFiles hold the app's development and production passwords and
// service credentials. They are listed but never read or searched, so a secret
// (the production password typed in the publish view) cannot reach the model
// through a file tool. The variable names are in .env.dist.
var mcpSecretFiles = map[string]bool{".env": true, ".env.production": true}

func mcpSecretFile(rel string) bool {
	return mcpSecretFiles[filepath.ToSlash(filepath.Clean(rel))]
}

func mcpReadOnly(rel string) bool {
	clean := filepath.ToSlash(filepath.Clean(rel))
	if mcpReadOnlyPaths[clean] {
		return true
	}
	for _, p := range mcpReadOnlyPrefixes {
		if strings.HasPrefix(clean, p) {
			return true
		}
	}
	return false
}

// resolveWritablePath is resolveWorkbenchPath (lexical + symlink containment)
// plus a check on the deepest existing ancestor: a missing file under a
// symlinked directory that points outside the workbench must not be created.
func resolveWritablePath(root, rel string) (string, error) {
	target, err := resolveWorkbenchPath(root, rel)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", errInvalidPath
	}
	dir := filepath.Dir(target)
	for {
		if _, err := os.Lstat(dir); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errInvalidPath
		}
		dir = parent
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil || !withinRoot(realRoot, realDir) {
		return "", errInvalidPath
	}
	if target == realRoot || filepath.Clean(target) == filepath.Clean(root) {
		return "", errInvalidPath
	}
	return target, nil
}

type mcpListArgs struct {
	Path      string `json:"path,omitempty" jsonschema:"relative directory to list (default: the app root)"`
	Recursive bool   `json:"recursive,omitempty" jsonschema:"list the whole tree below path"`
}

type mcpReadArgs struct {
	Path   string `json:"path" jsonschema:"path relative to the app root"`
	Offset int    `json:"offset,omitempty" jsonschema:"first line to return, from 1"`
	Limit  int    `json:"limit,omitempty" jsonschema:"how many lines to return"`
}

type mcpWriteArgs struct {
	Path    string `json:"path" jsonschema:"path relative to the app root; parent folders are created"`
	Content string `json:"content" jsonschema:"the full new file content"`
	Base64  bool   `json:"base64,omitempty" jsonschema:"content is base64 (binary files)"`
	Deploy  *bool  `json:"deploy,omitempty" jsonschema:"under packages/: deploy the function after writing (default true)"`
}

type mcpDeleteArgs struct {
	Path      string `json:"path" jsonschema:"path relative to the app root"`
	Recursive bool   `json:"recursive,omitempty" jsonschema:"delete a non-empty folder"`
}

type mcpSearchArgs struct {
	Pattern string `json:"pattern" jsonschema:"text to find (a regular expression when regex is true)"`
	Path    string `json:"path,omitempty" jsonschema:"only search under this relative directory"`
	Regex   bool   `json:"regex,omitempty" jsonschema:"treat pattern as a Go regular expression"`
}

const mcpMaxSearchMatches = 200

// mcpFileResult appends the deploy report and the app_show reminder that a
// change at rel calls for.
func mcpFileResult(ctx context.Context, msg, rel string, deleted, deploy bool) *mcp.CallToolResult {
	failed := false
	if deploy {
		if report, bad := deployAfterChange(ctx, rel, deleted); report != "" {
			msg += "\n" + report
			failed = bad
		}
	}
	res := mcpText(withAppReminder(msg, rel))
	res.IsError = failed
	return res
}

func registerMCPFileTools(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "files_list", Description: "List the current app's files and folders with their size (node_modules and .git are skipped)."},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpListArgs) (*mcp.CallToolResult, any, error) {
			if bad := mcpNotReady(ctx); bad != nil {
				return bad, nil, nil
			}
			root := mcpRealAppRoot()
			start := root
			if a.Path != "" && a.Path != "." {
				p, err := resolveWorkbenchPath(root, a.Path)
				if err != nil {
					return mcpError("%s: %s", a.Path, err), nil, nil
				}
				start = p
			}
			files := []FileEntry{}
			truncated := false
			err := filepath.WalkDir(start, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					if path == start {
						return err
					}
					return nil
				}
				if path == start {
					return nil
				}
				if d.IsDir() && skippedDirs[d.Name()] {
					return fs.SkipDir
				}
				if len(files) >= mcpMaxListEntries {
					truncated = true
					return fs.SkipAll
				}
				e := FileEntry{Path: relSlash(root, path), Dir: d.IsDir()}
				if info, err := d.Info(); err == nil && !d.IsDir() {
					e.Size = info.Size()
				}
				files = append(files, e)
				if d.IsDir() && !a.Recursive {
					return fs.SkipDir
				}
				return nil
			})
			if err != nil {
				return mcpError("%s: not found", a.Path), nil, nil
			}
			return mcpText(map[string]any{"files": files, "truncated": truncated}), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "files_read", Description: "Read a file of the current app: text by lines (offset/limit), a binary file as base64 (1 MB max)."},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpReadArgs) (*mcp.CallToolResult, any, error) {
			if bad := mcpNotReady(ctx); bad != nil {
				return bad, nil, nil
			}
			if mcpSecretFile(a.Path) {
				return mcpError("%s holds the app's credentials and cannot be read: .env.dist lists the variables, app_status the hosts", a.Path), nil, nil
			}
			target, err := resolveWorkbenchPath(mcpAppRoot(), a.Path)
			if err != nil {
				return mcpError("%s: %s", a.Path, err), nil, nil
			}
			if real := mcpRealAppRoot(); mcpSecretFile(relSlash(real, target)) {
				return mcpError("%s holds the app's credentials and cannot be read", a.Path), nil, nil
			}
			info, err := os.Stat(target)
			if err != nil {
				return mcpError("%s: not found", a.Path), nil, nil
			}
			if info.IsDir() {
				return mcpError("%s is a folder: use files_list", a.Path), nil, nil
			}
			data, err := os.ReadFile(target)
			if err != nil {
				return mcpError("%s", err), nil, nil
			}
			if isBinary(data) {
				if len(data) > maxViewableFileSize {
					return mcpError("%s is a binary file larger than %d bytes", a.Path, maxViewableFileSize), nil, nil
				}
				return mcpText(map[string]any{"path": a.Path, "base64": base64.StdEncoding.EncodeToString(data), "size": len(data)}), nil, nil
			}
			if a.Offset <= 0 && a.Limit <= 0 {
				return mcpText(string(data)), nil, nil
			}
			lines := strings.SplitAfter(string(data), "\n")
			from := a.Offset - 1
			if from < 0 {
				from = 0
			}
			if from > len(lines) {
				from = len(lines)
			}
			to := len(lines)
			if a.Limit > 0 && from+a.Limit < to {
				to = from + a.Limit
			}
			return mcpText(strings.Join(lines[from:to], "")), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "files_write", Description: "Create or overwrite a file of the current app (5 MB max). A file under packages/ is a function: it is deployed at once and the result gives its URL (deploy:false skips it). Generated files (.mcp.json, .env*, CLAUDE.md, ...), .git, .trustant and node_modules are read-only; in AGENTS.md and .gitignore the Trustant-managed block is always preserved."},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpWriteArgs) (*mcp.CallToolResult, any, error) {
			if bad := mcpNotReady(ctx); bad != nil {
				return bad, nil, nil
			}
			if mcpReadOnly(a.Path) {
				return mcpError("%s is managed by Trustant and read-only", a.Path), nil, nil
			}
			content := []byte(a.Content)
			if a.Base64 {
				data, err := base64.StdEncoding.DecodeString(a.Content)
				if err != nil {
					return mcpError("content is not base64: %s", err), nil, nil
				}
				content = data
			}
			if len(content) > mcpMaxWriteSize {
				return mcpError("content exceeds %d bytes", mcpMaxWriteSize), nil, nil
			}
			target, err := resolveWritablePath(mcpAppRoot(), a.Path)
			if err != nil {
				return mcpError("%s: %s", a.Path, err), nil, nil
			}
			switch filepath.ToSlash(filepath.Clean(a.Path)) {
			case "AGENTS.md":
				content = []byte(mergeManagedAppAgents(string(content)))
			case ".gitignore":
				content = []byte(mergeManagedGitignore(string(content)))
			}
			mode := os.FileMode(0644)
			if info, err := os.Stat(target); err == nil {
				if info.IsDir() {
					return mcpError("%s is a folder", a.Path), nil, nil
				}
				mode = info.Mode().Perm()
			}
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return mcpError("%s", err), nil, nil
			}
			if err := os.WriteFile(target, content, mode); err != nil {
				return mcpError("%s", err), nil, nil
			}
			deploy := a.Deploy == nil || *a.Deploy
			return mcpFileResult(ctx, fmt.Sprintf("wrote %s (%d bytes)", a.Path, len(content)), a.Path, false, deploy), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "files_delete", Description: "Delete a file (or, with recursive, a folder) of the current app. Deleting a whole function undeploys it; deleting one file of a multi-file function redeploys it."},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpDeleteArgs) (*mcp.CallToolResult, any, error) {
			if bad := mcpNotReady(ctx); bad != nil {
				return bad, nil, nil
			}
			clean := filepath.ToSlash(filepath.Clean(a.Path))
			if mcpReadOnly(a.Path) || clean == "AGENTS.md" || clean == ".gitignore" {
				return mcpError("%s is managed by Trustant and cannot be deleted", a.Path), nil, nil
			}
			target, err := resolveWritablePath(mcpAppRoot(), a.Path)
			if err != nil {
				return mcpError("%s: %s", a.Path, err), nil, nil
			}
			info, err := os.Lstat(target)
			if err != nil {
				return mcpError("%s: not found", a.Path), nil, nil
			}
			if info.IsDir() && a.Recursive {
				err = os.RemoveAll(target)
			} else {
				err = os.Remove(target)
			}
			if err != nil {
				return mcpError("%s", err), nil, nil
			}
			return mcpFileResult(ctx, "deleted "+a.Path, a.Path, true, true), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "files_search", Description: "Search the current app's text files; returns path:line: text matches (max 200)."},
		func(ctx context.Context, req *mcp.CallToolRequest, a mcpSearchArgs) (*mcp.CallToolResult, any, error) {
			if bad := mcpNotReady(ctx); bad != nil {
				return bad, nil, nil
			}
			if a.Pattern == "" {
				return mcpError("pattern is required"), nil, nil
			}
			match := func(line string) bool { return strings.Contains(line, a.Pattern) }
			if a.Regex {
				re, err := regexp.Compile(a.Pattern)
				if err != nil {
					return mcpError("invalid regex: %s", err), nil, nil
				}
				match = re.MatchString
			}
			root := mcpRealAppRoot()
			start := root
			if a.Path != "" {
				p, err := resolveWorkbenchPath(root, a.Path)
				if err != nil {
					return mcpError("%s: %s", a.Path, err), nil, nil
				}
				start = p
			}
			matches, truncated := searchFiles(ctx, root, start, match)
			return mcpText(map[string]any{"matches": matches, "truncated": truncated}), nil, nil
		})
}

func searchFiles(ctx context.Context, root, start string, match func(string) bool) ([]string, bool) {
	matches := []string{}
	truncated := false
	filepath.WalkDir(start, func(path string, d fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path != start && skippedDirs[d.Name()] {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxViewableFileSize {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || isBinary(data) {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		if mcpSecretFile(rel) {
			return nil
		}
		for i, line := range strings.Split(string(data), "\n") {
			if match(line) {
				if len(matches) >= mcpMaxSearchMatches {
					truncated = true
					return fs.SkipAll
				}
				if len(line) > 300 {
					line = line[:300] + "…"
				}
				matches = append(matches, fmt.Sprintf("%s:%d: %s", filepath.ToSlash(rel), i+1, line))
			}
		}
		return nil
	})
	return matches, truncated
}

// ---------------------------------------------------------------------------
// Resources and prompt
// ---------------------------------------------------------------------------

var mcpSkillNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func markdownResource(uri, text string) *mcp.ReadResourceResult {
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: "text/markdown", Text: text}}}
}

func registerMCPResources(s *mcp.Server) {
	static := []struct {
		uri, name, desc string
		text            *string
	}{
		{"trustant://instructions/openserverless", "openserverless-instructions", "How to build full-stack OpenServerless apps in Trustant (read first).", &openserverlessInstructionsMd},
		{"trustant://instructions/contract", "openserverless-contract", "The source contract every Trustant app must satisfy.", &openserverlessContractMd},
		{"trustant://instructions/app-agents", "app-agents", "Agent rules for Trustant apps (the managed AGENTS.md block).", &appAgentsMd},
	}
	for _, r := range static {
		text := r.text
		uri := r.uri
		s.AddResource(&mcp.Resource{URI: uri, Name: r.name, Description: r.desc, MIMEType: "text/markdown"},
			func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return markdownResource(uri, *text), nil
			})
	}

	s.AddResource(&mcp.Resource{URI: "trustant://app/agents", Name: "app-agents-md", Description: "the current app's AGENTS.md (managed block plus app-local notes).", MIMEType: "text/markdown"},
		func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			data, err := os.ReadFile(filepath.Join(mcpAppRoot(), "AGENTS.md"))
			if err != nil {
				return nil, mcp.ResourceNotFoundError("trustant://app/agents")
			}
			return markdownResource("trustant://app/agents", string(data)), nil
		})

	s.AddResourceTemplate(&mcp.ResourceTemplate{URITemplate: "trustant://app/skills/{name}", Name: "app-skill", Description: "A skill of the current app (.agents/skills/<name>/SKILL.md). List them with files_list path=.agents/skills.", MIMEType: "text/markdown"},
		func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			uri := req.Params.URI
			name := strings.TrimPrefix(uri, "trustant://app/skills/")
			if !mcpSkillNamePattern.MatchString(name) || name == "." || name == ".." {
				return nil, mcp.ResourceNotFoundError(uri)
			}
			data, err := os.ReadFile(filepath.Join(mcpAppRoot(), ".agents", "skills", name, "SKILL.md"))
			if err != nil {
				return nil, mcp.ResourceNotFoundError(uri)
			}
			return markdownResource(uri, string(data)), nil
		})

	s.AddPrompt(&mcp.Prompt{Name: "build_fullstack_app", Description: "Instructions for building a full-stack OpenServerless app with Trustant.",
		Arguments: []*mcp.PromptArgument{{Name: "goal", Description: "what the app should do"}}},
		func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			goal := ""
			if req.Params != nil {
				goal = req.Params.Arguments["goal"]
			}
			var b strings.Builder
			b.WriteString(mcpInstructions())
			b.WriteString("\n\n# OpenServerless instructions\n\n")
			b.WriteString(openserverlessInstructionsMd)
			b.WriteString("\n\n# Source contract\n\n")
			b.WriteString(openserverlessContractMd)
			if goal != "" {
				b.WriteString("\n\n# Goal\n\n" + goal + "\n")
			}
			return &mcp.GetPromptResult{
				Description: "Build a full-stack OpenServerless app with Trustant",
				Messages:    []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: b.String()}}},
			}, nil
		})
}

// sortedKeys is a small helper shared with mcpproxy.go.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
