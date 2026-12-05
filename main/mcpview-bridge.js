// Trustant view bridge (spec/22-mcpserver.md §3a, §7). Inlined into the apps
// and publish views. It speaks the MCP Apps ui/* protocol over postMessage:
// handshake, tool calls, messages to the agent, links and size reports.
// window.TV = { ready, call, data, say, open }.
(function () {
  var PROTOCOL = "2026-01-26";
  var seq = 0, pending = {};
  var embedded = window.parent && window.parent !== window;

  function send(msg) { window.parent.postMessage(msg, "*"); }
  function notify(method, params) { send({ jsonrpc: "2.0", method: method, params: params || {} }); }
  function request(method, params) {
    if (!embedded) return Promise.reject(new Error("open this page through the Trustant MCP server"));
    return new Promise(function (resolve, reject) {
      var id = "trustant-view-" + (++seq);
      pending[id] = { resolve: resolve, reject: reject };
      send({ jsonrpc: "2.0", id: id, method: method, params: params || {} });
    });
  }

  window.addEventListener("message", function (ev) {
    if (ev.source !== window.parent) return;
    var m = ev.data;
    if (!m || m.jsonrpc !== "2.0") return;
    if (m.id !== undefined && m.id !== null && !m.method) {
      var p = pending[m.id];
      if (!p) return;
      delete pending[m.id];
      if (m.error) p.reject(new Error(m.error.message || "MCP host error"));
      else p.resolve(m.result);
      return;
    }
    if (m.method && m.id !== undefined && m.id !== null) {
      send({ jsonrpc: "2.0", id: m.id, result: {} });
    }
  });

  var ready = request("ui/initialize", {
    protocolVersion: PROTOCOL,
    appInfo: { name: "trustant-view", version: "1" },
    appCapabilities: { availableDisplayModes: ["inline"] }
  }).then(function (r) {
    notify("ui/notifications/initialized", {});
    return r;
  });

  function text(r) {
    return ((r && r.content) || []).filter(function (c) { return c.type === "text"; })
      .map(function (c) { return c.text; }).join("\n");
  }
  function call(name, args) {
    return ready.then(function () {
      return request("tools/call", { name: name, arguments: args || {} });
    }).then(function (r) {
      if (r && r.isError) throw new Error(text(r) || name + " failed");
      return r;
    });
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
  setInterval(function () {
    var el = document.documentElement;
    if (!el || !embedded) return;
    var w = el.scrollWidth, h = el.scrollHeight;
    if (w !== lastW || h !== lastH) {
      lastW = w; lastH = h;
      notify("ui/notifications/size-changed", { width: w, height: h });
    }
  }, 300);

  window.TV = { ready: ready, call: call, data: data, say: say, open: open };
})();
