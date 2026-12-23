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


// The Env tab (spec/353-env-tab.md): env_get fills the table, the fixed and
// imported rows are shown but not edited, and Save sends the editable rows to
// env_save. viewhost.js reports a view's tool results to the page, which is
// how the workbench starts its redeploy.
// Run: node --test tests/env-view.test.mjs

import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const html = readFileSync(new URL('../main/mcpview-env.html', import.meta.url), 'utf8');
const script = html.match(/<script>([\s\S]*?)<\/script>/)[1];

class El {
  constructor(tag) { this.tag = tag; this.children = []; this.className = ''; this.value = ''; this.text = ''; this.title = ''; this.disabled = false; }
  set textContent(t) { this.text = t; this.children = []; }
  get textContent() { return this.text + this.children.map((c) => c.textContent).join(''); }
  set innerHTML(h) { this.children = []; this.text = h; }
  get classList() {
    const set = (f) => { const s = new Set(this.className.split(' ').filter(Boolean)); f(s); this.className = [...s].join(' '); };
    return { toggle: (c, v) => set((s) => (v ? s.add(c) : s.delete(c))), contains: (c) => this.className.split(' ').includes(c) };
  }
  appendChild(c) { this.children.push(c); return c; }
  all(f, out = []) { this.children.forEach((c) => { if (f(c)) out.push(c); c.all(f, out); }); return out; }
  focus() { this.focused = true; }
}

const VARS = [
  { name: 'OPS_USER', dev_value: 'shop', prod_value: '', locked: true },
  { name: 'OPS_PASSWORD', dev_value: '', prod_value: '', locked: true, hidden: true },
  { name: 'DB_URL', dev_value: 'postgres://x', prod_value: '', locked: true, imported: true, source: 'other.DB_URL' },
  { name: 'API_KEY', dev_value: 'dev', prod_value: 'prod' },
];

async function load(saveReply = { saved: true, redeploy: true }) {
  const ids = {};
  const document = { getElementById: (id) => (ids[id] ||= new El(id)), createElement: (t) => new El(t), addEventListener() {} };
  const calls = [];
  const TV = {
    ready: Promise.resolve(),
    data: (r) => r.structuredContent,
    notice() {},
    call: async (name, args) => {
      calls.push([name, JSON.parse(JSON.stringify(args))]);
      if (name === 'env_get') return { structuredContent: { app: 'shop', vars: VARS, prod_host: '' } };
      return saveReply.isError ? saveReply : { structuredContent: saveReply };
    },
  };
  vm.runInNewContext(script, { document, TV, JSON, Promise, Date });
  const tick = () => new Promise((r) => setTimeout(r, 0));
  await tick();
  const $ = (id) => ids[id];
  const inputs = () => $('rows').all((c) => c.tag === 'input');
  return { $, calls, tick, inputs };
}

test('only the app\'s own variables are editable', async () => {
  const v = await load();
  assert.deepEqual(v.calls, [['env_get', {}]]);
  // One editable row, already saved: dev and prod inputs, no name input.
  assert.deepEqual(v.inputs().map((i) => i.value), ['dev', 'prod']);
  const text = v.$('rows').textContent;
  for (const want of ['OPS_USER', 'fixed', 'DB_URL', 'imported', '(hidden)', 'API_KEY']) assert.ok(text.includes(want), want);
  assert.equal(v.$('saveBtn').disabled, true);
});

test('Save sends the editable rows and reports the redeploy', async () => {
  const v = await load();
  const [dev] = v.inputs();
  dev.value = 'dev2';
  dev.oninput();
  assert.equal(v.$('saveBtn').disabled, false);
  v.$('addBtn').onclick();
  const [name, ndev] = v.inputs().slice(-3);
  assert.ok(name.focused, 'the new name gets the focus');
  name.value = ' NEW_ONE '; name.oninput();
  ndev.value = 'x'; ndev.oninput();
  v.$('saveBtn').onclick();
  await v.tick();
  assert.deepEqual(v.calls[1], ['env_save', { vars: [
    { name: 'API_KEY', dev_value: 'dev2', prod_value: 'prod' },
    { name: 'NEW_ONE', dev_value: 'x', prod_value: '' },
  ] }]);
  assert.match(v.$('note').textContent, /Saved: the app is redeploying/);
  assert.equal(v.$('saveBtn').disabled, true);
});

test('a bad row is refused before the call, a failed redeploy is shown', async () => {
  const v = await load({ saved: true, redeploy_error: 'ops failed' });
  v.$('addBtn').onclick();
  const [name, dev] = v.inputs().slice(-3);
  name.value = '1BAD'; name.oninput();
  dev.value = 'x'; dev.oninput();
  v.$('saveBtn').onclick();
  await v.tick();
  assert.equal(v.calls.length, 1);
  assert.match(v.$('note').textContent, /not a variable name/);
  name.value = 'GOOD'; name.oninput();
  v.$('saveBtn').onclick();
  await v.tick();
  assert.match(v.$('note').textContent, /Saved, but the redeploy failed:\nops failed/);
});

test('viewhost reports a tool result to the page', async () => {
  const host = readFileSync(new URL('../main/web/js/viewhost.js', import.meta.url), 'utf8');
  const listeners = [];
  const frame = { style: {}, setAttribute() {}, isConnected: true, contentWindow: { postMessage() {} } };
  const window = { addEventListener: (_, f) => listeners.push(f), removeEventListener() {} };
  const seen = [];
  vm.runInNewContext(host, {
    window,
    document: { documentElement: { dataset: {} }, createElement: () => frame },
    fetch: async () => ({ ok: true, json: async () => ({ structuredContent: { saved: true, redeploy: true } }) }),
    JSON, Set, Array, encodeURIComponent,
  });
  window.TrustantViewHost.mount({ appendChild() {} }, 'env', 'shop', { onToolResult: (name, result) => seen.push([name, result.structuredContent.redeploy]) });
  listeners[0]({ source: frame.contentWindow, data: { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'env_save', arguments: { vars: [] } } } });
  await new Promise((r) => setTimeout(r, 0));
  assert.deepEqual(seen, [['env_save', true]]);
});
