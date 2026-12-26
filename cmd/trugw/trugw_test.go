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
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

func TestMain(m *testing.M) {
	passwordIterations = 10
	os.Exit(m.Run())
}

// ---------------------------------------------------------------------------
// Fakes
// ---------------------------------------------------------------------------

type fakeCluster struct {
	mu       sync.Mutex
	t        *testing.T
	users    map[string]bool
	retained map[string]bool // refused by the provisioning API with 409
	pods     map[string]*httptest.Server
	tokens   map[string]string // pod token by user
	scale    map[string]int
	starts   int
	failPod  bool
	failDel  int // deletions that fail before one works
}

func newFakeCluster(t *testing.T) *fakeCluster {
	return &fakeCluster{t: t, users: map[string]bool{}, retained: map[string]bool{}, pods: map[string]*httptest.Server{},
		tokens: map[string]string{}, scale: map[string]int{}}
}

func (f *fakeCluster) UserExists(_ context.Context, name string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.users[name], nil
}

func (f *fakeCluster) CreateUser(_ context.Context, name, email, password string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.users[name] || f.retained[name] {
		return errNameTaken
	}
	f.users[name] = true
	return nil
}

func (f *fakeCluster) DeleteUser(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failDel > 0 {
		f.failDel--
		return errors.New("cluster down")
	}
	if f.users[name] {
		f.retained[name] = true
	}
	delete(f.users, name)
	return nil
}

func (f *fakeCluster) CreatePod(_ context.Context, a Account, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failPod {
		return errors.New("no disk")
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "pod-" + a.Name, Version: "1"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "whoami"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: a.Name}}}, nil, nil
	})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil)
	f.tokens[a.Name] = a.PodToken
	f.pods[a.Name] = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+a.PodToken || r.Header.Get("Cookie") != "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	return nil
}

func (f *fakeCluster) DeletePod(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.pods, name)
	delete(f.scale, name)
	return nil
}

func (f *fakeCluster) Scale(_ context.Context, name string, n int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n == 1 {
		f.starts++
	}
	f.scale[name] = n
	return nil
}

func (f *fakeCluster) Ready(_ context.Context, name string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.scale[name] == 1 && f.pods[name] != nil, nil
}

func (f *fakeCluster) Running(context.Context) ([]string, error) { return nil, nil }

func (f *fakeCluster) PodURL(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s := f.pods[name]; s != nil {
		return s.URL
	}
	return "http://127.0.0.1:1"
}

type fakeMail struct {
	mu   sync.Mutex
	sent []Mail
	fail bool
}

func (f *fakeMail) Send(_ context.Context, m Mail) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return errors.New("mail down")
	}
	f.sent = append(f.sent, m)
	return nil
}

