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

// The MCP workbench view (spec/22-mcpserver.md §6a, issue #322): it opens on
// the tab the tool names, loads each tab with view_page, relays the tabs'
// ui/* requests to the host, docks a tab dragged to the right edge, and goes
// flat (one tab written over the view) when nested iframes are blocked.
// Run: node --test tests/workbench-view.test.mjs

import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const html = readFileSync(new URL('../main/mcpview-workbench.html', import.meta.url), 'utf8');
const scripts = [...html.matchAll(/<script>([\s\S]*?)<\/script>/g)].map((m) => m[1]);
const script = scripts[scripts.length - 1];
// Objects made in the vm realm: compare their JSON.
const plain = (v) => JSON.parse(JSON.stringify(v));

class El {
  constructor(tag) {
    this.tag = tag; this.children = []; this.className = ''; this.style = {}; this.dataset = {}; this.attrs = {};
    this.on = {}; this.textContent = ''; this.parent = null;
    if (tag === 'iframe') this.contentWindow = { posted: [], postMessage(m) { this.posted.push(m); } };
  }
  get classList() {
    const set = (f) => { const s = new Set(this.className.split(' ').filter(Boolean)); f(s); this.className = [...s].join(' '); };
    return {
      add: (c) => set((s) => s.add(c)), remove: (c) => set((s) => s.delete(c)),
      toggle: (c, v) => set((s) => ((v === undefined ? !s.has(c) : v) ? s.add(c) : s.delete(c))),
      contains: (c) => this.className.split(' ').includes(c),
    };
  }
  setAttribute(k, v) { this.attrs[k] = v; }
  appendChild(c) { c.parent = this; this.children.push(c); return c; }
  insertBefore(c) { return this.appendChild(c); }
  remove() { if (this.parent) this.parent.children = this.parent.children.filter((x) => x !== this); }
  addEventListener(n, f) { (this.on[n] ||= []).push(f); }
  fire(n, ev) { (this.on[n] || []).forEach((f) => f(ev)); }
  querySelector() { return new El('span'); }
  getBoundingClientRect() { return { left: 0, top: 0, width: 1000, height: 600 }; }
  get clientWidth() { return 1000; }
  get clientHeight() { return 600; }
}

async function load({ toolInfo, theme = 'dark', nested = true, hidden } = {}) {
  const ids = {};
  const byId = (id) => (ids[id] ||= new El(id));
  const created = [];
  const written = [];
  const document = {
    getElementById: byId,
    createElement: (t) => { const e = new El(t); created.push(e); return e; },
    documentElement: { getAttribute: () => theme },
    body: new El('body'),
    open() { this.body = new El('body'); },
    write(h) { written.push(h); },
    close() {},
  };
  const winListeners = {};
  const window = { addEventListener: (n, f) => ((winListeners[n] ||= []).push(f)) };
  if (hidden) window.TRUSTANT_HIDDEN_TABS = hidden;
  let attached = 0;
  const listeners = {}; const calls = []; const rpcs = [];
  let rpcAnswer = async () => ({ ok: true });
  let callAnswer = async (name, args) => ({ content: [{ type: 'text', text: '<p>' + args.id + '</p>' }] });
  const TV = {
    ready: Promise.resolve({ hostCapabilities: { serverTools: {} }, hostContext: { theme, displayMode: 'inline', ...(toolInfo ? { toolInfo } : {}) } }),
    call: (name, args) => { calls.push([name, args]); return callAnswer(name, args); },
    rpc: (method, params) => { rpcs.push([method, params]); return rpcAnswer(method, params); },
    on: (m, f) => ((listeners[m] ||= []).push(f)),
    notice() {},
    attach() { attached++; },
  };
  const timers = [];
  vm.runInNewContext(script, { document, window, TV, setTimeout: (f) => timers.push(f), ResizeObserver: undefined });
  const settle = () => new Promise((r) => setTimeout(r, 5));
  const fromFrame = (f, msg) => (winListeners.message || []).forEach((h) => h({ source: f.contentWindow, data: msg }));
  const probe = created.find((e) => e.tag === 'iframe');
  if (nested) fromFrame(probe, { trustantProbe: 1 });
  await settle();
  const frames = () => ids.stage.children.filter((c) => c.tag === 'iframe');
  const button = (id) => created.find((e) => e.tag === 'button' && e.dataset.tab === id);
  return {
    ids, calls, rpcs, frames, button, timers, settle, probe, document, window, written, created,
    attached: () => attached,
    setRpc: (f) => { rpcAnswer = f; },
    setCall: (f) => { callAnswer = f; },
    notify: (m, p) => (listeners[m] || []).forEach((f) => f(p)),
    fromFrame,
  };
}

