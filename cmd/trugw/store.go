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

// store.go keeps the gateway's state in one JSON file on its volume, written
// atomically: accounts, OAuth tokens, mail links and browser sessions. Only
// hashes of the secrets given to users are stored. One replica only.

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Account states.
const (
	stateCreating = "creating" // the OpenServerless user and the pod are being made
	statePending  = "pending"  // created, waiting for the mail link
	stateActive   = "active"
	stateRemoving = "removing"
)

type Account struct {
	Name     string    `json:"name"`
	Email    string    `json:"email"`
	Password string    `json:"password"` // pbkdf2-sha256$<iterations>$<salt>$<hash>
	PodToken string    `json:"pod_token"`
	State    string    `json:"state"`
	Created  time.Time `json:"created"`
	Removal  time.Time `json:"removal"`
}

// Token is an OAuth access or refresh token, stored under its hash.
type Token struct {
	Kind    string    `json:"kind"` // access, refresh
	User    string    `json:"user"`
	Client  string    `json:"client"`
	Family  string    `json:"family"` // all tokens born of one sign-in
	Expires time.Time `json:"expires"`
	Rotated time.Time `json:"rotated,omitzero"`
}

// Grant is a mail link or a browser session, stored under its hash.
type Grant struct {
	Kind    string    `json:"kind"` // activate, reset, session
	User    string    `json:"user"`
	Expires time.Time `json:"expires"`
}

type state struct {
	ClientKey string              `json:"client_key"` // signs the OAuth client ids
	Accounts  map[string]*Account `json:"accounts"`
	Tokens    map[string]*Token   `json:"tokens"`
	Grants    map[string]*Grant   `json:"grants"`
	// UsedNames cannot be taken again: OpenServerless retains deleted names.
	UsedNames map[string]time.Time `json:"used_names"`
}

type Store struct {
	mu   sync.Mutex
	path string
	s    state
	now  func() time.Time
}

func openStore(path string, now func() time.Time) (*Store, error) {
	st := &Store{path: path, now: now}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err == nil {
		// Never start over an unreadable file: it lists what must be removed.
		if err := json.Unmarshal(data, &st.s); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	if st.s.Accounts == nil {
		st.s.Accounts = map[string]*Account{}
	}
	if st.s.Tokens == nil {
		st.s.Tokens = map[string]*Token{}
	}
	if st.s.Grants == nil {
		st.s.Grants = map[string]*Grant{}
	}
	if st.s.UsedNames == nil {
		st.s.UsedNames = map[string]time.Time{}
	}
	if st.s.ClientKey == "" {
		st.s.ClientKey = randomToken()
	}
	return st, st.saveLocked()
}

func (st *Store) saveLocked() error {
	data, err := json.MarshalIndent(&st.s, "", " ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(st.path), ".state-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), st.path)
}

// update runs fn on the state and saves it when fn succeeds. fn must check
// before it changes anything.
func (st *Store) update(fn func(s *state) error) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if err := fn(&st.s); err != nil {
		return err
	}
	return st.saveLocked()
}

// account returns a copy of the account called name, or with that email.
func (st *Store) account(nameOrEmail string) (Account, bool) {
	key := strings.ToLower(strings.TrimSpace(nameOrEmail))
	st.mu.Lock()
	defer st.mu.Unlock()
	if a := st.s.Accounts[key]; a != nil {
		return *a, true
	}
	if strings.Contains(key, "@") {
		for _, a := range st.s.Accounts {
			if a.Email == key {
				return *a, true
			}
		}
	}
	return Account{}, false
}

func (st *Store) accounts() []Account {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]Account, 0, len(st.s.Accounts))
	for _, a := range st.s.Accounts {
		out = append(out, *a)
	}
	return out
}

func (st *Store) setState(name, to string, from ...string) error {
	return st.update(func(s *state) error {
		a := s.Accounts[name]
		if a == nil {
			return errNoAccount
		}
		for _, f := range from {
			if a.State == f {
				a.State = to
				return nil
			}
		}
		return fmt.Errorf("account %s is %s", name, a.State)
	})
}