func (f *fakeMail) to(addr string) []Mail {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Mail
	for _, m := range f.sent {
		if m.To == addr {
			out = append(out, m)
		}
	}
	return out
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type env struct {
	*testing.T
	g       *Gateway
	cluster *fakeCluster
	mail    *fakeMail
	clock   *clock
	srv     *httptest.Server
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{T: t, cluster: newFakeCluster(t), mail: &fakeMail{}, clock: &clock{t: time.Now()}}
	var h http.Handler
	e.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	cfg := Config{Domain: "try.example.com", BaseURL: e.srv.URL, MailNotify: "info@example.com", MailFrom: "noreply@example.com",
		MaxAccounts: 5, MaxPods: 2, SignupsPerAddr: 3, SignupsPerHour: 10, Lifetime: 24 * time.Hour, Idle: 30 * time.Minute}
	store, err := openStore(filepath.Join(t.TempDir(), "state.json"), e.clock.now)
	if err != nil {
		t.Fatal(err)
	}
	e.g = newGateway(cfg, store, e.cluster, e.mail, e.clock.now)
	h = e.g.handler()
	t.Cleanup(func() { e.g.work.Wait(); e.srv.Close() })
	return e
}

const (
	callback = "http://localhost:4321/callback"
	password = "correct horse"
)

// browser follows redirects inside the gateway and stops at the callback.
func (e *env) browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	c := *e.srv.Client()
	c.Jar = jar
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

func (e *env) get(c *http.Client, url string) (*http.Response, string) {
	e.Helper()
	resp, err := c.Get(url)
	if err != nil {
		e.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func (e *env) post(c *http.Client, path string, form url.Values) (*http.Response, string) {
	e.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", e.srv.URL)
	resp, err := c.Do(req)
	if err != nil {
		e.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

const verifier = "verifier-0123456789-0123456789-0123456789-012"

func (e *env) authForm() url.Values {
	q := authRequest{ClientID: e.g.newClientID([]string{callback}), Redirect: callback, State: "st", Resource: e.srv.URL + "/mcp",
		Challenge: challengeOf(verifier)}
	return q.values()
}

func with(form url.Values, kv ...string) url.Values {
	out := url.Values{}
	for k, v := range form {
		out[k] = v
	}
	for i := 0; i < len(kv); i += 2 {
		out.Set(kv[i], kv[i+1])
	}
	return out
}

var linkRe = regexp.MustCompile(`https://\S+/(activate|reset)\?token=(\S+)`)

func (e *env) link(addr string) (kind, token string) {
	e.Helper()
	mails := e.mail.to(addr)
	if len(mails) == 0 {
		e.Fatalf("no mail to %s", addr)
	}
	m := linkRe.FindStringSubmatch(mails[len(mails)-1].Text)
	if m == nil {
		e.Fatalf("no link in %q", mails[len(mails)-1].Text)
	}
	return m[1], m[2]
}

// account makes an active account without the pages.
func (e *env) account(name string) {
	e.Helper()
	if err := e.g.signup(name+"@example.com", name, password, ""); err != nil {
		e.Fatal(err)
	}
	e.g.work.Wait()
	_, token := e.link(name + "@example.com")
	if _, err := e.g.activate(token); err != nil {
		e.Fatal(err)
	}
}

type tokens struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Expires int    `json:"expires_in"`
	Error   string `json:"error"`
}

func (e *env) token(form url.Values) (int, tokens) {
	e.Helper()
	resp, body := e.post(e.srv.Client(), "/oauth/token", form)
	var tk tokens
	json.Unmarshal([]byte(body), &tk)
	return resp.StatusCode, tk
}

func (e *env) signin(name, pw string) (code string, resp *http.Response, body string) {
	e.Helper()
	resp, body = e.post(e.browser(), "/oauth/signin", with(e.authForm(), "login", name, "password", pw))
	if loc, err := resp.Location(); err == nil {
		code = loc.Query().Get("code")
	}
	return code, resp, body
}

func (e *env) login(name string) tokens {
	e.Helper()
	code, resp, body := e.signin(name, password)
	if code == "" {
		e.Fatalf("sign in of %s: %d %s", name, resp.StatusCode, body)
	}
	status, tk := e.token(e.codeForm(code))
	if status != 200 {
		e.Fatalf("token: %d %+v", status, tk)
	}
	return tk
}

func (e *env) codeForm(code string) url.Values {
	return url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier},
		"client_id": {e.authForm().Get("client_id")}, "redirect_uri": {callback}}
}

func (e *env) mcpStatus(access, method, body string) int {
	e.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+"/mcp", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := e.srv.Client().Do(req)
	if err != nil {
		e.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

// TestFullFlow is what Claude does, with the SDK's own client: discovery,
// registration, sign-up in the browser, activation by mail, token, tool call.
func TestFullFlow(t *testing.T) {
	e := newEnv(t)
	fetch := func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		b := e.browser()
		resp, body := e.get(b, args.URL)
		if resp.StatusCode != 200 || !strings.Contains(body, "Sign in") {
			return nil, fmt.Errorf("authorize: %d %s", resp.StatusCode, body)
		}
		u, _ := url.Parse(args.URL)
		form := u.Query()
		resp, body = e.post(b, "/oauth/signup", with(form, "email", "Maria@example.com", "name", "maria1", "password", password))
		if resp.StatusCode != 200 || !strings.Contains(body, "Check your email") {
			return nil, fmt.Errorf("signup: %d %s", resp.StatusCode, body)
		}
		e.g.work.Wait()
		if _, s := e.get(b, e.srv.URL+"/oauth/status?name=maria1"); !strings.Contains(s, `"pending"`) {
			return nil, fmt.Errorf("status: %s", s)
		}
		// Nothing is granted before the activation.
		if resp, _ := e.post(b, "/oauth/continue", form); resp.StatusCode != http.StatusForbidden {
			return nil, fmt.Errorf("continue before activation: %d", resp.StatusCode)
		}
		_, link := e.link("maria@example.com")
		if _, body := e.get(e.browser(), e.srv.URL+"/activate?token="+link); !strings.Contains(body, "Activate") {
			return nil, errors.New("no activate button")
		}
		if a, _ := e.g.store.account("maria1"); a.State != statePending {
			return nil, errors.New("opening the link must not activate: mail scanners do it")
		}
		e.post(e.browser(), "/activate", url.Values{"token": {link}})
		resp, body = e.post(b, "/oauth/continue", form)
		loc, err := resp.Location()
		if err != nil {
			return nil, fmt.Errorf("continue: %d %s", resp.StatusCode, body)
		}
		q := loc.Query()
		return &auth.AuthorizationResult{Code: q.Get("code"), State: q.Get("state"), Iss: q.Get("iss")}, nil
	}
	handler, err := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{
			ClientName: "Claude", RedirectURIs: []string{callback}}},
		RedirectURL: callback, AuthorizationCodeFetcher: fetch, Client: e.srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: e.srv.URL + "/mcp", HTTPClient: e.srv.Client(), OAuthHandler: handler}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "whoami"})
	if err != nil || res.Content[0].(*mcp.TextContent).Text != "maria1" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestMails(t *testing.T) {
	e := newEnv(t)
	e.account("maria1")
	user, info := e.mail.to("maria1@example.com"), e.mail.to("info@example.com")
	if len(user) != 1 || len(info) != 1 || len(e.mail.sent) != 2 {
		t.Fatalf("%d mails to the user, %d to info, %d in all", len(user), len(info), len(e.mail.sent))
	}
	for _, want := range []string{"test purposes only", "removed after one day", "unlimited apps", "https://trustant.ai"} {
		if !strings.Contains(user[0].Text, want) || !strings.Contains(user[0].HTML, want) {
			t.Errorf("activation mail lacks %q", want)
		}
	}
	if strings.Contains(info[0].Text, "token=") || strings.Contains(info[0].Text, password) ||
		!strings.Contains(info[0].Text, "maria1@example.com") || !strings.Contains(info[0].Text, "https://maria1.try.example.com") {
		t.Errorf("notice: %s", info[0].Text)
	}
}

