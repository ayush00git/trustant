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

// accounts.go creates accounts and removes them one day later.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	provisionTimeout = 5 * time.Minute
	resetTTL         = time.Hour
	minPassword      = 10
	maxPassword      = 128
)

var (
	// The app name, and a subset of what OpenServerless accepts as a user.
	namePattern = regexp.MustCompile(`^[a-z][a-z0-9]{5,19}$`)
	// What the provisioning API accepts: an ASCII dot-atom local part.
	emailPattern = regexp.MustCompile(`^[a-z0-9_+-]+(\.[a-z0-9_+-]+)*@[a-z0-9-]+(\.[a-z0-9-]+)*\.[a-z]{2,}$`)
)

// reservedNames would be, or look like, a part of the service:
// <name>.<domain> is a public address.
var reservedNames = map[string]bool{"truacp": true, "stream": true, "streamer": true, "admin1": true, "administrator": true,
	"support": true, "security": true, "account": true, "accounts": true, "signin": true, "signup": true, "activate": true,
	"openserverless": true, "nuvolaris": true, "whisksystem": true, "apihost": true, "minio1": true, "seaweedfs": true,
	"postgres": true, "postgresql": true, "couchdb": true, "milvus": true, "mongodb": true, "registry": true, "traefik": true,
	"system": true, "public": true, "kubernetes": true, "anthropic": true, "claude": true, "chatgpt": true, "openai": true}

func reservedName(name string) bool {
	return reservedNames[name] || strings.Contains(name, "trustant") || strings.Contains(name, "trustable")
}

func validateSignup(email, name, password string) error {
	switch {
	case len(email) > 254 || strings.IndexByte(email, '@') > 64 || !emailPattern.MatchString(email):
		return errors.New("this email address is not valid")
	case !namePattern.MatchString(name):
		return errors.New("the user name must be 6 to 20 lowercase letters or digits, starting with a letter")
	case reservedName(name):
		return errNameTaken
	}
	return validatePassword(password)
}

func validatePassword(password string) error {
	if n := utf8.RuneCountInString(password); n < minPassword || len(password) > maxPassword {
		return fmt.Errorf("the password must have at least %d characters", minPassword)
	}
	return nil
}

// suggestName proposes a user name for an email: the letters and digits before
// the @, plus the first number that makes it free.
func (g *Gateway) suggestName(email string) string {
	local, _, _ := strings.Cut(strings.ToLower(email), "@")
	var b strings.Builder
	for _, c := range local {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9' && b.Len() > 0) {
			b.WriteRune(c)
		}
	}
	base := b.String()
	if len(base) > 16 {
		base = base[:16]
	}
	if len(base) < 5 {
		base += "app"
	}
	for len(base) < 5 {
		base += "x"
	}
	for i := 1; i < 10000; i++ {
		if name := fmt.Sprintf("%s%d", base, i); !reservedName(name) && g.store.nameFree(name) {
			return name
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// Limits
// ---------------------------------------------------------------------------

// limiter counts events per key in a sliding window, in memory.
type limiter struct {
	mu     sync.Mutex
	window time.Duration
	events map[string][]time.Time
}

func newLimiter(window time.Duration) *limiter {
	return &limiter{window: window, events: map[string][]time.Time{}}
}

func (l *limiter) count(key string, now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.liveLocked(key, now))
}

func (l *limiter) liveLocked(key string, now time.Time) []time.Time {
	ev := l.events[key]
	for len(ev) > 0 && now.Sub(ev[0]) >= l.window {
		ev = ev[1:]
	}
	if len(ev) == 0 {
		delete(l.events, key)
	} else {
		l.events[key] = ev
	}
	return ev
}

// take records an event unless the key is at its limit already.
func (l *limiter) take(key string, max int, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.events) > 10000 { // forget the idle keys
		for k := range l.events {
			l.liveLocked(k, now)
		}
	}
	ev := l.liveLocked(key, now)
	if len(ev) >= max {
		return false
	}
	l.events[key] = append(ev, now)
	return true
}

func (l *limiter) clear(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.events, key)
}

// clientAddr is the visitor's address, or "" when the proxies hide it. Traefik
// drops what the client sent in X-Forwarded-For and puts the address it sees,
// nginx appends Traefik's: the last public one is the visitor. With Traefik's
// service on externalTrafficPolicy Cluster there is none, and limits per
// address must not apply: they would hit everybody at once.
func clientAddr(r *http.Request) string {
	parts := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		ip := net.ParseIP(strings.TrimSpace(parts[i]))
		if ip == nil || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			continue
		}
		if ip.To4() == nil { // one household has a whole /64
			return ip.Mask(net.CIDRMask(64, 128)).String()
		}
		return ip.String()
	}
	return ""
}

// ---------------------------------------------------------------------------
// Creation
// ---------------------------------------------------------------------------

