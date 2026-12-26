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
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	trustantHost = "trustant.miniops.me"
	probeTimeout = 4 * time.Second
)

// vm is the Trustant VM. Requests carry the miniops.me host names but always
// dial current.ip: miniops.me is public DNS for 127.0.0.1.
type vm struct {
	port int
	dir  string
	goos string
	http *http.Transport

	mu     sync.Mutex
	token  string
	synced bool // the server holds our token
}

func newVM(port int) *vm {
	v := &vm{port: port, dir: supportDir(), goos: runtime.GOOS}
	v.http = &http.Transport{
		DialContext:        v.dial,
		DisableCompression: true,
		IdleConnTimeout:    30 * time.Second,
	}
	return v
}

func (v *vm) authority(host string) string {
	if v.port == 80 {
		return host
	}
	return host + ":" + strconv.Itoa(v.port)
}

func (v *vm) base() string { return "http://" + v.authority(trustantHost) }

// browserURL is the address to open Trustant at: 127.0.0.1 when something
// listens there (`trumcp --proxy`, issue #361, or WSL's localhost forwarding)
// or current.ip is unknown, else the nip.io form run.sh prints, on current.ip.
func (v *vm) browserURL() string {
	ip, err := v.ip()
	if err != nil || net.ParseIP(ip) == nil || v.local() {
		ip = "127.0.0.1"
	}
	return "http://" + v.authority("trustant."+ip+".nip.io") + "/"
}

// unavailable is an error whose text tells the user what to do. reached is
// false when the request certainly never got to Trustant.
type unavailable struct {
	msg     string
	reached bool
	action  string // how to start the VM, when that is what is missing
}

func (e *unavailable) Error() string {
	if e.action != "" {
		return e.msg + ". " + e.action
	}
	return e.msg
}

// startVM is the advice for a VM that is not active (issue #371).
func (v *vm) startVM() string {
	return "Tell the user that the Trustant VM is not active and recommend to start it: run " +
		startCommand(v.goos) + " in the Trustant folder, then try again (no need to restart this agent)"
}

func (v *vm) ip() (string, error) {
	path := filepath.Join(v.dir, "current.ip")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if v.goos == "windows" {
			// start.ps1: current.ip is inside WSL, which forwards localhost. The
			// name, not 127.0.0.1: Trustant listens on the IPv6 wildcard, so the
			// relay (wslrelay.exe) binds only [::1]:port on Windows, and the dialer
			// tries both ::1 and 127.0.0.1 for "localhost" (also mirrored networking).
			return "localhost", nil
		}
		return "", &unavailable{msg: fmt.Sprintf("Trustant is not installed or its VM was never started (%s is missing)", path), action: v.startVM()}
	}
	if err != nil {
		return "", &unavailable{msg: fmt.Sprintf("cannot read %s: %v", path, err)}
	}
	ip := strings.TrimSpace(string(data))
	if net.ParseIP(ip) == nil {
		return "", &unavailable{msg: fmt.Sprintf("%s does not hold an IP address (%q)", path, ip), action: v.startVM()}
	}
	return ip, nil
}

func (v *vm) dial(ctx context.Context, network, _ string) (net.Conn, error) {
	ip, err := v.ip()
	if err != nil {
		return nil, err
	}
	d := net.Dialer{Timeout: probeTimeout, KeepAlive: 15 * time.Second}
	c, err := d.DialContext(ctx, network, net.JoinHostPort(ip, strconv.Itoa(v.port)))
	if err == nil {
		return c, nil
	}
	if isRefused(err) {
		other := "--port 8910 (development)"
		if v.port != 80 {
			other = "no --port (production, 80)"
		}
		return nil, &unavailable{msg: fmt.Sprintf("the VM at %s is up but nothing listens on port %d: Trustant is not running there, or trumcp needs %s", ip, v.port, other), action: v.startVM()}
	}
	return nil, &unavailable{msg: fmt.Sprintf("the Trustant VM at %s:%d is not reachable (%v)", ip, v.port, err), action: v.startVM()}
}