func TestNoticeFailureKeepsTheAccount(t *testing.T) {
	e := newEnv(t)
	e.account("maria1")
	e.mail.fail = true
	if err := e.g.signup("b@example.com", "bobbob", password, ""); err != nil {
		t.Fatal(err)
	}
	e.g.work.Wait()
	// The activation mail failed: the account is undone, and the page is told.
	if _, ok := e.g.store.account("bobbob"); ok || e.cluster.users["bobbob"] {
		t.Fatal("an account that cannot be activated must be undone")
	}
	if _, body := e.get(e.browser(), e.srv.URL+"/oauth/status?name=bobbob"); !strings.Contains(body, "could not be created") {
		t.Fatal(body)
	}
}

func TestUsersAreIsolated(t *testing.T) {
	e := newEnv(t)
	e.account("alice1")
	e.account("bobby1")
	for _, name := range []string{"alice1", "bobby1"} {
		tk := e.login(name)
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(context.Background(),
			&mcp.StreamableClientTransport{Endpoint: e.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: addBearer{e.srv.Client().Transport, tk.Access}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "whoami"})
		if err != nil || res.Content[0].(*mcp.TextContent).Text != name {
			t.Fatalf("%s reached %+v %v", name, res, err)
		}
		cs.Close()
	}
	for _, bad := range []string{"", "nope", e.cluster.tokens["alice1"], e.login("alice1").Refresh} {
		if s := e.mcpStatus(bad, http.MethodPost, initialize); s != http.StatusUnauthorized {
			t.Errorf("token %q: %d", bad, s)
		}
	}
}

type addBearer struct {
	http.RoundTripper
	token string
}

func (b addBearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	r.Header.Set("Cookie", "x=y")
	return b.RoundTripper.RoundTrip(r)
}

