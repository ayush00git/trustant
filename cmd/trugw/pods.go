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

// pods.go starts the user pods at the first request, stops the idle ones, and
// forwards /mcp to them.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"sync"
	"time"
)

var errNoRoom = errors.New("the test server is busy: too many applications are running. Try again in a few minutes")

type podUse struct {
	last   time.Time
	active int // requests in progress
	ready  bool
}

type podManager struct {
	mu      sync.Mutex
	cluster Cluster
	max     int
	idle    time.Duration
	wakeFor time.Duration
	now     func() time.Time
	pods    map[string]*podUse // the running (or starting) ones
}

func newPodManager(c Cluster, max int, idle time.Duration, now func() time.Time) *podManager {
	return &podManager{cluster: c, max: max, idle: idle, wakeFor: 90 * time.Second, now: now, pods: map[string]*podUse{}}
}

// adopt takes over the pods a previous gateway process left running.
func (m *podManager) adopt(ctx context.Context) error {
	names, err := m.cluster.Running(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, n := range names {
		m.pods[n] = &podUse{last: m.now()}
	}
	return nil
}

func (m *podManager) running(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pods[name] != nil
}

// warm asks for a pod to start without waiting for it.
func (m *podManager) warm(ctx context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, err := m.claimLocked(ctx, name)
	return err
}

func (m *podManager) claimLocked(ctx context.Context, name string) (*podUse, error) {
	if p := m.pods[name]; p != nil {
		return p, nil
	}
	if len(m.pods) >= m.max {
		return nil, errNoRoom
	}
	if err := m.cluster.Scale(ctx, name, 1); err != nil {
		return nil, err
	}
	p := &podUse{last: m.now()}
	m.pods[name] = p
	return p, nil
}

// acquire starts the pod if needed and waits until it answers. The caller
// must call the returned release.
func (m *podManager) acquire(ctx context.Context, name string, counts bool) (func(), error) {
	m.mu.Lock()
	p, err := m.claimLocked(ctx, name)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if counts {
		p.active++
		p.last = m.now()
	}
	ready := p.ready
	m.mu.Unlock()
	release := func() {
		if counts {
			m.mu.Lock()
			p.active--
			p.last = m.now()
			m.mu.Unlock()
		}
	}
	if ready {
		return release, nil
	}
	deadline := time.Now().Add(m.wakeFor)
	for {
		ok, err := m.cluster.Ready(ctx, name)
		if ok {
			m.mu.Lock()
			p.ready = true
			m.mu.Unlock()
			return release, nil
		}
		if err != nil {
			log.Printf("%s: %v", name, err)
		}
		if time.Now().After(deadline) {
			release()
			return nil, errors.New("your application is still starting: try again in a minute")
		}
		if err := sleep(ctx, 500*time.Millisecond); err != nil {
			release()
			return nil, err
		}
	}
}

// unready makes the next request wait for the pod again: it crashed.
func (m *podManager) unready(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.pods[name]; p != nil {
		p.ready = false
	}
}

func (m *podManager) forget(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.pods, name)
}

// stopIdle stops the pods nobody used for a while; their volume stays.
func (m *podManager) stopIdle(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, p := range m.pods {
		if p.active > 0 || m.now().Sub(p.last) < m.idle {
			continue
		}
		if err := m.cluster.Scale(ctx, name, 0); err != nil && kubeStatus(err) != http.StatusNotFound {
			log.Printf("stopping %s: %v", name, err)
			continue
		}
		delete(m.pods, name)
		log.Printf("stopped idle %s", name)
	}
}

// ---------------------------------------------------------------------------
// /mcp
// ---------------------------------------------------------------------------

// polling is the app view asking for a new version every 2 seconds: an open
// chat must not keep a pod awake, nor wake it.
var polling = regexp.MustCompile(`"name"\s*:\s*"app_version"`)

func (g *Gateway) handleMCP(w http.ResponseWriter, r *http.Request) {
	a, _, ok := g.tokenUser(bearer(r))
	if !ok { // the middleware checked; removed since
		http.Error(w, "invalid token", http.StatusUnauthorized)
		return
	}
	background := r.Method != http.MethodPost
	if r.Method == http.MethodPost {
		head, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if err != nil {
			http.Error(w, "cannot read the request", http.StatusBadRequest)
			return
		}
		background = len(head) < 4096 && polling.Match(head)
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(head), r.Body), r.Body}
	}
	if background && !g.pods.running(a.Name) {
		// The session went with the pod; a new one starts with a POST.
		if r.Method == http.MethodGet {
			w.Header().Set("Allow", "POST")
			http.Error(w, "no event stream: the application is asleep", http.StatusMethodNotAllowed)
			return
		}
		http.Error(w, "the application is asleep", http.StatusNotFound)
		return
	}
	release, err := g.pods.acquire(r.Context(), a.Name, !background)
	if err != nil {
		w.Header().Set("Retry-After", "60")
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	defer release()
	target, err := url.Parse(g.cluster.PodURL(a.Name))
	if err != nil {
		http.Error(w, "bad pod address", http.StatusInternalServerError)
		return
	}
	proxy := &httputil.ReverseProxy{
		FlushInterval: -1,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			p.Out.URL.Path, p.Out.URL.RawPath, p.Out.URL.RawQuery = "/mcp", "", ""
			// The user's token stays here; the pod knows only its own.
			p.Out.Header.Set("Authorization", "Bearer "+a.PodToken)
			p.Out.Header.Del("Cookie")
		},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("Set-Cookie")
			if resp.StatusCode == http.StatusUnauthorized {
				// Never the user's fault: a 401 would make Claude sign in again.
				return errors.New("the pod refused the gateway's token")
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				log.Printf("%s: %v", a.Name, err)
				g.pods.unready(a.Name)
			}
			http.Error(w, "the application is not answering: try again", http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(w, r)
}
