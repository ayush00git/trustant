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

// The APP tab's shim (spec/22-mcpserver.md §6.4): storage the sandbox blocks is
// replaced in memory, and an app that throws while starting shows its error.
// Run: node --test tests/mcpapp-shim.test.mjs

import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const script = readFileSync(new URL('../main/mcpapp-shim.js', import.meta.url), 'utf8');

function load({ blocked = true } = {}) {
  const on = {}, sent = [], timers = [];
  const root = { firstElementChild: null, offsetHeight: 0, offsetWidth: 800 };
  const body = { children: [root], appendChild(e) { e.offsetHeight = 50; e.offsetWidth = 800; this.children.push(e); } };
  const document = {
    body, documentElement: { scrollWidth: 800, scrollHeight: 600 },
    getElementById: (id) => (id === 'root' ? root : null),
    createElement: () => ({ style: {}, setAttribute() {}, remove() { body.children = body.children.filter((c) => c !== this); } }),
  };
  const real = { getItem: () => 'real' };
  const window = {
    parent: { postMessage: (m) => sent.push(m) },
    addEventListener: (n, f) => (on[n] ||= []).push(f),
    removeEventListener: (n, f) => { on[n] = (on[n] || []).filter((x) => x !== f); },
  };
  for (const k of ['localStorage', 'sessionStorage']) {
    Object.defineProperty(window, k, { configurable: true, get() { if (blocked) throw new Error('sandboxed'); return real; } });
  }
  vm.runInNewContext(script, {
    window, document, history: {}, location: { origin: 'http://x', href: 'http://x/' },
    setInterval: (f) => timers.push(f), clearInterval() {}, setTimeout() {},
  });
  return {
    window, body, root, real,
    tick: () => timers[0](),
    fail: (message) => on.error.forEach((f) => f({ error: new Error(message) })),
    panel: () => body.children.find((c) => c.id === 'trustant-failure'),
    shown: () => sent.some((m) => m.method === 'trustant/shown'),
  };
}

test('blocked storage is replaced in memory', () => {
  const { localStorage: s, sessionStorage } = load().window;
  assert.equal(s.getItem('a'), null);
  s.setItem('a', 1);
  assert.equal(s.getItem('a'), '1');
  assert.equal(s.length, 1);
  assert.equal(s.key(0), 'a');
  assert.equal(s.key(1), null);
  assert.equal(sessionStorage.getItem('a'), null, 'the two are separate');
  s.removeItem('a');
  assert.equal(s.length, 0);
});

test('storage that works is left alone', () => {
  const v = load({ blocked: false });
  assert.equal(v.window.localStorage, v.real);
});

test('an app that throws before drawing shows its error, and the loading indicator goes', () => {
  const v = load();
  v.tick();
  assert.equal(v.panel(), undefined);
  assert.ok(!v.shown());
  v.fail('boom');
  v.tick();
  assert.match(v.panel().textContent, /boom/);
  assert.ok(v.shown());
  // It drew after all: the message goes.
  v.root.firstElementChild = {};
  v.tick();
  assert.equal(v.panel(), undefined);
});

test('an error in an app that is drawn shows nothing', () => {
  const v = load();
  v.root.firstElementChild = {};
  v.root.offsetHeight = 100;
  v.fail('late');
  v.tick();
  assert.equal(v.panel(), undefined);
  assert.ok(v.shown());
});