func TestUnauthorizedPointsToTheMetadata(t *testing.T) {
	e := newEnv(t)
	resp, _ := e.get(e.srv.Client(), e.srv.URL+"/mcp")
	if resp.StatusCode != 401 || !strings.Contains(resp.Header.Get("WWW-Authenticate"), `resource_metadata="`+e.srv.URL+`/.well-known/oauth-protected-resource/mcp"`) {
		t.Fatalf("%d %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
}

func TestRedirects(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://claude.ai/api/mcp/auth_callback":               true,
		"https://claude.com/api/mcp/auth_callback":              true,
		"https://chatgpt.com/connector_platform_oauth_redirect": true,
		"https://chatgpt.com/connector/oauth/abc":               true,
		"http://localhost:1234/callback":                        true,
		"http://127.0.0.1/callback":                             true,
		"https://claude.ai/other":                               false,
		"http://claude.ai/api/mcp/auth_callback":                false,
		"https://claude.ai.evil.com/api/mcp/auth_callback":      false,
		"https://claude.ai@evil.com/api/mcp/auth_callback":      false,
		"https://chatgpt.com/connector/oauth/../../x":           false,
		"http://localhost.evil.com/callback":                    false,
		"https://evil.com/callback":                             false,
		"javascript:alert(1)":                                   false,
		"https://claude.ai/api/mcp/auth_callback#x":             false,
		"https://maria1.try.example.com/api/mcp/auth_callback":  false,
	} {
		if got := allowedRedirect(raw); got != want {
			t.Errorf("%s: %v", raw, got)
		}
	}
	reg := []string{"http://localhost:1/callback"}
	if !redirectRegistered(reg, "http://localhost:999/callback") || redirectRegistered(reg, "http://localhost:999/other") ||
		redirectRegistered(reg, "https://claude.ai/api/mcp/auth_callback") {
		t.Error("loopback port matching")
	}
	e := newEnv(t)
	for name, form := range map[string]url.Values{
		"forged client":       with(e.authForm(), "client_id", "WyJodHRwOi8vbG9jYWxob3N0L2NiIl0.xxxx"),
		"unregistered target": with(e.authForm(), "redirect_uri", "https://claude.ai/api/mcp/auth_callback"),
		"evil target":         with(e.authForm(), "redirect_uri", "https://evil.com/"),
	} {
		if resp, _ := e.get(e.browser(), e.srv.URL+"/oauth/authorize?"+form.Encode()); resp.StatusCode != 400 {
			t.Errorf("%s: %d, must show an error and never redirect", name, resp.StatusCode)
		}
	}
	for name, form := range map[string]url.Values{
		"no PKCE":        with(e.authForm(), "code_challenge", ""),
		"plain PKCE":     with(e.authForm(), "code_challenge_method", "plain"),
		"other resource": with(e.authForm(), "resource", "https://evil.com/mcp"),
	} {
		resp, _ := e.get(e.browser(), e.srv.URL+"/oauth/authorize?"+form.Encode())
		if loc, err := resp.Location(); err != nil || loc.Query().Get("error") == "" || loc.Query().Get("code") != "" {
			t.Errorf("%s: %d %v", name, resp.StatusCode, loc)
		}
	}
}

func TestCodeRules(t *testing.T) {
	e := newEnv(t)
	e.account("maria1")
	code := func() string { c, _, _ := e.signin("maria1", password); return c }
	for name, change := range map[string][]string{
		"wrong verifier": {"code_verifier", "x"},
		"other redirect": {"redirect_uri", "http://localhost:1/other"},
		"other client":   {"client_id", e.g.newClientID([]string{"http://localhost/x"})},
	} {
		if s, tk := e.token(with(e.codeForm(code()), change...)); s != 400 || tk.Error != "invalid_grant" {
			t.Errorf("%s: %d %+v", name, s, tk)
		}
	}
	c := code()
	if s, _ := e.token(e.codeForm(c)); s != 200 {
		t.Fatal("a good code must work")
	}
	if s, _ := e.token(e.codeForm(c)); s != 400 {
		t.Error("a code works once")
	}
	c = code()
	e.clock.add(codeTTL + time.Second)
	if s, _ := e.token(e.codeForm(c)); s != 400 {
		t.Error("a code expires")
	}
}

func TestRefreshRotation(t *testing.T) {
	e := newEnv(t)
	e.account("maria1")
	first := e.login("maria1")
	form := func(tk string) url.Values {
		return url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tk}, "client_id": {e.authForm().Get("client_id")}}
	}
	if s, _ := e.token(with(form(first.Refresh), "client_id", e.g.newClientID([]string{"http://localhost/x"}))); s != 400 {
		t.Error("a refresh token belongs to its client")
	}
	s, second := e.token(form(first.Refresh))
	if s != 200 || second.Refresh == first.Refresh {
		t.Fatalf("%d %+v", s, second)
	}
	if s, _ := e.token(form(first.Refresh)); s != 200 {
		t.Error("a retry within the grace must work")
	}
	e.clock.add(reuseGrace + time.Second)
	if s, _ := e.token(form(first.Refresh)); s != 400 {
		t.Error("reuse must be refused")
	}
	if s, _ := e.token(form(second.Refresh)); s != 400 {
		t.Error("reuse must revoke the whole family")
	}
	if s := e.mcpStatus(second.Access, http.MethodPost, initialize); s != 401 {
		t.Errorf("access token of a revoked family: %d", s)
	}
}

