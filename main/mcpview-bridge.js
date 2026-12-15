/*
 * Copyright 2025-2026 Nuvolaris Inc
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

// Trustant view bridge (spec/22-mcpserver.md §3a, §7). Inlined into the apps
// and publish views. It speaks the MCP Apps ui/* protocol over postMessage:
// handshake, tool calls, messages to the agent, links and size reports.
// window.TV = { ready, call, data, say, open, unsupported, notice, rpc, on }.
// rpc/on let the workbench view (mcpview-workbench.html) relay its tabs' ui/*
// traffic to the host: rpc keeps the host's error code, on hears notifications.
(function () {
  var PROTOCOL = "2026-01-26";
  // Ids unique per bridge: in the workbench view's flat mode the shell's bridge
  // and a tab page's bridge listen on the same window.
  var seq = 0, pending = {}, listeners = {}, tag = Math.random().toString(36).slice(2, 8);
  var embedded = window.parent && window.parent !== window;

  // Some hosts mount the view but refuse its tools/call: the Claude Desktop
  // Code tab answers "IPC not available for MCP tool call" (-32603) before the
  // request reaches the server (anthropics/claude-code#106708). Once seen, every
  // call fails at once with this notice and the views show it alone.
  var UNSUPPORTED = "Trustant's views do not work in the Claude Desktop Code tab: this host does not let a view call its MCP server. " +
    "Open Trustant from a Chat or Cowork session of Claude Desktop, or use Claude Code in the terminal (the agent then works without these views).";
  var UNSUPPORTED_URL = "https://github.com/anthropics/claude-code/issues/106708";
  function unsupportedError() { var e = new Error(UNSUPPORTED); e.unsupportedHost = true; return e; }
  function refused(method, err) {
    if (method !== "tools/call") return false;
    return /IPC not available/i.test(err.message || "") || err.code === -32601;
  }

  function send(msg) { window.parent.postMessage(msg, "*"); }
  function notify(method, params) { send({ jsonrpc: "2.0", method: method, params: params || {} }); }
  function request(method, params, raw) {
    if (!embedded) return Promise.reject(new Error("open this page through the Trustant MCP server"));
    return new Promise(function (resolve, reject) {
      var id = "trustant-view-" + tag + "-" + (++seq);
      pending[id] = { resolve: resolve, reject: reject, method: method, raw: raw };
      send({ jsonrpc: "2.0", id: id, method: method, params: params || {} });
    });
  }

  // Host theme (MCP Apps hostContext.theme): "light" or "dark" becomes
  // data-theme on <html>, which the views map to their palette. The Trustant
  // workbench also passes ?theme= in the view URL so the first paint matches;
  // other hosts (Claude Desktop…) send it in ui/initialize and on changes.
  function applyHostContext(ctx) {
    var t = ctx && ctx.theme;
    if (t === "light" || t === "dark") document.documentElement.setAttribute("data-theme", t);
  }
  try { applyHostContext({ theme: new URLSearchParams(location.search).get("theme") }); } catch (e) { /* no URL API */ }

  function onMessage(ev) {
    if (ev.source !== window.parent) return;
    var m = ev.data;
    if (!m || m.jsonrpc !== "2.0") return;
    if (m.id !== undefined && m.id !== null && !m.method) {
      var p = pending[m.id];
      if (!p) return;
      delete pending[m.id];
      if (m.error && !p.raw && refused(p.method, m.error)) { TV.unsupported = true; p.reject(unsupportedError()); }
      else if (m.error) {
        var err = new Error(m.error.message || "MCP host error");
        err.code = m.error.code;
        p.reject(err);
      } else p.resolve(m.result);
      return;
    }
    if (m.method && (m.id === undefined || m.id === null)) {
      if (m.method === "ui/notifications/host-context-changed") applyHostContext(m.params);
      (listeners[m.method] || []).forEach(function (fn) { try { fn(m.params || {}); } catch (e) { /* listener bug */ } });
      return;
    }
    if (m.method && m.id !== undefined && m.id !== null) {
      send({ jsonrpc: "2.0", id: m.id, result: {} });
    }
  }
  // attach (re)listens: document.open erases the window's listeners, and the
  // workbench view's flat mode writes tab pages over the shell's document.
  function attach() {
    window.removeEventListener("message", onMessage);
    window.addEventListener("message", onMessage);
  }
  attach();

  // TV_PRESET: the workbench view in flat mode (no nested iframes) writes a
  // tab's page over its own document, after the handshake with the host was
  // already done: the page reuses that handshake instead of starting another.
  var preset = window.TV_PRESET;
  var ready = preset ? Promise.resolve(preset.init).then(function (r) {
    applyHostContext(r && r.hostContext);
    return r;
  }) : request("ui/initialize", {
    protocolVersion: PROTOCOL,
    appInfo: { name: "trustant-view", version: "1" },
    appCapabilities: { availableDisplayModes: window.TV_MODES || ["inline"] }
  }).then(function (r) {
    applyHostContext(r && r.hostContext);
    notify("ui/notifications/initialized", {});
    return r;
  });

  function text(r) {
    return ((r && r.content) || []).filter(function (c) { return c.type === "text"; })
      .map(function (c) { return c.text; }).join("\n");
  }
  function call(name, args) {
    return ready.then(function () {
      if (TV.unsupported) throw unsupportedError();
      return request("tools/call", { name: name, arguments: args || {} });
    }).then(function (r) {
      if (r && r.isError) throw new Error(text(r) || name + " failed");
      return r;
    });
  }
  // notice hides the view and shows the unsupported-host text alone, with a
  // link to the upstream issue. Views call it when an error has unsupportedHost.
  function notice() {
    Array.prototype.forEach.call(document.body.children, function (c) { c.classList.add("hidden"); });
    var d = document.createElement("div");
    d.className = "msg err";
    d.id = "unsupportedHost";
    d.textContent = UNSUPPORTED + " ";
    var a = document.createElement("a");
    a.href = UNSUPPORTED_URL;
    a.textContent = "Details";
    a.onclick = function (e) { e.preventDefault(); open(UNSUPPORTED_URL); };
    d.appendChild(a);
    document.body.appendChild(d);
    return d;
  }
  function data(r) {
    if (r && r.structuredContent) return r.structuredContent;
    try { return JSON.parse(text(r)); } catch (e) { return {}; }
  }
  // say tells the agent, as a user message, what happened in the view.
  function say(msg) {
    return ready.then(function () {
      return request("ui/message", { role: "user", content: [{ type: "text", text: msg }] });
    }).catch(function () { /* the host does not take messages */ });
  }
  function open(url) {
    return ready.then(function () { return request("ui/open-link", { url: url }); })
      .catch(function () { window.open(url, "_blank", "noopener"); });
  }

  var lastW = 0, lastH = 0;
  // One size reporter per window, even when a page is written over another.
  if (window.__tvSizeTimer) clearInterval(window.__tvSizeTimer);
  window.__tvSizeTimer = setInterval(function () {
    var el = document.documentElement;
    if (!el || !embedded) return;
    var w = el.scrollWidth, h = el.scrollHeight;
    if (w !== lastW || h !== lastH) {
      lastW = w; lastH = h;
      notify("ui/notifications/size-changed", { width: w, height: h });
    }
  }, 300);

  // rpc sends any request to the host once initialized and answers its raw
  // result, or rejects with an Error carrying the host's code.
  function rpc(method, params) {
    return ready.then(function () { return request(method, params, true); });
  }
  function on(method, fn) { (listeners[method] = listeners[method] || []).push(fn); }

  var TV = window.TV = { ready: ready, call: call, data: data, say: say, open: open, unsupported: false, notice: notice, rpc: rpc, on: on, attach: attach };
})();
