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

// pages.go is what people see: the home page, sign-in, sign-up, the page that
// waits for the activation, and the two pages the mail links open.

import (
	"context"
	"embed"
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

//go:embed pages/*.html
var pageFiles embed.FS

var pages = template.Must(template.ParseFS(pageFiles, "pages/*.html"))

// The trustant.ai look: its logo and its Inter font, served from the binary
// (no remote font service).
//
//go:embed static/logo-trustant.png static/codex.png static/InterVariable.woff2
var staticFiles embed.FS

const sessionCookie = "__Host-trugw" // __Host-: no <user>.<domain> page can set it

type pageData struct {
	Title, Error, Nonce string
	Domain, MCPURL      string
	ClaudeURL           string
	Auth                *authRequest
	Email, Name, Login  string
	Signup              bool
	Token, Message      string
	Removal             string
}

func (g *Gateway) render(w http.ResponseWriter, status int, page string, d pageData) {
	d.Nonce = randomToken()
	d.Domain, d.MCPURL = g.cfg.Domain, g.cfg.BaseURL+"/mcp"
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; script-src 'nonce-"+d.Nonce+"'")
	h.Set("Referrer-Policy", "no-referrer") // links carry their secret in the address
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Strict-Transport-Security", "max-age=31536000")
	w.WriteHeader(status)
	if err := pages.ExecuteTemplate(w, page, d); err != nil {
		log.Printf("page %s: %v", page, err)
	}
}

func (g *Gateway) errorPage(w http.ResponseWriter, status int, message string) {
	g.render(w, status, "message.html", pageData{Title: "Something went wrong", Error: message})
}

func (g *Gateway) registerPages(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", g.handleHome)
	static := http.FileServerFS(staticFiles)
	mux.Handle("GET /static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r) // no directory listing
			return
		}
		if strings.HasSuffix(r.URL.Path, ".woff2") {
			w.Header().Set("Content-Type", "font/woff2")
		}
		static.ServeHTTP(w, r)
	}))
	mux.HandleFunc("GET /oauth/authorize", g.handleAuthorize)
	mux.HandleFunc("GET /oauth/suggest", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"name": g.suggestName(r.FormValue("email"))})
	})
	mux.HandleFunc("GET /oauth/status", g.handleStatus)
	mux.HandleFunc("GET /forgot", func(w http.ResponseWriter, r *http.Request) {
		g.render(w, http.StatusOK, "forgot.html", pageData{Title: "Forgot password"})
	})
	mux.HandleFunc("GET /activate", func(w http.ResponseWriter, r *http.Request) {
		// Only a button: mail scanners open links.
		g.render(w, http.StatusOK, "activate.html", pageData{Title: "Activate your account", Token: r.FormValue("token")})
	})
	mux.HandleFunc("GET /reset", func(w http.ResponseWriter, r *http.Request) {
		g.render(w, http.StatusOK, "reset.html", pageData{Title: "Choose a new password", Token: r.FormValue("token")})
	})
	// The users' published pages are on subdomains, the same site for a
	// cookie: forms are accepted from this very origin only.
	guard := http.NewCrossOriginProtection()
	post := func(path string, h http.HandlerFunc) {
		mux.Handle("POST "+path, guard.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
			if err := r.ParseForm(); err != nil {
				g.errorPage(w, http.StatusBadRequest, "The form could not be read.")
				return
			}
			h(w, r)
		})))
	}
	post("/oauth/signin", g.handleSignin)
	post("/oauth/signup", g.handleSignup)
	post("/oauth/resend", g.handleResend)
	post("/oauth/continue", g.handleContinue)
	post("/forgot", g.handleForgot)
	post("/activate", g.handleActivate)
	post("/reset", g.handleReset)
}

func (g *Gateway) handleHome(w http.ResponseWriter, r *http.Request) {
	q := url.Values{"modal": {"add-custom-connector"}, "connectorName": {"Trustant"}, "connectorUrl": {g.cfg.BaseURL + "/mcp"}}
	g.render(w, http.StatusOK, "home.html", pageData{Title: "Build your app from your chat",
		ClaudeURL: "https://claude.ai/customize/connectors?" + q.Encode()})
}