func TestSignInRules(t *testing.T) {
	e := newEnv(t)
	e.account("maria1")
	if c, _, _ := e.signin("maria1@example.com", password); c == "" {
		t.Error("sign in by email")
	}
	_, r1, b1 := e.signin("maria1", "wrong password")
	_, r2, b2 := e.signin("nobody1", "wrong password")
	if r1.StatusCode != 401 || r2.StatusCode != 401 || !strings.Contains(b1, badLogin) || !strings.Contains(b2, badLogin) {
		t.Error("the same answer for a wrong user and a wrong password")
	}
	for range 12 {
		e.signin("maria1", "wrong password")
	}
	if c, _, body := e.signin("maria1", password); c != "" || !strings.Contains(body, "Too many attempts") {
		t.Error("attempts must be limited")
	}
	e.clock.add(16 * time.Minute)
	if c, _, _ := e.signin("maria1", password); c == "" {
		t.Error("the limit must end")
	}
	// Not activated: the waiting page, no code.
	if err := e.g.signup("bob@example.com", "bobby1", password, ""); err != nil {
		t.Fatal(err)
	}
	e.g.work.Wait()
	if c, _, body := e.signin("bobby1", password); c != "" || !strings.Contains(body, "Check your email") {
		t.Error("an account that is not active gets no code")
	}
}

func TestFormsOnlyFromTheSameOrigin(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/oauth/signin", "/oauth/signup", "/oauth/resend", "/oauth/continue", "/forgot", "/activate", "/reset"} {
		for header, value := range map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "https://maria1.try.example.com"} {
			req, _ := http.NewRequest(http.MethodPost, e.srv.URL+path, strings.NewReader(e.authForm().Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set(header, value)
			resp, err := e.browser().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s with %s %s: %d", path, header, value, resp.StatusCode)
			}
		}
	}
}

func TestForgotPassword(t *testing.T) {
	e := newEnv(t)
	e.account("maria1")
	old := e.login("maria1")
	_, b1 := e.post(e.browser(), "/forgot", url.Values{"email": {"maria1@example.com"}})
	_, b2 := e.post(e.browser(), "/forgot", url.Values{"email": {"nobody@example.com"}})
	nonce := regexp.MustCompile(`nonce="[^"]*"`)
	if nonce.ReplaceAllString(b1, "") != nonce.ReplaceAllString(b2, "") {
		t.Error("the answer must not tell whether the account exists")
	}
	e.g.work.Wait()
	kind, link := e.link("maria1@example.com")
	if kind != "reset" {
		t.Fatal(kind)
	}
	if resp, _ := e.post(e.browser(), "/activate", url.Values{"token": {link}}); resp.StatusCode != 400 {
		t.Error("a reset link is not an activation link")
	}
	if resp, _ := e.post(e.browser(), "/reset", url.Values{"token": {link}, "password": {"short"}}); resp.StatusCode != 400 {
		t.Error("short password")
	}
	if resp, _ := e.post(e.browser(), "/reset", url.Values{"token": {link}, "password": {"brand new one"}}); resp.StatusCode != 200 {
		t.Fatal("reset")
	}
	if resp, _ := e.post(e.browser(), "/reset", url.Values{"token": {link}, "password": {"brand new two"}}); resp.StatusCode != 400 {
		t.Error("a link works once")
	}
	if s := e.mcpStatus(old.Access, http.MethodPost, initialize); s != 401 {
		t.Error("the old tokens must be revoked")
	}
	if c, _, _ := e.signin("maria1", "brand new one"); c == "" {
		t.Error("the new password must work")
	}
}

func TestNames(t *testing.T) {
	e := newEnv(t)
	for email, want := range map[string]string{"maria@example.com": "maria1", "Mario.Rossi@example.com": "mariorossi1", "al@example.com": "alapp1",
		"12@example.com": "appxx1", "averyveryverylongname@example.com": "averyveryverylon1"} {
		got := e.g.suggestName(email)
		if got != want || !namePattern.MatchString(got) {
			t.Errorf("%s: %q, want %q", email, got, want)
		}
	}
	e.account("maria1")
	if got := e.g.suggestName("maria@other.com"); got != "maria2" {
		t.Errorf("next free number: %q", got)
	}
	e.cluster.users["existing1"] = true
	e.cluster.retained["deleted1"] = true
	for _, bad := range []string{"maria1", "short", "Has-dash", "1number", "truacp", "mytrustant", "existing1"} {
		if err := e.g.signup("x@example.com", bad, password, ""); err == nil {
			t.Errorf("%s must be refused", bad)
		}
	}
	if err := e.g.signup("maria1@example.com", "other1", password, ""); !errors.Is(err, errEmailTaken) {
		t.Errorf("one account per email: %v", err)
	}
	// Retained by OpenServerless: known only when creating.
	if err := e.g.signup("x@example.com", "deleted1", password, ""); err != nil {
		t.Fatal(err)
	}
	e.g.work.Wait()
	if _, body := e.get(e.browser(), e.srv.URL+"/oauth/status?name=deleted1"); !strings.Contains(body, "already taken") {
		t.Error(body)
	}
	if !e.cluster.users["existing1"] {
		t.Error("a user of somebody else must never be deleted")
	}
	if e.g.store.nameFree("deleted1") {
		t.Error("the name must not be proposed again")
	}
}