test('the tool result names the tab, loaded with view_page', async () => {
  const v = await load();
  assert.equal(v.frames().length, 0, 'nothing loads before the tool says which tab');
  v.notify('ui/notifications/tool-result', { structuredContent: { view: 'postgres' } });
  await v.settle();
  assert.deepEqual(plain(v.calls), [['view_page', { id: 'postgres', offset: 0 }]]);
  assert.equal(v.frames().length, 1);
  const f = v.frames()[0];
  assert.equal(f.srcdoc, '<p>postgres</p>');
  assert.equal(f.attrs.sandbox, 'allow-scripts allow-forms allow-popups allow-downloads');
  assert.ok(!f.classList.contains('off'));
  assert.ok(v.button('postgres').classList.contains('on'));
});

test('toolInfo in the handshake opens the tool tab at once', async () => {
  const v = await load({ toolInfo: { tool: { name: 'app_publish' } } });
  assert.deepEqual(plain(v.calls), [['view_page', { id: 'publish', offset: 0 }]]);
  assert.ok(v.button('publish').classList.contains('on'));
});

test('without any hint the view falls back to APP', async () => {
  const v = await load();
  v.timers.forEach((f) => f());
  await v.settle();
  assert.deepEqual(plain(v.calls), [['view_page', { id: 'app', offset: 0 }]]);
});

test('a tab is a host: handshake with the theme, requests relayed with their errors', async () => {
  const v = await load({ toolInfo: { tool: { name: 'db_redis' } } });
  const f = v.frames()[0];
  v.fromFrame(f, { jsonrpc: '2.0', id: 1, method: 'ui/initialize', params: {} });
  await v.settle();
  const init = f.contentWindow.posted.find((m) => m.id === 1);
  assert.equal(init.result.hostContext.theme, 'dark');
  assert.equal(init.result.hostContext.toolInfo, undefined, 'the tab is not the tool');
  assert.ok(init.result.hostCapabilities.serverTools);

  v.setRpc(async () => ({ content: [{ type: 'text', text: 'keys' }] }));
  v.fromFrame(f, { jsonrpc: '2.0', id: 2, method: 'tools/call', params: { name: 'redis_scan', arguments: {} } });
  await v.settle();
  assert.deepEqual(plain(v.rpcs.at(-1)), ['tools/call', { name: 'redis_scan', arguments: {} }]);
  assert.equal(f.contentWindow.posted.find((m) => m.id === 2).result.content[0].text, 'keys');

  v.setRpc(async () => { const e = new Error('IPC not available for MCP tool call'); e.code = -32603; throw e; });
  v.fromFrame(f, { jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 'x' } });
  await v.settle();
  assert.deepEqual(plain(f.contentWindow.posted.find((m) => m.id === 3).error), { code: -32603, message: 'IPC not available for MCP tool call' });

  // Notifications from the tab are not forwarded; theme changes reach it.
  const before = v.rpcs.length;
  v.fromFrame(f, { jsonrpc: '2.0', method: 'ui/notifications/size-changed', params: { height: 10 } });
  assert.equal(v.rpcs.length, before);
  v.notify('ui/notifications/host-context-changed', { theme: 'light' });
  assert.equal(f.contentWindow.posted.at(-1).params.theme, 'light');
});

test('dragging a tab to the right edge docks it next to the main tab', async () => {
  const v = await load({ toolInfo: { tool: { name: 'app_show' } } });
  const code = v.button('code');
  const dt = { data: {}, setData(k, val) { this.data[k] = val; }, getData(k) { return this.data[k]; } };
  code.fire('dragstart', { dataTransfer: dt });
  assert.ok(!v.ids.overlay.classList.contains('hidden'));
  const ev = { dataTransfer: dt, clientX: 900, clientY: 300, preventDefault() {} };
  v.ids.overlay.fire('dragover', ev);
  v.ids.overlay.fire('drop', ev);
  await v.settle();
  assert.ok(v.ids.overlay.classList.contains('hidden'));
  const [app, codeFrame] = v.frames();
  assert.equal(codeFrame.srcdoc, '<p>code</p>');
  assert.ok(!app.classList.contains('off') && !codeFrame.classList.contains('off'), 'both panes visible');
  assert.equal(app.style.width, '498px');
  assert.equal(codeFrame.style.left, '502px');
  assert.ok(code.classList.contains('docked'));
  assert.ok(v.button('app').classList.contains('on'));
  assert.equal(v.ids.divider.className, 'right');

  // Undock: the code frame stays loaded but hidden.
  v.ids.dockClose.onclick();
  assert.ok(codeFrame.classList.contains('off'));
  assert.equal(v.frames().length, 2);
});

