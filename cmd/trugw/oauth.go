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

// oauth.go is the OAuth 2.1 authorization server Claude, Claude Code and
// ChatGPT expect of a remote MCP server: metadata, dynamic client
// registration, authorization code with PKCE (S256), refresh token rotation.
// Public clients only. The pages a user sees are in pages.go.

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	codeTTL    = 5 * time.Minute
	accessTTL  = time.Hour
	reuseGrace = time.Minute // a retried refresh is not a theft
)

type authCode struct {
	User, Client, Redirect, Challenge string
	Expires                           time.Time
}

// authRequest is a validated /oauth/authorize request. It travels through the
// pages as hidden fields and is validated again at every step, so a gateway
// restart does not break a sign-up in progress.
type authRequest struct {
	ClientID, Redirect, State, Challenge, Resource string
}

func (q authRequest) values() url.Values {
	return url.Values{"response_type": {"code"}, "client_id": {q.ClientID}, "redirect_uri": {q.Redirect}, "state": {q.State},
		"code_challenge": {q.Challenge}, "code_challenge_method": {"S256"}, "resource": {q.Resource}}
}

func (q authRequest) Query() string { return q.values().Encode() }

// ---------------------------------------------------------------------------
// Clients: the id is the registration itself, signed, so nothing is stored
// and registrations cannot fill the disk.
// ---------------------------------------------------------------------------

func (g *Gateway) clientMAC(payload string) string {
	m := hmac.New(sha256.New, []byte(g.store.s.ClientKey)) // set once, at open
	m.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (g *Gateway) newClientID(redirects []string) string {
	data, _ := json.Marshal(redirects)
	payload := base64.RawURLEncoding.EncodeToString(data)
	return payload + "." + g.clientMAC(payload)
}

func (g *Gateway) clientRedirects(id string) ([]string, bool) {
	payload, mac, ok := strings.Cut(id, ".")
	if !ok || subtle.ConstantTimeCompare([]byte(mac), []byte(g.clientMAC(payload))) != 1 {
		return nil, false
	}
	data, err := base64.RawURLEncoding.DecodeString(payload)
	var redirects []string
	if err != nil || json.Unmarshal(data, &redirects) != nil {
		return nil, false
	}
	return redirects, true
}

func loopback(u *url.URL) bool {
	if u.Scheme != "http" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
}

// allowedRedirect: Claude, ChatGPT and programs on the user's own computer
// (Claude Code). Anything else could collect codes for a server we never saw.
func allowedRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || strings.Contains(raw, "#") {
		return false
	}
	if loopback(u) {
		return true
	}
	if u.Scheme != "https" || u.RawQuery != "" || strings.Contains(u.Path, "..") {
		return false
	}
	switch u.Host {
	case "claude.ai", "claude.com":
		return u.Path == "/api/mcp/auth_callback"
	case "chatgpt.com":
		return u.Path == "/connector_platform_oauth_redirect" || strings.HasPrefix(u.Path, "/connector/oauth/")
	}
	return false
}

// redirectRegistered matches exactly, but ignores the port of a loopback
// address, which a native client picks at each sign-in (RFC 8252 §7.3).
func redirectRegistered(registered []string, raw string) bool {
	if !allowedRedirect(raw) {
		return false
	}
	u, _ := url.Parse(raw)
	for _, r := range registered {
		if r == raw {
			return true
		}
		if v, err := url.Parse(r); err == nil && loopback(u) && loopback(v) && u.Hostname() == v.Hostname() &&
			u.EscapedPath() == v.EscapedPath() && u.RawQuery == v.RawQuery {
			return true
		}
	}
	return false
}

func oauthError(w http.ResponseWriter, status int, code, description string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": description})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func (g *Gateway) handleServerMetadata(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         g.cfg.BaseURL,
		"authorization_endpoint":                         g.cfg.BaseURL + "/oauth/authorize",
		"token_endpoint":                                 g.cfg.BaseURL + "/oauth/token",
		"registration_endpoint":                          g.cfg.BaseURL + "/oauth/register",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"code_challenge_methods_supported":               []string{"S256"},
		"authorization_response_iss_parameter_supported": true,
	})
}

