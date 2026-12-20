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

// Trustant MCP App shim (spec/22-mcpserver.md, "The frontend as an MCP App").
// Injected first in <head> of the bundle app_show builds. Inside an MCP App host
// it speaks the ui/* protocol over postMessage (it never asks for full screen:
// the user does, in the host), tells the workbench view when it drew, routes the
// app's same-origin fetch() calls to the app_fetch tool, and replaces the page
// when the bundle version changes. In a normal browser it does nothing.
(function () {
  var VERSION = "__TRUSTANT_BUNDLE_VERSION__";
  var T = window.__trustant;
  if (T) {
    // A new bundle written by the live reload: the window and this closure
    // survive, but document.open erased the window's listeners.
    T.version = VERSION;
    if (T.attach) T.attach();
    return;
  }
  T = window.__trustant = { version: VERSION };
  if (!window.parent || window.parent === window) return;

  // Hosts sandbox the view without allow-same-origin: location.origin is
  // "null" and location.href "about:srcdoc", which is no valid URL base.
  // Routers (React Router) build URLs on it and throw; give them a base.
  if (location.origin === "null" && window.URL) {
    var RealURL = window.URL;
    var fixBase = function (base) {
      var s = String(base);
      return s === "null" || /^about:/i.test(s) ? "http://app.invalid/" : base;
    };
    var PatchedURL = function URL(url, base) {
      return arguments.length > 1 && base !== undefined ? new RealURL(url, fixBase(base)) : new RealURL(url);
    };
    PatchedURL.prototype = RealURL.prototype;
    Object.getOwnPropertyNames(RealURL).forEach(function (k) {
      if (typeof RealURL[k] === "function" && !(k in PatchedURL)) {
        PatchedURL[k] = RealURL[k].bind(RealURL);
      }
    });
    ["canParse", "parse"].forEach(function (k) {
      if (RealURL[k]) {
        PatchedURL[k] = function (url, base) {
          return arguments.length > 1 && base !== undefined ? RealURL[k](url, fixBase(base)) : RealURL[k](url);
        };
      }
    });
    window.URL = PatchedURL;
  }

  // The same sandbox forbids localStorage and sessionStorage: touching them
  // throws, and an app (or a library) that does so while starting draws
  // nothing. Keep them in memory instead, until the tab reloads.
  ["localStorage", "sessionStorage"].forEach(function (k) {
    try { if (window[k]) return; } catch (e) { /* blocked */ }
    var items = new Map();
    var store = {
      getItem: function (n) { n = String(n); return items.has(n) ? items.get(n) : null; },
      setItem: function (n, v) { items.set(String(n), String(v)); },
      removeItem: function (n) { items.delete(String(n)); },
      clear: function () { items.clear(); },
      key: function (i) { var n = Array.from(items.keys())[i]; return n === undefined ? null : n; }
    };
    Object.defineProperty(store, "length", { get: function () { return items.size; } });
    try { Object.defineProperty(window, k, { configurable: true, value: store }); } catch (e) { /* as before */ }
  });

  // A srcdoc document resolves relative URLs against its PARENT's base, the
  // host's sandbox page: React Router's HashRouter pushState("#/todo") then
  // names another origin and throws, the router falls back to
  // location.assign, and the host removes the navigated frame. Keep every
  // history entry in this document: about:srcdoc#<route>.
  var here = function () { return location.href.split("#")[0]; };
  ["pushState", "replaceState"].forEach(function (k) {
    var real = history[k];
    if (!real) return;
    history[k] = function (state, title, url) {
      if (url != null) {
        var s = String(url), i = s.indexOf("#");
        url = i >= 0 ? here() + s.slice(i) : here();
      }
      return real.call(history, state, title, url);
    };
  });
  // Links the app does not handle itself: #fragment in this document, any
  // other address in a new window through the host, never in this frame.
  window.addEventListener("click", function (e) {
    if (e.defaultPrevented || e.button !== 0) return;
    var a = e.target && e.target.closest ? e.target.closest("a[href]") : null;
    if (!a) return;
    var href = a.getAttribute("href");
    e.preventDefault();
    if (href.charAt(0) === "#") {
      location.hash = href.slice(1);
    } else if (/^(https?:|mailto:)/i.test(a.href)) {
      request("ui/open-link", { url: a.href }).catch(function () {});
    }
  });
  // A <form> the app does not handle would submit by navigating the frame.
  window.addEventListener("submit", function (e) {
    if (!e.defaultPrevented) e.preventDefault();
  });

  var PROTOCOL = "2026-01-26";
  var seq = 0;
  var pending = {};
  var realFetch = window.fetch ? window.fetch.bind(window) : null;

  // The Claude Desktop Code tab mounts the page but refuses its tools/call
  // ("IPC not available for MCP tool call", anthropics/claude-code#106708):
  // no app_fetch, no live reload. Say so once in the banner and stop asking.
  var UNSUPPORTED = "This host cannot reach Trustant from the app view: open Trustant from a Chat or Cowork session of Claude Desktop, not the Code tab.";
  function refused(method, err) {
    if (method !== "tools/call") return false;
    return /IPC not available/i.test(err.message || "") || err.code === -32601;
  }
  function unsupported() {
    T.unsupported = true;
    banner(UNSUPPORTED);
    return new Error(UNSUPPORTED);
  }

  function send(msg) { window.parent.postMessage(msg, "*"); }
  function notify(method, params) { send({ jsonrpc: "2.0", method: method, params: params || {} }); }
  function request(method, params) {
    return new Promise(function (resolve, reject) {
      var id = "trustant-" + (++seq);
      pending[id] = { resolve: resolve, reject: reject, method: method };
      send({ jsonrpc: "2.0", id: id, method: method, params: params || {} });
    });
  }

  function onMessage(ev) {
    if (ev.source !== window.parent) return;
    var m = ev.data;
    if (!m || m.jsonrpc !== "2.0") return;
    if (m.id !== undefined && m.id !== null && !m.method) {
      var p = pending[m.id];
      if (!p) return;
      delete pending[m.id];
      if (m.error && refused(p.method, m.error)) p.reject(unsupported());
      else if (m.error) p.reject(new Error(m.error.message || "MCP host error"));
      else p.resolve(m.result);
      return;
    }
    if (m.method && m.id !== undefined && m.id !== null) {
      // Host requests (ping, ui/resource-teardown): nothing to do but answer.
      send({ jsonrpc: "2.0", id: m.id, result: {} });
    }
  }

  // TV_PRESET: written over the workbench view in flat mode, after its
  // handshake with the host: reuse it (mcpview-bridge.js does the same).
  T.ready = (window.TV_PRESET ? Promise.resolve(window.TV_PRESET.init) : request("ui/initialize", {
    protocolVersion: PROTOCOL,
    appInfo: { name: "trustant-app", version: VERSION || "0" },
    appCapabilities: { availableDisplayModes: ["inline", "fullscreen"] }
  }).then(function (r) {
    notify("ui/notifications/initialized", {});
    return r;
  })).then(function (r) {
    T.host = r;
    return r;
  });
  // Inline hosts size the frame from the content.
  var lastW = 0, lastH = 0;
  // drew: something of the page takes room. The workbench view keeps its
  // loading indicator (and Reload button) over the tab until then.
  function drew() {
    var kids = document.body ? document.body.children : [];
    for (var i = 0; i < kids.length; i++) if (kids[i].offsetHeight > 0 && kids[i].offsetWidth > 0) return true;
    return false;
  }
  // An app that throws while starting leaves an empty page (React unmounts it
  // all). Say what happened there, instead of a blank pane or a loading
  // indicator that never ends; the message goes if the app draws after all.
  var failure = "", panel = null;
  function onError(ev) {
    var e = ev.error || ev.reason;
    failure = failure || String((e && e.message) || ev.message || e || "unknown error");
  }
  function empty() {
    var root = document.getElementById("root");
    if (root) return !root.firstElementChild;
    var kids = document.body ? document.body.children : [];
    for (var i = 0; i < kids.length; i++) if (kids[i] !== panel && kids[i].offsetHeight > 0) return false;
    return true;
  }
  function checkFailure() {
    if (!failure || !document.body) return;
    if (!empty()) {
      if (panel) { panel.remove(); panel = null; }
      return;
    }
    if (panel) return;
    panel = document.createElement("div");
    panel.id = "trustant-failure";
    panel.setAttribute("role", "alert");
    panel.style.cssText = "padding:24px;font:14px system-ui,sans-serif;white-space:pre-wrap;background:#fff;color:#374151";
    panel.textContent = "The app stopped with an error:\n\n" + failure +
      "\n\nAsk the agent to fix it, or press Reload in the tab bar to try again.";
    document.body.appendChild(panel);
  }
  var shown = false;
  function checkSize() {
    var el = document.documentElement;
    if (!el) return;
    checkFailure();
    // Not in flat mode (TV_PRESET): there the parent is the real host.
    if (!shown && !window.TV_PRESET && drew()) { shown = true; notify("trustant/shown", {}); }
    var w = el.scrollWidth, h = el.scrollHeight;
    if (w !== lastW || h !== lastH) {
      lastW = w; lastH = h;
      notify("ui/notifications/size-changed", { width: w, height: h });
    }
  }

  function text(r) {
    return ((r && r.content) || []).filter(function (c) { return c.type === "text"; })
      .map(function (c) { return c.text; }).join("\n");
  }
  function call(name, args) {
    return T.ready.then(function () {
      if (T.unsupported) throw new Error(UNSUPPORTED);
      return request("tools/call", { name: name, arguments: args || {} });
    }).then(function (r) {
      if (r && r.isError) throw new Error(text(r) || name + " failed");
      return r;
    });
  }
  function structured(r) { return (r && r.structuredContent) || JSON.parse(text(r)); }
  T.call = call;

  function toBase64(buf) {
    var bytes = new Uint8Array(buf), out = "", chunk = 0x8000;
    for (var i = 0; i < bytes.length; i += chunk) {
      out += String.fromCharCode.apply(null, bytes.subarray(i, i + chunk));
    }
    return btoa(out);
  }
  function fromBase64(s) {
    var bin = atob(s || ""), bytes = new Uint8Array(bin.length);
    for (var i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
    return bytes;
  }

  // localPath returns the path of a URL the app itself would serve (relative or same-origin), or
  // null for anything else (absolute URLs to other sites keep the real fetch).
  function localPath(url) {
    if (/^\/\//.test(url)) return null;
    if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(url)) {
      if (!/^https?:/i.test(url)) return null;
      try {
        var u = new URL(url);
        if (u.origin !== location.origin) return null;
        return u.pathname + u.search;
      } catch (e) { return null; }
    }
    try {
      var r = new URL(url, "http://app.invalid/");
      return r.pathname + r.search;
    } catch (e) { return null; }
  }

  if (realFetch) {
    window.fetch = function (input, init) {
      init = init || {};
      var isReq = typeof Request !== "undefined" && input instanceof Request;
      var url = isReq ? input.url : String(input);
      var path = localPath(url);
      if (path === null) return realFetch(input, init);
      var method = (init.method || (isReq ? input.method : "GET") || "GET").toUpperCase();
      var headers = new Headers(init.headers || (isReq ? input.headers : undefined));
      var bodyPromise;
      if (method === "GET" || method === "HEAD") {
        bodyPromise = Promise.resolve(null);
      } else if (init.body !== undefined && init.body !== null) {
        var wrapped = new Response(init.body);
        var ct = wrapped.headers.get("content-type");
        if (ct && !headers.has("content-type")) headers.set("content-type", ct);
        bodyPromise = wrapped.arrayBuffer();
      } else if (isReq) {
        bodyPromise = input.arrayBuffer();
      } else {
        bodyPromise = Promise.resolve(null);
      }
      return bodyPromise.then(function (buf) {
        var h = {};
        headers.forEach(function (v, k) { h[k] = v; });
        var args = { method: method, path: path, headers: h };
        if (buf && buf.byteLength) args.body = toBase64(buf);
        return call("app_fetch", args);
      }).then(function (r) {
        var o = structured(r);
        var empty = method === "HEAD" || o.status === 204 || o.status === 205 || o.status === 304;
        return new Response(empty ? null : fromBase64(o.body), {
          status: o.status, statusText: o.statusText || "", headers: o.headers || {}
        });
      }).catch(function (e) {
        throw new TypeError("Failed to fetch " + path + ": " + (e && e.message ? e.message : e));
      });
    };
  }

  function banner(msg) {
    var id = "trustant-changed-banner";
    if (!document.body || document.getElementById(id)) return;
    var d = document.createElement("div");
    d.id = id;
    d.textContent = msg;
    d.style.cssText = "position:fixed;left:0;right:0;top:0;z-index:2147483647;padding:8px 12px;" +
      "background:#1f2937;color:#fff;font:13px system-ui,sans-serif;text-align:center";
    document.body.appendChild(d);
  }

  // bundle loads the page with app_bundle piece by piece (offset, next), as
  // the workbench view loads it: megabytes may not fit one tool result.
  var PIECE_MS = 15000;
  // ask repeats a call the host drops, refuses or never answers: one lost
  // piece must not stop the live reload. The first piece has no time
  // limit, the server may be building the app.
  function ask(run, offset) {
    var left = 2;
    function once() {
      return new Promise(function (resolve, reject) {
        if (offset > 0) setTimeout(function () { reject(new Error("no answer from the host")); }, PIECE_MS);
        run().then(resolve, reject);
      }).catch(function (e) {
        if (T.unsupported || offset === 0 || left-- <= 0) throw e;
        return new Promise(function (r) { setTimeout(r, 500); }).then(once);
      });
    }
    return once();
  }
  function bundle() {
    var parts = [], version = null, tries = 0;
    function piece(offset) {
      return ask(function () { return call("app_bundle", { offset: offset }); }, offset).then(function (r) {
        var sc = (r && r.structuredContent) || {};
        if (typeof sc.next !== "number") return text(r);
        if (offset > 0 && sc.version !== version) {
          if (++tries > 3) throw new Error("the bundle keeps changing");
          parts = [];
          return piece(0);
        }
        version = sc.version;
        parts.push(text(r));
        return sc.next ? piece(sc.next) : parts.join("");
      });
    }
    return piece(0);
  }

  // Live reload: when the server built a new bundle, swap the document in place.
  var busy = false;
  function poll() {
    if (busy || T.unsupported) return;
    busy = true;
    call("app_version", {}).then(function (r) {
      var o = structured(r);
      if (!o.version || o.version === T.version) return;
      return bundle().then(function (html) {
        if (!html) throw new Error("empty bundle");
        T.version = o.version;
        document.open();
        document.write(html);
        document.close();
        // The workbench view's flat mode puts its tab bar back.
        if (window.TV_AFTER_WRITE) window.TV_AFTER_WRITE();
      }).catch(function () {
        banner("The app changed: ask the agent to run app_show.");
      });
    }).catch(function () { /* no app, or the host is busy: try again */ })
      .then(function () { busy = false; });
  }

  var timers = [];
  T.attach = function () {
    window.removeEventListener("message", onMessage);
    window.addEventListener("message", onMessage);
    ["error", "unhandledrejection"].forEach(function (n) {
      window.removeEventListener(n, onError);
      window.addEventListener(n, onError);
    });
    failure = ""; panel = null;
    timers.forEach(clearInterval);
    shown = false; // a page written by the live reload says it again (harmless)
    timers = [setInterval(checkSize, 200), setInterval(poll, 2000)];
  };
  // stop: the workbench view's flat mode leaves the APP tab; no more polls
  // (a live reload would write the app over the next tab).
  T.stop = function () {
    window.removeEventListener("message", onMessage);
    window.removeEventListener("error", onError);
    window.removeEventListener("unhandledrejection", onError);
    timers.forEach(clearInterval);
    timers = [];
  };
  T.attach();
})();