func TestSimultaneousSignups(t *testing.T) {
	e := newEnv(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := e.g.signup(fmt.Sprintf("u%d@example.com", i), "samename", password, ""); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("%d sign-ups took the same name", ok)
	}
}

func TestSignupLimits(t *testing.T) {
	e := newEnv(t)
	for i := range 3 {
		if err := e.g.signup(fmt.Sprintf("a%d@example.com", i), fmt.Sprintf("nameaa%d", i), password, "203.0.113.9"); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.g.signup("b@example.com", "namebb1", password, "203.0.113.9"); err == nil {
		t.Error("limit per address")
	}
	for i := range 2 {
		if err := e.g.signup(fmt.Sprintf("c%d@example.com", i), fmt.Sprintf("namecc%d", i), password, ""); err != nil {
			t.Fatalf("an unknown address must not be limited as one: %v", err)
		}
	}
	if err := e.g.signup("d@example.com", "namedd1", password, "203.0.113.10"); !errors.Is(err, errFull) {
		t.Errorf("limit of accounts: %v", err)
	}
	for header, want := range map[string]string{"203.0.113.9, 10.42.0.7": "203.0.113.9", "10.42.0.1, 10.42.0.7": "", "": "",
		"1.2.3.4, 203.0.113.9, 10.42.0.7": "203.0.113.9", "2001:db8:1:2:3::4, 10.42.0.7": "2001:db8:1:2::"} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("X-Forwarded-For", header)
		if got := clientAddr(r); got != want {
			t.Errorf("%q: %q, want %q", header, got, want)
		}
	}
}

func TestUndoOnFailure(t *testing.T) {
	e := newEnv(t)
	e.cluster.failPod = true
	if err := e.g.signup("a@example.com", "maria1", password, ""); err != nil {
		t.Fatal(err)
	}
	e.g.work.Wait()
	if _, ok := e.g.store.account("maria1"); ok || e.cluster.users["maria1"] || len(e.mail.sent) != 0 {
		t.Fatal("a failed creation must leave nothing and send nothing")
	}
}

func TestRemovalAfterOneDay(t *testing.T) {
	e := newEnv(t)
	e.account("maria1")
	if err := e.g.signup("bob@example.com", "bobby1", password, ""); err != nil { // never activated
		t.Fatal(err)
	}
	e.g.work.Wait()
	tk := e.login("maria1")
	e.clock.add(23*time.Hour + 59*time.Minute)
	e.g.cleanup(false)
	if len(e.g.store.accounts()) != 2 {
		t.Fatal("removed too early")
	}
	e.clock.add(2 * time.Minute)
	e.cluster.failDel = 1
	e.g.cleanup(false)
	if s := e.mcpStatus(tk.Access, http.MethodPost, initialize); s != 401 {
		t.Errorf("a removed user is out at once: %d", s)
	}
	if n := len(e.g.store.accounts()); n != 1 {
		t.Fatalf("a failed removal must be kept for a retry: %d accounts", n)
	}
	e.g.cleanup(false)
	if len(e.g.store.accounts()) != 0 || len(e.cluster.users) != 0 || len(e.cluster.pods) != 0 {
		t.Fatal("everything must be gone")
	}
	// Same email again, with a new name.
	if err := e.g.signup("maria1@example.com", "maria1", password, ""); !errors.Is(err, errNameTaken) {
		t.Errorf("the old name stays taken: %v", err)
	}
	if got := e.g.suggestName("maria@example.com"); got != "maria2" {
		t.Error(got)
	}
	e.mail.sent = nil
	if err := e.g.signup("maria1@example.com", "maria2", password, ""); err != nil {
		t.Fatal(err)
	}
}