// authRequestOf validates the OAuth request of a page; false means it answered.
func (g *Gateway) authRequestOf(w http.ResponseWriter, r *http.Request, form url.Values) (authRequest, bool) {
	q, code, err := g.parseAuthRequest(form)
	if err == nil {
		return q, true
	}
	if code != "" {
		g.redirectBack(w, r, q, url.Values{"error": {code}, "error_description": {err.Error()}})
	} else {
		g.errorPage(w, http.StatusBadRequest, err.Error())
	}
	return q, false
}

// handleAuthorize always asks for the password, also to a signed-in browser:
// nothing is ever granted without the user acting.
func (g *Gateway) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	if q, ok := g.authRequestOf(w, r, r.URL.Query()); ok {
		g.render(w, http.StatusOK, "signin.html", pageData{Title: "Sign in to Trustant", Auth: &q})
	}
}

const badLogin = "Wrong user name or password."

// verifyLogin checks a password, as slowly for an account that does not exist.
func (g *Gateway) verifyLogin(login, password, addr string) (Account, error) {
	login = strings.ToLower(strings.TrimSpace(login))
	now := g.now()
	a, ok := g.store.account(login)
	key := login
	if ok {
		key = a.Name // by name or by email, the same attempts
	}
	if g.logins.count("user "+key, now) >= 10 || (addr != "" && g.logins.count("addr "+addr, now) >= 30) {
		return a, errors.New("Too many attempts: try again in a quarter of an hour.")
	}
	stored := a.Password
	if !ok {
		stored = dummyPassword()
	}
	g.hashing <- struct{}{}
	match := len(password) <= maxPassword && checkPassword(stored, password)
	<-g.hashing
	if !ok || !match || a.State == stateRemoving {
		g.logins.take("user "+key, 1000, now)
		if addr != "" {
			g.logins.take("addr "+addr, 1000, now)
		}
		return Account{}, errors.New(badLogin)
	}
	g.logins.clear("user " + key)
	return a, nil
}

func dummyPassword() string { return encodePassword("", make([]byte, 16), passwordIterations) }

func (g *Gateway) handleSignin(w http.ResponseWriter, r *http.Request) {
	q, ok := g.authRequestOf(w, r, r.PostForm)
	if !ok {
		return
	}
	login := r.PostForm.Get("login")
	a, err := g.verifyLogin(login, r.PostForm.Get("password"), clientAddr(r))
	if err != nil {
		d := pageData{Title: "Sign in to Trustant", Auth: &q, Login: login, Error: err.Error()}
		if strings.Contains(login, "@") {
			d.Email = login
		}
		g.render(w, http.StatusUnauthorized, "signin.html", d)
		return
	}
	if a.State != stateActive {
		g.waitPage(w, q, a, "")
		return
	}
	g.grantCode(w, r, q, a.Name)
}

func (g *Gateway) handleSignup(w http.ResponseWriter, r *http.Request) {
	q, ok := g.authRequestOf(w, r, r.PostForm)
	if !ok {
		return
	}
	email, name := strings.ToLower(strings.TrimSpace(r.PostForm.Get("email"))), strings.ToLower(strings.TrimSpace(r.PostForm.Get("name")))
	if err := g.signup(email, name, r.PostForm.Get("password"), clientAddr(r)); err != nil {
		msg := err.Error()
		g.render(w, http.StatusBadRequest, "signin.html", pageData{Title: "Create your Trustant account", Auth: &q, Signup: true,
			Email: email, Name: name, Error: strings.ToUpper(msg[:1]) + msg[1:] + "."})
		return
	}
	a, ok := g.store.account(name)
	if !ok {
		a = Account{Name: name, Email: email, Removal: g.now().Add(g.cfg.Lifetime)} // failed already: the page will say so
	}
	g.waitPage(w, q, a, "")
}

// waitPage waits for the activation. The session it sets belongs to somebody
// who just gave the password.
func (g *Gateway) waitPage(w http.ResponseWriter, q authRequest, a Account, message string) {
	if secret, err := g.store.newGrant("session", a.Name, g.cfg.Lifetime); err == nil {
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: secret, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	}
	g.renderWait(w, q, a, message)
}

func (g *Gateway) renderWait(w http.ResponseWriter, q authRequest, a Account, message string) {
	g.render(w, http.StatusOK, "wait.html", pageData{Title: "Check your email", Auth: &q, Email: a.Email, Name: a.Name,
		Message: message, Removal: a.Removal.UTC().Format(whenFormat)})
}