func (g *Gateway) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RedirectURIs []string `json:"redirect_uris"`
		ClientName   string   `json:"client_name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "invalid JSON")
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > 5 {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "give 1 to 5 redirect_uris")
		return
	}
	for _, u := range req.RedirectURIs {
		if len(u) > 300 || !allowedRedirect(u) {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "only Claude, ChatGPT and localhost callbacks are accepted")
			return
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id": g.newClientID(req.RedirectURIs), "client_id_issued_at": g.now().Unix(), "client_name": req.ClientName,
		"redirect_uris": req.RedirectURIs, "token_endpoint_auth_method": "none",
		"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
	})
}

func (g *Gateway) validResource(res string) bool {
	res = strings.TrimRight(res, "/")
	return res == "" || res == g.cfg.BaseURL || res == g.cfg.BaseURL+"/mcp"
}

// parseAuthRequest validates the request carried by form. redirectErr is set
// when the error may be sent to the client's (valid) redirect.
func (g *Gateway) parseAuthRequest(form url.Values) (q authRequest, redirectErr string, err error) {
	q = authRequest{ClientID: form.Get("client_id"), Redirect: form.Get("redirect_uri"), State: form.Get("state"),
		Challenge: form.Get("code_challenge"), Resource: form.Get("resource")}
	registered, ok := g.clientRedirects(q.ClientID)
	if !ok {
		return q, "", errors.New("Unknown application. Remove the Trustant connector and add it again.")
	}
	if !redirectRegistered(registered, q.Redirect) {
		return q, "", errors.New("This application asked to return to an address it did not register.")
	}
	switch {
	case form.Get("response_type") != "code":
		return q, "unsupported_response_type", errors.New("response_type must be code")
	case form.Get("code_challenge_method") != "S256" || len(q.Challenge) != 43:
		return q, "invalid_request", errors.New("PKCE with S256 is required")
	case !g.validResource(q.Resource):
		return q, "invalid_target", errors.New("unknown resource")
	}
	return q, "", nil
}

// redirectBack sends the browser to the client with params added.
func (g *Gateway) redirectBack(w http.ResponseWriter, r *http.Request, q authRequest, params url.Values) {
	u, _ := url.Parse(q.Redirect) // validated
	query := u.Query()
	for k, v := range params {
		query[k] = v
	}
	if q.State != "" {
		query.Set("state", q.State)
	}
	query.Set("iss", g.cfg.BaseURL)
	u.RawQuery = query.Encode()
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
}

// grantCode ends a sign-in: only ever for an activated account.
func (g *Gateway) grantCode(w http.ResponseWriter, r *http.Request, q authRequest, user string) {
	a, ok := g.store.account(user)
	if !ok || a.State != stateActive {
		g.errorPage(w, http.StatusForbidden, "This account is not active.")
		return
	}
	code := randomToken()
	now := g.now()
	g.mu.Lock()
	for k, c := range g.codes {
		if now.After(c.Expires) {
			delete(g.codes, k)
		}
	}
	g.codes[hashToken(code)] = authCode{User: user, Client: q.ClientID, Redirect: q.Redirect, Challenge: q.Challenge, Expires: now.Add(codeTTL)}
	g.mu.Unlock()
	g.redirectBack(w, r, q, url.Values{"code": {code}})
}

func (g *Gateway) handleToken(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "invalid form")
		return
	}
	form := r.PostForm
	if _, ok := g.clientRedirects(form.Get("client_id")); !ok {
		oauthError(w, http.StatusUnauthorized, "invalid_client", "unknown client_id")
		return
	}
	if !g.validResource(form.Get("resource")) {
		oauthError(w, http.StatusBadRequest, "invalid_target", "unknown resource")
		return
	}
	switch form.Get("grant_type") {
	case "authorization_code":
		g.exchangeCode(w, form)
	case "refresh_token":
		g.refresh(w, form)
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "use authorization_code or refresh_token")
	}
}

func challengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (g *Gateway) exchangeCode(w http.ResponseWriter, form url.Values) {
	key := hashToken(form.Get("code"))
	g.mu.Lock()
	c, ok := g.codes[key]
	delete(g.codes, key) // one try
	g.mu.Unlock()
	challenge := challengeOf(form.Get("code_verifier"))
	if !ok || g.now().After(c.Expires) || c.Client != form.Get("client_id") || c.Redirect != form.Get("redirect_uri") ||
		subtle.ConstantTimeCompare([]byte(challenge), []byte(c.Challenge)) != 1 {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the code is invalid, expired or already used")
		return
	}
	g.issueTokens(w, c.User, c.Client, randomToken(), "")
}

var errInvalidGrant = errors.New("sign in again")

// refresh rotates: the old refresh token is marked, and using it again later
// than a retry would revokes every token of that sign-in.
func (g *Gateway) refresh(w http.ResponseWriter, form url.Values) {
	key := hashToken(form.Get("refresh_token"))
	g.store.mu.Lock()
	var t Token
	stored := g.store.s.Tokens[key]
	if stored != nil {
		t = *stored
	}
	g.store.mu.Unlock()
	if stored == nil || t.Kind != "refresh" || t.Client != form.Get("client_id") || g.now().After(t.Expires) {
		oauthError(w, http.StatusBadRequest, "invalid_grant", errInvalidGrant.Error())
		return
	}
	if !t.Rotated.IsZero() && g.now().Sub(t.Rotated) > reuseGrace {
		g.store.update(func(s *state) error {
			for k, other := range s.Tokens {
				if other.Family == t.Family {
					delete(s.Tokens, k)
				}
			}
			return nil
		})
		oauthError(w, http.StatusBadRequest, "invalid_grant", errInvalidGrant.Error())
		return
	}
	g.issueTokens(w, t.User, t.Client, t.Family, key)
}

// issueTokens stores and returns an access and a refresh token; rotated is the
// key of the refresh token they replace.
func (g *Gateway) issueTokens(w http.ResponseWriter, user, client, family, rotated string) {
	access, refresh := randomToken(), randomToken()
	now := g.now()
	var expires time.Time
	err := g.store.update(func(s *state) error {
		a := s.Accounts[user]
		if a == nil || a.State != stateActive {
			return errInvalidGrant
		}
		if rotated != "" {
			old := s.Tokens[rotated]
			if old == nil { // revoked meanwhile
				return errInvalidGrant
			}
			if old.Rotated.IsZero() {
				old.Rotated = now
			}
		}
		expires = earliest(now.Add(accessTTL), a.Removal)
		s.Tokens[hashToken(access)] = &Token{Kind: "access", User: user, Client: client, Family: family, Expires: expires}
		s.Tokens[hashToken(refresh)] = &Token{Kind: "refresh", User: user, Client: client, Family: family, Expires: a.Removal}
		return nil
	})
	if errors.Is(err, errInvalidGrant) {
		oauthError(w, http.StatusBadRequest, "invalid_grant", err.Error())
		return
	}
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "cannot store the token")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"access_token": access, "token_type": "Bearer",
		"expires_in": int(expires.Sub(now).Seconds()), "refresh_token": refresh})
}

// tokenUser is the active user of an access token.
func (g *Gateway) tokenUser(access string) (Account, time.Time, bool) {
	g.store.mu.Lock()
	defer g.store.mu.Unlock()
	t := g.store.s.Tokens[hashToken(access)]
	if t == nil || t.Kind != "access" || g.now().After(t.Expires) {
		return Account{}, time.Time{}, false
	}
	a := g.store.s.Accounts[t.User]
	if a == nil || a.State != stateActive || g.now().After(a.Removal) {
		return Account{}, time.Time{}, false
	}
	return *a, t.Expires, true
}
