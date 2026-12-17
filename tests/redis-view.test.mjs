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

// The Redis browser view knows the app's prefix (spec/23-browsers.md): it is a
// fixed label, a typed prefix is not added twice, and a key opens by name when
// keys cannot be listed. Run: node --test tests/redis-view.test.mjs

import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const html = readFileSync(new URL('../main/mcpview-redis.html', import.meta.url), 'utf8');
const script = html.match(/<script>([\s\S]*?)<\/script>/)[1];

class El {
  constructor(tag) { this.tag = tag; this.children = []; this.className = ''; this.style = {}; this.dataset = {}; this.value = ''; this.text = ''; this.on = {}; }
  set textContent(t) { this.text = t; this.children = []; }
  get textContent() { return this.text + this.children.map((c) => c.textContent).join(''); }
  get lastChild() { return this.children[this.children.length - 1]; }
  get classList() {
    const set = (f) => { const s = new Set(this.className.split(' ').filter(Boolean)); f(s); this.className = [...s].join(' '); };
    return { add: (c) => set((s) => s.add(c)), remove: (c) => set((s) => s.delete(c)), toggle: (c, v) => set((s) => (v ? s.add(c) : s.delete(c))) };
  }
  appendChild(c) { this.children.push(c); return c; }
  addEventListener(n, f) { this.on[n] = f; }
  focus() {}
  all() { return [this, ...this.children.flatMap((c) => (c.all ? c.all() : []))]; }
}

// Loads the view; answer(name, args) plays the server.
async function load(answer) {
  const ids = {}; const calls = [];
  const label = new El('span'); label.className = 'prefix mono';
  const byId = (id) => (ids[id] ||= new El(id));
  byId('pattern').value = '*';
  const document = {
    getElementById: byId,
    createElement: (t) => new El(t),
    createTextNode: (t) => { const e = new El('#text'); e.text = t; return e; },
    querySelectorAll: (sel) => [label, ...Object.values(ids).flatMap((e) => e.all())].filter((e) => e.className.split(' ').includes(sel.slice(1))),
  };
  const TV = { ready: Promise.resolve(), data: (r) => r, call: async (name, args) => { calls.push([name, { ...args }]); return answer(name, args); } };
  vm.runInNewContext(script, { document, TV, Node: El });
  const settle = () => new Promise((r) => setTimeout(r, 5));
  await settle();
  return { byId, calls, label, settle };
}

const value = (key) => ({ key, type: 'string', ttl_ms: -1, length: 1, value: 'v' });
const server = (over = {}) => (name, args) => {
  if (over[name]) return over[name](args);
  if (name === 'redis_info') return { prefix: 'app1:' };
  if (name === 'redis_scan') return { prefix: 'app1:', keys: [{ key: 'app1:odd', type: 'string', ttl_ms: -1 }], cursor: '0', done: true };
  return value(args.key);
};
const last = (calls, name) => calls.filter((c) => c[0] === name).pop()[1];

test('the prefix is shown even when the scan fails', async () => {
  const v = await load(server({ redis_scan: () => { throw new Error('down'); } }));
  assert.equal(v.label.textContent, 'app1:');
  assert.equal(v.byId('err').textContent, 'down');
});

test('a prefix typed in the pattern is removed once', async () => {
  const v = await load(server());
  for (const [typed, sent] of [['app1:user:*', 'user:*'], ['user:*', 'user:*'], ['app1:', '*'], ['app1:app1:x', 'app1:x']]) {
    v.byId('pattern').value = typed; v.byId('scanBtn').onclick(); await v.settle();
    assert.equal(last(v.calls, 'redis_scan').pattern, sent);
  }
});

test('a key clicked in the list is sent unchanged', async () => {
  const v = await load(server());
  v.byId('keys').children[0].onclick(); await v.settle();
  assert.equal(last(v.calls, 'redis_get').key, 'app1:odd');
});

test('New key drops a typed prefix', async () => {
  const v = await load(server());
  v.byId('newBtn').onclick();
  const all = v.byId('detail').all();
  assert.ok(all.some((e) => e.className === 'prefix mono' && e.textContent === 'app1:'));
  all.find((e) => e.placeholder === 'key').value = 'app1:k';
  await all.find((e) => e.textContent === 'Create').onclick();
  assert.equal(last(v.calls, 'redis_set').key, 'k');
  assert.equal(last(v.calls, 'redis_set').nx, true);
});

test('without listing, a key opens by its exact name', async () => {
  const v = await load(server({ redis_scan: () => ({ prefix: 'app1:', keys: [], cursor: '0', done: true, listing_error: 'no listing' }) }));
  const all = v.byId('keys').all();
  assert.match(v.byId('keys').textContent, /no listing/);
  assert.doesNotMatch(v.byId('keys').textContent, /No keys match/);
  all.find((e) => e.tag === 'input').value = 'app1:user:1';
  all.find((e) => e.tag === 'button').onclick(); await v.settle();
  assert.equal(last(v.calls, 'redis_get').key, 'user:1');
});