test('a host without nested iframes gets the flat mode: one tab written over the view', async () => {
  const v = await load({ toolInfo: { tool: { name: 'app_publish' } }, nested: false });
  assert.match(v.probe.srcdoc, /trustantProbe/);
  assert.equal(v.probe.attrs.sandbox, 'allow-scripts');
  assert.deepEqual(plain(v.calls), [], 'nothing loads before the probe answers');

  v.timers[0](); // the probe times out
  await v.settle();
  assert.deepEqual(plain(v.calls), [['view_page', { id: 'publish', offset: 0 }]]);
  assert.equal(v.frames().length, 0, 'no nested iframe');
  assert.deepEqual(v.written, ['<p>publish</p>']);
  assert.ok(v.attached() >= 1, 'the shell bridge listens again before calling');
  const init = plain(v.window.TV_PRESET.init);
  assert.equal(init.hostContext.theme, 'dark');
  assert.equal(init.hostContext.toolInfo, undefined, 'the page is not the tool');
  assert.ok(init.hostCapabilities.serverTools);

  // The tab bar on top of the written page switches tab by writing the next one.
  const bar = v.document.body.children[0];
  assert.equal(bar.id, 'trustantFlatBar');
  assert.equal(bar.children.length, 11, 'ten tabs and Reload');
  assert.equal(bar.children[10].className, 'reload');
  let stopped = false;
  v.window.__trustant = { stop() { stopped = true; } };
  bar.children.find((b) => b.dataset.tab === 'code').onclick();
  await v.settle();
  assert.deepEqual(plain(v.calls.at(-1)), ['view_page', { id: 'code', offset: 0 }]);
  assert.equal(v.written.at(-1), '<p>code</p>');
  assert.ok(stopped, 'the APP shim stops polling when its tab is left');
  assert.equal(v.window.__trustant, undefined);
  assert.equal(v.document.body.children[0].id, 'trustantFlatBar');

  // Reload writes the same tab again.
  v.document.body.children[0].children[10].onclick();
  await v.settle();
  assert.deepEqual(plain(v.calls.at(-1)), ['view_page', { id: 'code', offset: 0 }]);
  assert.equal(v.written.at(-1), '<p>code</p>');
});

test('a hidden tab (PUBLISH in hosted mode) is in neither the strip nor the flat bar', async () => {
  const v = await load({ toolInfo: { tool: { name: 'app_show' } }, hidden: ['publish'] });
  assert.equal(v.button('publish'), undefined);
  assert.ok(v.button('code'));
  assert.equal(v.ids.strip.children.at(-1).className, 'reload');

  const f = await load({ toolInfo: { tool: { name: 'app_show' } }, hidden: ['publish'], nested: false });
  f.timers[0]();
  await f.settle();
  const bar = f.document.body.children[0];
  assert.equal(bar.children.length, 10, 'nine tabs and Reload');
  assert.ok(!bar.children.some((b) => b.dataset.tab === 'publish'));
});

test('a late probe answer changes nothing once the view went flat', async () => {
  const v = await load({ toolInfo: { tool: { name: 'db_postgres' } }, nested: false });
  v.timers[0]();
  await v.settle();
  v.fromFrame(v.probe, { trustantProbe: 1 });
  await v.settle();
  assert.equal(v.frames().length, 0);
  assert.equal(v.calls.length, 1);
});