// signup reserves the account and creates everything in the background; the
// waiting page follows it with signupStatus.
func (g *Gateway) signup(email, name, password, addr string) error {
	email, name = strings.ToLower(strings.TrimSpace(email)), strings.ToLower(strings.TrimSpace(name))
	if err := validateSignup(email, name, password); err != nil {
		return err
	}
	// Cheap checks first, so a typo does not use up the visitor's attempts.
	if a, ok := g.store.account(email); ok && a.State != stateRemoving {
		return errEmailTaken
	}
	if !g.store.nameFree(name) {
		return errNameTaken
	}
	// Any user with this name found later is ours, so removal may delete it.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if exists, err := g.cluster.UserExists(ctx, name); err != nil {
		log.Printf("looking up user %s: %v", name, err)
		return errors.New("the server is not available now: try again in a few minutes")
	} else if exists {
		return errNameTaken
	}
	now := g.now()
	if addr != "" && !g.signups.take("addr "+addr, g.cfg.SignupsPerAddr, now) {
		return errors.New("too many accounts created from your network: try again in an hour")
	}
	if !g.signups.take("all", g.cfg.SignupsPerHour, now) {
		return errors.New("too many people are signing up now: try again in an hour")
	}
	a := &Account{Name: name, Email: email, Password: hashPassword(password), PodToken: randomToken(),
		State: stateCreating, Created: now, Removal: now.Add(g.cfg.Lifetime).Truncate(time.Second)}
	if err := g.store.reserve(a, g.cfg.MaxAccounts); err != nil {
		return err
	}
	g.mu.Lock()
	delete(g.failures, name)
	g.mu.Unlock()
	account := *a
	g.work.Add(1)
	go func() {
		defer g.work.Done()
		g.create(account)
	}()
	return nil
}

func (g *Gateway) create(a Account) {
	ctx, cancel := context.WithTimeout(context.Background(), provisionTimeout)
	defer cancel()
	opsPassword := randomToken()
	err := g.cluster.CreateUser(ctx, a.Name, a.Email, opsPassword)
	if err == nil {
		err = g.cluster.CreatePod(ctx, a, opsPassword)
	}
	var link string
	if err == nil {
		if werr := g.pods.warm(ctx, a.Name); werr != nil {
			log.Printf("%s: not started now: %v", a.Name, werr) // it starts at the first request
		}
		link, err = g.store.newGrant("activate", a.Name, g.cfg.Lifetime)
	}
	if err == nil { // before the mail: the link may be used at once
		err = g.store.setState(a.Name, statePending, stateCreating)
	}
	if err == nil {
		if err = g.mail.Send(ctx, activationMail(g.cfg, a, link)); err != nil {
			err = fmt.Errorf("the activation email could not be sent: %w", err)
		}
	}
	if err != nil {
		log.Printf("creating %s failed: %v", a.Name, err)
		message := "Your application could not be created. Try again in a few minutes."
		if errors.Is(err, errNameTaken) {
			message = "The user name " + a.Name + " is already taken: choose another one."
		}
		g.mu.Lock()
		g.failures[a.Name] = message
		g.mu.Unlock()
		if errors.Is(err, errNameTaken) { // nothing was created
			if err := g.store.forget(a.Name, true); err != nil {
				log.Printf("%s: %v", a.Name, err)
			}
			return
		}
		if err := g.store.setState(a.Name, stateRemoving, stateCreating, statePending); err != nil {
			log.Printf("%s: %v", a.Name, err)
			return
		}
		g.remove(a.Name)
		return
	}
	log.Printf("created %s, removal %s", a.Name, a.Removal.Format(time.RFC3339))
	if err := g.mail.Send(ctx, registrationNotice(g.cfg, a)); err != nil {
		log.Printf("registration notice for %s not sent: %v", a.Name, err)
	}
}

// activate is the confirmation of the mail link.
func (g *Gateway) activate(secret string) (Account, error) {
	name, ok := g.store.grant("activate", secret)
	if !ok {
		return Account{}, errors.New("This link is not valid any more. Sign in to get a new one.")
	}
	if err := g.store.setState(name, stateActive, statePending, stateActive); err != nil {
		return Account{}, errors.New("This account is not available any more.")
	}
	g.store.dropGrant(secret)
	a, _ := g.store.account(name)
	return a, nil
}

func (g *Gateway) setPassword(secret, password string) error {
	if err := validatePassword(password); err != nil {
		return err
	}
	name, ok := g.store.grant("reset", secret)
	if !ok {
		return errors.New("this link is not valid any more: ask for a new one")
	}
	hash := hashPassword(password)
	// Whoever knew the old password is out: tokens, sessions and links go too.
	if err := g.store.forget(name, false); err != nil {
		return err
	}
	return g.store.update(func(s *state) error {
		a := s.Accounts[name]
		if a == nil {
			return errNoAccount
		}
		a.Password = hash
		return nil
	})
}

// ---------------------------------------------------------------------------
// Removal
// ---------------------------------------------------------------------------

// remove deletes an account in the removing state. When something fails the
// account stays, and the cleanup job tries again.
func (g *Gateway) remove(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), provisionTimeout)
	defer cancel()
	if err := g.store.forget(name, false); err != nil { // first of all, nobody gets in
		log.Printf("removing %s: %v", name, err)
		return
	}
	err := g.cluster.DeletePod(ctx, name)
	if err == nil {
		err = g.cluster.DeleteUser(ctx, name)
	}
	if err != nil {
		log.Printf("removing %s failed, trying again later: %v", name, err)
		return
	}
	g.pods.forget(name)
	if err := g.store.forget(name, true); err != nil {
		log.Printf("removing %s: %v", name, err)
		return
	}
	log.Printf("removed %s", name)
}

// cleanup removes the accounts whose day is over and the ones left half made
// or half removed by a restart.
func (g *Gateway) cleanup(starting bool) {
	now := g.now()
	for _, a := range g.store.accounts() {
		if a.State != stateRemoving && now.Before(a.Removal) && !(starting && a.State == stateCreating) {
			continue
		}
		if a.State == stateCreating && !starting {
			continue // create ends by itself, well before the removal
		}
		if a.State != stateRemoving {
			if err := g.store.setState(a.Name, stateRemoving, a.State); err != nil {
				log.Printf("%s: %v", a.Name, err)
				continue
			}
		}
		g.remove(a.Name)
	}
	if err := g.store.prune(); err != nil {
		log.Printf("pruning: %v", err)
	}
}