func (g *Gateway) session(r *http.Request) (Account, string, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return Account{}, "", false
	}
	name, ok := g.store.grant("session", c.Value)
	if !ok {
		return Account{}, "", false
	}
	a, ok := g.store.account(name)
	return a, c.Value, ok
}

// handleStatus is polled by the waiting page.
func (g *Gateway) handleStatus(w http.ResponseWriter, r *http.Request) {
	if a, _, ok := g.session(r); ok && a.State != stateRemoving {
		writeJSON(w, http.StatusOK, map[string]string{"state": a.State})
		return
	}
	g.mu.Lock()
	failure := g.failures[r.FormValue("name")]
	g.mu.Unlock()
	if failure == "" {
		failure = "This page has expired. Connect Trustant again."
	}
	writeJSON(w, http.StatusOK, map[string]string{"state": "failed", "message": failure})
}

func (g *Gateway) handleResend(w http.ResponseWriter, r *http.Request) {
	q, ok := g.authRequestOf(w, r, r.PostForm)
	if !ok {
		return
	}
	a, _, ok := g.session(r)
	if !ok {
		g.errorPage(w, http.StatusForbidden, "This page has expired. Connect Trustant again.")
		return
	}
	message := "We sent the email again."
	switch {
	case a.State != statePending:
		message = ""
	case !g.mails.take(a.Name, 3, g.now()):
		message = "We already sent it several times: look in the spam folder, or try again in an hour."
	default:
		secret, err := g.store.newGrant("activate", a.Name, g.cfg.Lifetime)
		if err == nil {
			err = g.mail.Send(r.Context(), activationMail(g.cfg, a, secret))
		}
		if err != nil {
			log.Printf("resending to %s: %v", a.Name, err)
			message = "The email could not be sent: try again in a few minutes."
		}
	}
	g.renderWait(w, q, a, message)
}

// handleContinue returns to Claude after the activation.
func (g *Gateway) handleContinue(w http.ResponseWriter, r *http.Request) {
	q, ok := g.authRequestOf(w, r, r.PostForm)
	if !ok {
		return
	}
	a, secret, ok := g.session(r)
	if !ok || a.State != stateActive {
		g.errorPage(w, http.StatusForbidden, "This account is not active yet.")
		return
	}
	g.store.dropGrant(secret) // one use
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", Secure: true, HttpOnly: true, MaxAge: -1})
	g.grantCode(w, r, q, a.Name)
}

func (g *Gateway) handleActivate(w http.ResponseWriter, r *http.Request) {
	a, err := g.activate(r.PostForm.Get("token"))
	if err != nil {
		g.errorPage(w, http.StatusBadRequest, err.Error())
		return
	}
	g.render(w, http.StatusOK, "message.html", pageData{Title: "Your account is active",
		Message: "Go back to the page where you signed up: it continues by itself. If you closed it, connect Trustant again and sign in as " + a.Name + "."})
}

// handleForgot answers the same whether the account exists or not.
func (g *Gateway) handleForgot(w http.ResponseWriter, r *http.Request) {
	email := strings.ToLower(strings.TrimSpace(r.PostForm.Get("email")))
	if a, ok := g.store.account(email); ok && (a.State == stateActive || a.State == statePending) && g.mails.take(a.Name, 3, g.now()) {
		if secret, err := g.store.newGrant("reset", a.Name, resetTTL); err == nil {
			g.work.Add(1)
			go func() { // in the background: the time taken would tell
				defer g.work.Done()
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				if err := g.mail.Send(ctx, resetMail(g.cfg, a, secret)); err != nil {
					log.Printf("reset mail for %s: %v", a.Name, err)
				}
			}()
		}
	}
	g.render(w, http.StatusOK, "message.html", pageData{Title: "Check your email",
		Message: "If there is an account with this email, we sent it a link to choose a new password. It is valid for one hour."})
}

func (g *Gateway) handleReset(w http.ResponseWriter, r *http.Request) {
	token := r.PostForm.Get("token")
	if err := g.setPassword(token, r.PostForm.Get("password")); err != nil {
		msg := err.Error()
		g.render(w, http.StatusBadRequest, "reset.html", pageData{Title: "Choose a new password", Token: token, Error: strings.ToUpper(msg[:1]) + msg[1:] + "."})
		return
	}
	g.render(w, http.StatusOK, "message.html", pageData{Title: "Password changed", Message: "Connect Trustant again and sign in with the new password."})
}