func TestRestartUndoesHalfMadeAccounts(t *testing.T) {
	e := newEnv(t)
	e.account("maria1")
	e.cluster.users["halfway1"] = true
	now := e.clock.now()
	e.g.store.reserve(&Account{Name: "halfway1", Email: "h@example.com", State: stateCreating, Created: now, Removal: now.Add(time.Hour)}, 10)
	e.g.cleanup(false)
	if _, ok := e.g.store.account("halfway1"); !ok {
		t.Fatal("a creation in progress is not a leftover")
	}
	again, err := openStore(e.g.store.path, e.clock.now)
	if err != nil {
		t.Fatal(err)
	}
	g := newGateway(e.g.cfg, again, e.cluster, e.mail, e.clock.now)
	g.cleanup(true)
	if _, ok := again.account("halfway1"); ok || e.cluster.users["halfway1"] {
		t.Error("left by a restart")
	}
	if a, ok := again.account("maria1"); !ok || a.State != stateActive {
		t.Error("the other accounts survive a restart")
	}
	if info, _ := os.Stat(again.path); info.Mode().Perm() != 0600 {
		t.Error("the state file must be 0600")
	}
	data, _ := os.ReadFile(again.path)
	if strings.Contains(string(data), password) {
		t.Error("a password in clear")
	}
}

func TestSleepAndWake(t *testing.T) {
	e := newEnv(t)
	e.account("maria1")
	ctx := context.Background()
	tk := e.login("maria1")
	if s := e.mcpStatus(tk.Access, http.MethodPost, initialize); s != 200 {
		t.Fatal(s)
	}
	e.clock.add(29 * time.Minute)
	e.g.pods.stopIdle(ctx)
	if e.cluster.scale["maria1"] != 1 {
		t.Fatal("stopped too early")
	}
	poll := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"app_version","arguments":{}}}`
	e.mcpStatus(tk.Access, http.MethodPost, poll) // an open view is not activity
	e.clock.add(2 * time.Minute)
	e.g.pods.stopIdle(ctx)
	if e.cluster.scale["maria1"] != 0 {
		t.Fatal("not stopped")
	}
	starts := e.cluster.starts
	if s := e.mcpStatus(tk.Access, http.MethodGet, ""); s != 405 {
		t.Errorf("GET on a sleeping pod: %d", s)
	}
	if s := e.mcpStatus(tk.Access, http.MethodPost, poll); s != 404 {
		t.Errorf("poll on a sleeping pod: %d", s)
	}
	if e.cluster.starts != starts {
		t.Error("neither may wake it")
	}
	if s := e.mcpStatus(tk.Access, http.MethodPost, initialize); s != 200 || e.cluster.starts != starts+1 {
		t.Errorf("a request wakes it: %d", s)
	}
}

func TestReadyMeansReachable(t *testing.T) {
	pod := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	if !answers(context.Background(), pod.URL) {
		t.Error("a pod that answers is ready")
	}
	pod.Close()
	if answers(context.Background(), pod.URL) {
		t.Error("a pod that cannot be reached is not ready")
	}
}

func TestPodLimit(t *testing.T) {
	e := newEnv(t)
	for _, n := range []string{"alice1", "bobby1", "carol1"} { // 2 pods at most
		e.account(n)
	}
	tk := e.login("carol1")
	if s := e.mcpStatus(tk.Access, http.MethodPost, initialize); s != 503 {
		t.Fatalf("no room: %d", s)
	}
	e.clock.add(31 * time.Minute)
	e.g.pods.stopIdle(context.Background())
	if s := e.mcpStatus(tk.Access, http.MethodPost, initialize); s != 200 {
		t.Fatalf("room again: %d", s)
	}
}

func TestPages(t *testing.T) {
	e := newEnv(t)
	resp, body := e.get(e.browser(), e.srv.URL+"/")
	for _, want := range []string{">ChatGPT</button>", "modal=add-custom-connector", "connectorName=Trustant", "<code>" + e.srv.URL + "/mcp</code>",
		`src="/static/codex.png"`, "Open the menu", "Streamable HTTP", "After installing", "<code>Show Trustant app</code>"} {
		if !strings.Contains(body, want) {
			t.Errorf("home page lacks %q", want)
		}
	}
	for _, gone := range []string{"Claude Code", "claude mcp add", "Codex"} {
		if strings.Contains(body, gone) {
			t.Errorf("home page still has %q", gone)
		}
	}
	if n := strings.Count(body, `class="step"`); n != 8 {
		t.Errorf("%d ChatGPT steps, want 8", n)
	}
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") || resp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Error("security headers")
	}
	// The trustant.ai look: the logo and the Inter font, served by the gateway.
	if !strings.Contains(body, `src="/static/logo-trustant.png"`) || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "font-src 'self'") {
		t.Error("home page lacks the logo or the font-src policy")
	}
	for path, want := range map[string]int{"/static/logo-trustant.png": 200, "/static/InterVariable.woff2": 200, "/static/codex.png": 200, "/static/": 404} {
		if resp, _ := e.get(e.browser(), e.srv.URL+path); resp.StatusCode != want {
			t.Errorf("%s: %d, want %d", path, resp.StatusCode, want)
		}
	}
	_, body = e.get(e.browser(), e.srv.URL+"/reset?token="+url.QueryEscape(`"><script>alert(1)</script>`))
	if strings.Contains(body, "<script>alert") {
		t.Error("not escaped")
	}
	if resp, _ := e.get(e.browser(), e.srv.URL+"/nothing"); resp.StatusCode != 404 {
		t.Error("unknown pages")
	}
}