var (
	errNoAccount  = errors.New("no such account")
	errEmailTaken = errors.New("there is already an account with this email: sign in, or use Forgot password")
	errNameTaken  = errors.New("this user name is already taken: choose another one")
	errFull       = errors.New("the test server is full: try again later")
)

// reserve adds a new account in the creating state. Under the store's lock, so
// two sign-ups can take neither the same name nor the same email.
func (st *Store) reserve(a *Account, max int) error {
	return st.update(func(s *state) error {
		for _, other := range s.Accounts {
			if other.Email == a.Email {
				return errEmailTaken
			}
		}
		if _, used := s.UsedNames[a.Name]; used || s.Accounts[a.Name] != nil {
			return errNameTaken
		}
		if len(s.Accounts) >= max {
			return errFull
		}
		s.Accounts[a.Name] = a
		return nil
	})
}

func (st *Store) nameFree(name string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	_, used := st.s.UsedNames[name]
	return !used && st.s.Accounts[name] == nil
}

// forget drops what lets a user in (tokens, links, sessions) and, with the
// account gone from the cluster, the account. The name stays used.
func (st *Store) forget(name string, dropAccount bool) error {
	return st.update(func(s *state) error {
		for k, t := range s.Tokens {
			if t.User == name {
				delete(s.Tokens, k)
			}
		}
		for k, g := range s.Grants {
			if g.User == name {
				delete(s.Grants, k)
			}
		}
		if dropAccount {
			delete(s.Accounts, name)
			s.UsedNames[name] = st.now()
		}
		return nil
	})
}

// prune drops expired tokens and grants.
func (st *Store) prune() error {
	return st.update(func(s *state) error {
		now := st.now()
		for k, t := range s.Tokens {
			if now.After(t.Expires) {
				delete(s.Tokens, k)
			}
		}
		for k, g := range s.Grants {
			if now.After(g.Expires) {
				delete(s.Grants, k)
			}
		}
		return nil
	})
}

// newGrant makes a link or session secret; a new link replaces the older ones
// of its kind.
func (st *Store) newGrant(kind, user string, ttl time.Duration) (string, error) {
	secret := randomToken()
	err := st.update(func(s *state) error {
		a := s.Accounts[user]
		if a == nil {
			return errNoAccount
		}
		if kind != "session" {
			for k, g := range s.Grants {
				if g.Kind == kind && g.User == user {
					delete(s.Grants, k)
				}
			}
		}
		s.Grants[hashToken(secret)] = &Grant{Kind: kind, User: user, Expires: earliest(st.now().Add(ttl), a.Removal)}
		return nil
	})
	return secret, err
}

// grant returns the user of a valid link or session.
func (st *Store) grant(kind, secret string) (string, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	g := st.s.Grants[hashToken(secret)]
	if secret == "" || g == nil || g.Kind != kind || st.now().After(g.Expires) {
		return "", false
	}
	return g.User, true
}

func (st *Store) dropGrant(secret string) error {
	return st.update(func(s *state) error {
		delete(s.Grants, hashToken(secret))
		return nil
	})
}

func earliest(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// ---------------------------------------------------------------------------
// Secrets
// ---------------------------------------------------------------------------

func randomToken() string {
	b := make([]byte, 32)
	rand.Read(b) // never fails (crypto/rand)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

var passwordIterations = 600000 // tests lower it

func hashPassword(password string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	return encodePassword(password, salt, passwordIterations)
}

func encodePassword(password string, salt []byte, iterations int) string {
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, 32)
	if err != nil {
		panic(err) // only for invalid sizes
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", iterations, enc.EncodeToString(salt), enc.EncodeToString(key))
}

func checkPassword(stored, password string) bool {
	var iterations int
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	if _, err := fmt.Sscanf(parts[1], "%d", &iterations); err != nil || iterations < 1 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(stored), []byte(encodePassword(password, salt, iterations))) == 1
}