func isRefused(err error) bool {
	// 10061 is WSAECONNREFUSED, which syscall.ECONNREFUSED does not match on Windows.
	var no syscall.Errno
	return errors.Is(err, syscall.ECONNREFUSED) ||
		(runtime.GOOS == "windows" && errors.As(err, &no) && no == 10061)
}

// request does one bounded API call and returns status and body.
func (v *vm) request(ctx context.Context, method, path, bearer string, body []byte) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, v.base()+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := v.http.RoundTrip(req) // no redirects: they would leave the VM
	if err != nil {
		v.http.CloseIdleConnections()
		return 0, nil, asUnavailable(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, nil, asUnavailable(err)
	}
	return resp.StatusCode, data, nil
}

func asUnavailable(err error) error {
	var u *unavailable
	if errors.As(err, &u) {
		return u
	}
	return &unavailable{msg: fmt.Sprintf("Trustant is not answering: %v", err), reached: true}
}

// check verifies that Trustant answers and holds our token. It PUTs only on a
// fingerprint mismatch: every PUT closes all the MCP sessions of the server.
func (v *vm) check(ctx context.Context) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	err := v.checkLocked(ctx)
	v.synced = err == nil
	return err
}

func (v *vm) checkLocked(ctx context.Context) error {
	code, body, err := v.request(ctx, http.MethodGet, "/api/v1/token", "", nil)
	if err != nil {
		return err
	}
	var state struct {
		Set         bool   `json:"set"`
		Fingerprint string `json:"fingerprint"`
	}
	if code != http.StatusOK || json.Unmarshal(body, &state) != nil || !state.Set {
		return &unavailable{msg: fmt.Sprintf("%s answers (HTTP %d) but not with the Trustant MCP API: Trustant is not deployed or still starting on port %d, or is too old", v.base(), code, v.port)}
	}
	if v.token, err = loadToken(v.dir); err != nil {
		return &unavailable{msg: err.Error()}
	}
	if state.Fingerprint == fingerprint(v.token) {
		return nil
	}
	payload, _ := json.Marshal(map[string]string{"token": v.token})
	code, body, err = v.request(ctx, http.MethodPut, "/api/v1/token", v.token, payload)
	if err != nil {
		return err
	}
	if code == http.StatusUnauthorized {
		return &unavailable{msg: fmt.Sprintf("Trustant refused the token because local login is enabled: copy %s to token.mcp in the Trustant WORKSPACE_DIR", filepath.Join(v.dir, "token.mcp"))}
	}
	if code != http.StatusOK {
		return &unavailable{msg: fmt.Sprintf("Trustant refused the token (HTTP %d): %s", code, strings.TrimSpace(string(body)))}
	}
	return nil
}

// bearer is the token, or "" until the server is known to hold it.
func (v *vm) bearer() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.synced {
		return ""
	}
	return v.token
}

// authed does one bearer API call, syncing the token and retrying on a 401.
func (v *vm) authed(ctx context.Context, method, path string) (int, []byte, error) {
	for attempt := 0; ; attempt++ {
		tok := v.bearer()
		if tok == "" || attempt > 0 {
			if err := v.check(ctx); err != nil {
				return 0, nil, err
			}
			tok = v.bearer()
		}
		code, body, err := v.request(ctx, method, path, tok, nil)
		if err != nil || code != http.StatusUnauthorized || attempt > 0 {
			return code, body, err
		}
	}
}

// authTransport adds the bearer; on a 401 (token changed on the server) it
// syncs the token and retries once.
type authTransport struct{ v *vm }

func (t authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	send := func() (*http.Response, error) {
		r := req.Clone(req.Context())
		if req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			r.Body = body
		}
		r.Header.Set("Authorization", "Bearer "+t.v.bearer())
		return t.v.http.RoundTrip(r)
	}
	resp, err := send()
	if err != nil || resp.StatusCode != http.StatusUnauthorized || (req.Body != nil && req.GetBody == nil) {
		return resp, err
	}
	resp.Body.Close()
	if err := t.v.check(req.Context()); err != nil {
		return nil, err
	}
	return send()
}