func TestFastmail(t *testing.T) {
	var sent []string
	refuse := false
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		if r.Method == http.MethodGet {
			fmt.Fprintf(w, `{"apiUrl":%q,"primaryAccounts":{%q:"a",%q:"a"}}`, srv.URL+"/api", jmapMail, jmapSubmission)
			return
		}
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "Mailbox/query") {
			io.WriteString(w, `{"methodResponses":[["Mailbox/query",{"ids":["drafts"]},"0"],["Identity/get",{"list":[{"id":"i0","email":"me@example.com"},{"id":"i1","email":"noreply@example.com"}]},"1"]]}`)
			return
		}
		sent = append(sent, string(b))
		if refuse {
			io.WriteString(w, `{"methodResponses":[["Email/set",{"created":{"m":{"id":"e"}}},"0"],["EmailSubmission/set",{"notCreated":{"s":{"type":"forbiddenFrom"}}},"1"]]}`)
			return
		}
		io.WriteString(w, `{"methodResponses":[["Email/set",{"created":{"m":{"id":"e"}}},"0"],["EmailSubmission/set",{"created":{"s":{"id":"s"}}},"1"],["Email/set",{"destroyed":["e"]},"1"]]}`)
	}))
	defer srv.Close()
	f := newFastmail("tok", "noreply@example.com", srv.URL)
	m := Mail{To: "a@example.com", Subject: "s", Text: "t", HTML: "h"}
	if err := f.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sent[0], `"cc"`) || strings.Contains(sent[0], `"bcc"`) || !strings.Contains(sent[0], `"identityId":"i1"`) {
		t.Errorf("request: %s", sent[0])
	}
	refuse = true
	if err := f.Send(context.Background(), m); err == nil {
		t.Error("a refused submission is an error")
	}
	f.from = "other@else.com"
	if err := f.Send(context.Background(), m); err == nil || !strings.Contains(err.Error(), "not an identity") {
		t.Error(err)
	}
	f.token = "bad"
	if err := f.Send(context.Background(), m); err == nil || strings.Contains(err.Error(), "bad") {
		t.Errorf("an error without the token: %v", err)
	}
}

func TestConfig(t *testing.T) {
	m := map[string]string{"DOMAIN": "try.example.com", "PROVISIONING_TOKEN": "p", "USER_IMAGE": "i", "FASTMAIL_TOKEN": "f", "MAIL_FROM": "a@b.c"}
	get := func(k string) string { return m[k] }
	c, err := loadConfig(get)
	if err != nil || c.Lifetime != 24*time.Hour || c.MailNotify != "info@trustant.ai" || c.MaxPods != 20 || c.appURL("x") != "https://x.try.example.com" {
		t.Fatalf("%+v %v", c, err)
	}
	for k := range m {
		v := m[k]
		m[k] = ""
		if _, err := loadConfig(get); err == nil {
			t.Errorf("%s is required", k)
		}
		m[k] = v
	}
	m["LIFETIME"] = "1 day"
	if _, err := loadConfig(get); err == nil {
		t.Error("invalid duration")
	}
}

// TestUserPodManifests guards the isolation of the user pods.
func TestUserPodManifests(t *testing.T) {
	k := &kubeCluster{cfg: Config{Domain: "try.example.com", OpsDomain: "miniops.me", OpsNamespace: "openserverless", PodNamespace: "trustant-users",
		UserImage: "img", PodCPU: "1", PodMemory: "2Gi"}}
	all, _ := json.Marshal(k.manifests(Account{Name: "maria1", PodToken: "tok"}, "pw", "10.43.0.9")[3].body)
	for _, want := range []string{`"automountServiceAccountToken":false`, `"runAsNonRoot":true`, `"allowPrivilegeEscalation":false`, `"drop":["ALL"]`,
		`"memory":"2Gi"`, `"replicas":0`, `"maria1.miniops.me"`, `"openserverless.svc.cluster.local"`, `"subPath":"workbench"`} {
		if !strings.Contains(string(all), want) {
			t.Errorf("the Deployment lacks %s", want)
		}
	}
	if strings.Contains(string(all), `"pw"`) || strings.Contains(string(all), `"tok"`) {
		t.Error("secrets belong in the Secret")
	}
}