test('a tab that never starts after a good probe sends the view flat, with the reason', async () => {
  const v = await load({ toolInfo: { tool: { name: 'db_redis' } } });
  assert.equal(v.frames().length, 1);
  const n = v.timers.length;
  v.timers[n - 1](); // the tab watchdog: no ui/initialize from the tab
  await v.settle();
  assert.deepEqual(v.written, ['<p>redis</p>']);
  assert.match(v.window.TRUSTANT_VIEW_MODE, /flat mode \(the redis tab did not start/);
  assert.match(v.document.body.children[0].title, /flat mode/);
});

test('a tab that starts keeps the nested mode', async () => {
  const v = await load({ toolInfo: { tool: { name: 'db_redis' } } });
  const f = v.frames()[0];
  v.fromFrame(f, { jsonrpc: '2.0', id: 1, method: 'ui/initialize', params: {} });
  v.timers[v.timers.length - 1]();
  await v.settle();
  assert.deepEqual(v.written, []);
  assert.match(v.window.TRUSTANT_VIEW_MODE, /nested mode \(the probe iframe answered\)/);
});

test('Reload loads the shown tab again in a new frame', async () => {
  const v = await load();
  v.notify('ui/notifications/tool-result', { structuredContent: { view: 'postgres' } });
  await v.settle();
  const before = v.frames()[0];
  const reload = v.created.find((e) => e.tag === 'button' && e.className === 'reload');
  assert.ok(reload, 'the strip has a Reload button');
  reload.onclick();
  await v.settle();
  assert.deepEqual(plain(v.calls), [['view_page', { id: 'postgres', offset: 0 }], ['view_page', { id: 'postgres', offset: 0 }]]);
  assert.equal(v.frames().length, 1, 'the old frame is gone');
  assert.notEqual(v.frames()[0], before);
  assert.ok(v.button('postgres').classList.contains('on'));
});

test('a big page arrives in pieces (offset, next) and is joined', async () => {
  const v = await load();
  const page = '<p>' + 'x'.repeat(25) + '</p>';
  v.setCall(async (name, args) => {
    const end = Math.min(page.length, args.offset + 10);
    return { content: [{ type: 'text', text: page.slice(args.offset, end) }],
      structuredContent: { next: end === page.length ? 0 : end, total: page.length, version: 'v1' } };
  });
  v.notify('ui/notifications/tool-result', { structuredContent: { view: 'app' } });
  for (let i = 0; i < 5; i++) await v.settle();
  assert.deepEqual(plain(v.calls.map((c) => c[1].offset)), [0, 10, 20, 30]);
  assert.equal(v.frames()[0].srcdoc, page);
});

test('a tab that fails to load shows why; a click on it tries again', async () => {
  const v = await load();
  v.setCall(async () => { throw new Error('result too large'); });
  v.notify('ui/notifications/tool-result', { structuredContent: { view: 'app' } });
  await v.settle();
  assert.equal(v.frames().length, 1, 'the failed frame stays in view');
  const f = v.frames()[0];
  assert.match(f.srcdoc, /App: result too large/);
  assert.ok(!f.classList.contains('off'));
  v.setCall(async (name, args) => ({ content: [{ type: 'text', text: '<p>' + args.id + '</p>' }] }));
  v.button('app').onclick();
  await v.settle();
  assert.equal(v.frames().length, 1);
  assert.notEqual(v.frames()[0], f, 'a new frame');
  assert.equal(v.frames()[0].srcdoc, '<p>app</p>');
});

test('a piece the host never answers is asked again, then reported', async () => {
  const v = await load();
  let mode = 'lost';
  v.setCall((name, args) => {
    if (args.offset === 0) return Promise.resolve({ content: [{ type: 'text', text: 'ab' }], structuredContent: { next: 2, total: 4, version: 'v1' } });
    if (mode === 'lost') return new Promise(() => {});
    return Promise.resolve({ content: [{ type: 'text', text: 'cd' }], structuredContent: { next: 0, total: 4, version: 'v1' } });
  });
  const fire = async () => { v.timers.splice(0).forEach((f) => f()); await v.settle(); };
  v.notify('ui/notifications/tool-result', { structuredContent: { view: 'app' } });
  await v.settle();
  await fire(); // the time limit
  mode = 'ok';
  await fire(); // the pause before asking again
  assert.equal(v.frames()[0].srcdoc, 'abcd');

  mode = 'lost';
  v.button('code').onclick();
  await v.settle();
  for (let i = 0; i < 6; i++) await fire();
  assert.match(v.frames()[1].srcdoc, /Code: no answer from the host/);
});

test('a loading indicator covers the tab, with progress, until the page has loaded', async () => {
  const v = await load();
  const answer = [];
  v.setCall(() => new Promise((r) => answer.push(r)));
  v.notify('ui/notifications/tool-result', { structuredContent: { view: 'app' } });
  await v.settle();
  const loader = () => v.ids.stage.children.find((c) => c.className === 'trustantLoader');
  const label = () => loader().children[2].textContent;
  assert.equal(label(), 'App initializing…');
  assert.equal(loader().children[4].textContent, 'Reload', 'a Reload button in the middle of the tab');
  assert.equal(loader().style.width, '1000px', 'over the whole pane');
  v.timers.splice(0).forEach((f) => f()); // 3 s without a piece: a build
  assert.match(label(), /Building the app/);
  answer[0]({ content: [{ type: 'text', text: 'ab' }], structuredContent: { next: 2, total: 4, version: 'v1' } });
  await v.settle();
  assert.equal(label(), 'App initializing… 50%');
  v.button('code').onclick();
  assert.equal(loader().style.display, 'none', 'hidden with its tab');
  v.button('app').onclick();
  assert.equal(loader().style.display, 'flex');
  answer[1]({ content: [{ type: 'text', text: 'cd' }], structuredContent: { next: 0, total: 4, version: 'v1' } });
  await v.settle();
  const f = v.frames()[0];
  assert.equal(f.srcdoc, 'abcd');
  assert.equal(label(), 'App initializing…');
  f.fire('load');
  assert.ok(v.ids.stage.children.includes(f.loader.el), 'a loaded app that drew nothing keeps the indicator and its Reload button');
  v.fromFrame(f, { jsonrpc: '2.0', method: 'trustant/shown', params: {} });
  assert.ok(!v.ids.stage.children.includes(f.loader?.el));
  assert.equal(v.ids.stage.children.filter((c) => c.className === 'trustantLoader').length, 1, 'only the Code tab is still loading');
});
