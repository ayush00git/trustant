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
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// --proxy (issue #361): the reverse proxy through which a browser on the host
// reaches Trustant in the VM. It listens on 127.0.0.1:<port> and forwards
// <label>.<anything> to the VM as <label>.miniops.me, the names Trustant
// routes by (trustant, truacp, vite, an app). It replaces the nginx proxies
// start.sh used to install in the VM. See spec/22-mcpserver.md.

const (
	canonicalDomain = "miniops.me"
	defaultLabel    = "trustant"
)

// hostLabel is the first label of a Host header, or "trustant" when it has
// none to give: a bare name (localhost) or an IP address.
func hostLabel(host string) string {
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	name = strings.ToLower(strings.Trim(name, "[]"))
	label, _, dotted := strings.Cut(name, ".")
	if !dotted || label == "" || net.ParseIP(name) != nil {
		return defaultLabel
	}
	return label
}

// proxyHandler forwards every request to the VM with the Host rewritten to
// <label>.miniops.me. WebSocket upgrades pass through and nothing is buffered.
// bareRedirect is where a request to a bare name (localhost) or an IP address
// is sent: the same address with the trustant label on nip.io, as the server
// does for itself. Without a label the pages cannot name their sibling hosts
// (truacp, vite). It is "" for a host that already has a label.
func bareRedirect(r *http.Request) string {
	name, port := r.Host, ""
	if h, p, err := net.SplitHostPort(r.Host); err == nil {
		name, port = h, ":"+p
	}
	name = strings.Trim(name, "[]")
	if strings.Contains(name, ".") && net.ParseIP(name) == nil {
		return ""
	}
	return "http://" + defaultLabel + ".127.0.0.1.nip.io" + port + r.URL.RequestURI()
}

func (v *vm) proxyHandler() http.Handler {
	proxy := v.reverseProxy()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if to := bareRedirect(r); to != "" {
			http.Redirect(w, r, to, http.StatusTemporaryRedirect)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

func (v *vm) reverseProxy() http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetXForwarded() // X-Forwarded-Host: the name the browser used
			host := v.authority(hostLabel(r.In.Host) + "." + canonicalDomain)
			r.Out.URL.Scheme, r.Out.URL.Host, r.Out.Host = "http", host, host
		},
		// Its own transport: v.http serves the MCP bridge, which closes idle
		// connections on every failure.
		Transport:     &http.Transport{DialContext: v.dial, DisableCompression: true, IdleConnTimeout: 30 * time.Second},
		FlushInterval: -1, // streamed replies (AI output, logs) are not held back
		ModifyResponse: func(resp *http.Response) error {
			if loc := resp.Header.Get("Location"); loc != "" {
				resp.Header.Set("Location", browserLocation(loc, resp.Request.Header.Get("X-Forwarded-Host")))
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return // the browser went away
			}
			http.Error(w, asUnavailable(err).Error(), http.StatusBadGateway)
		},
		ErrorLog: log.New(io.Discard, "", 0),
	}
}

// browserLocation turns a redirect to <label>.miniops.me back into the name
// the browser used (from: its Host header), keeping the label of the redirect.
func browserLocation(loc, from string) string {
	u, err := url.Parse(loc)
	if err != nil || !strings.HasSuffix(strings.ToLower(u.Hostname()), "."+canonicalDomain) {
		return loc
	}
	name := from
	if h, _, err := net.SplitHostPort(from); err == nil {
		name = h
	}
	_, domain, dotted := strings.Cut(from, ".")
	if !dotted || net.ParseIP(strings.Trim(name, "[]")) != nil {
		return loc
	}
	u.Host = hostLabel(u.Host) + "." + domain // domain keeps the browser's port
	return u.String()
}

// local reports whether something listens on 127.0.0.1:<port>: this proxy, or
// the localhost forwarding of WSL.
func (v *vm) local() bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(v.port)), 500*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// serveProxy runs the proxy on ln until ctx ends.
func serveProxy(ctx context.Context, v *vm, ln net.Listener) error {
	srv := &http.Server{Handler: v.proxyHandler(), ErrorLog: log.New(io.Discard, "", 0)}
	go func() {
		<-ctx.Done()
		srv.Close() // not Shutdown: WebSockets and streams never go idle
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// runProxy is `trumcp --proxy`. It returns the process exit code.
func runProxy(ctx context.Context, v *vm, out io.Writer) int {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(v.port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintf(out, "✗ trumcp proxy: cannot listen on %s: %v\r\n", addr, err)
		return 1
	}
	if err := serveProxy(ctx, v, ln); err != nil {
		fmt.Fprintf(out, "✗ trumcp proxy: %v\r\n", err)
		return 1
	}
	return 0
}
