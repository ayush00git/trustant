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

// The API tab of the workbench view (spec/22-mcpserver.md §6a): it lists the
// functions with action_list and calls one through app_fetch, the key/value
// parameters going in the query of a GET or in the JSON body of a POST, with an
// optional sub-path and key/value headers.
// Run: node --test tests/api-view.test.mjs

import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const html = readFileSync(new URL('../main/mcpview-api.html', import.meta.url), 'utf8');
const script = html.match(/<script>([\s\S]*?)<\/script>/)[1];

class El {
  constructor(tag) { this.tag = tag; this.children = []; this.className = ''; this.value = ''; this.text = ''; this.title = ''; }
  set textContent(t) { this.text = t; this.children = []; }
  get textContent() { return this.text + this.children.map((c) => c.textContent).join(''); }
  set innerHTML(h) { this.children = []; this.text = h; }
  get classList() {
    const set = (f) => { const s = new Set(this.className.split(' ').filter(Boolean)); f(s); this.className = [...s].join(' '); };
    return {
      add: (c) => set((s) => s.add(c)), remove: (c) => set((s) => s.delete(c)),
      toggle: (c, v) => set((s) => ((v === undefined ? !s.has(c) : v) ? s.add(c) : s.delete(c))),
      contains: (c) => this.className.split(' ').includes(c),
    };
  }
  appendChild(c) { this.children.push(c); return c; }
  all(f, out = []) { this.children.forEach((c) => { if (f(c)) out.push(c); c.all(f, out); }); return out; }
  querySelectorAll(sel) { const cls = sel.split('.')[1]; return this.all((c) => c.className.split(' ').includes(cls)); }
  focus() {}
}

async function load({ records = true } = {}) {
  const ids = {};
  const document = {
    getElementById: (id) => (ids[id] ||= new El(id)),
    createElement: (t) => new El(t),
    addEventListener() {},
  };
  const calls = [];
  let reply = { status: 200, statusText: 'OK', headers: { 'content-type': 'application/json' }, body: Buffer.from('{"ok":true}').toString('base64') };
  const TV = {
    ready: Promise.resolve({}),
    call: async (name, args) => {
      calls.push([name, args]);
      if (name === 'action_list') {
        return { structuredContent: { actions: [
          { action: 'api/hello', url: 'http://app.example/api/my/api/hello', ...(records ? { deployed: '2026-12-17T10:00:00Z' } : {}) },
          { action: 'api/add', url: 'http://app.example/api/my/api/add', ...(records ? { deployed: 'never' } : {}) },
        ] } };
      }
      return { structuredContent: reply };
    },
    data: (r) => r.structuredContent,
    notice() {},
  };
  vm.runInNewContext(script, { document, TV, TextEncoder, TextDecoder, btoa, atob, Date, JSON, encodeURIComponent });
  const settle = () => new Promise((r) => setTimeout(r, 5));
  await settle();
  const fn = (name) => ids.list.children.find((d) => d.children[0] && d.children[0].textContent === name);
  const rows = () => ids.params.children;
  const type = (input, v) => { input.value = v; input.oninput(); };
  return { ids, calls, settle, fn, rows, type, setReply: (r) => { reply = r; } };
}

test('lists the functions, marking one never deployed', async () => {
  const v = await load();
  assert.deepEqual(JSON.parse(JSON.stringify(v.calls[0])), ['action_list', {}]);
  assert.equal(v.ids.status.textContent, '2 functions');
  assert.equal(v.fn('api/add').children[1].textContent, 'not deployed');
  assert.ok(v.fn('api/add').children[1].className.includes('warn'));
});

test('GET: the parameters go in the query string', async () => {
  const v = await load();
  v.fn('api/hello').onclick();
  v.type(v.rows()[0].children[0], 'name');
  v.type(v.rows()[0].children[1], 'Ada Lovelace');
  v.ids.addBtn.onclick();
  assert.equal(v.rows().length, 2);
  v.type(v.rows()[1].children[0], 'n');
  v.type(v.rows()[1].children[1], '3');
  assert.match(v.ids.request.textContent, /^GET \/api\/my\/api\/hello\?name=Ada%20Lovelace&n=3$/);
  v.ids.callBtn.onclick();
  await v.settle();
  assert.deepEqual(JSON.parse(JSON.stringify(v.calls.at(-1))), ['app_fetch', { method: 'GET', path: '/api/my/api/hello?name=Ada%20Lovelace&n=3' }]);
  assert.equal(v.ids.respStatus.textContent, '200 OK');
  assert.equal(v.ids.response.textContent, '{\n  "ok": true\n}');
});

test('POST: the parameters become a JSON body, typed when they parse', async () => {
  const v = await load();
  v.fn('api/add').onclick();
  v.ids.method.value = 'POST';
  v.ids.method.onchange();
  v.type(v.rows()[0].children[0], 'a');
  v.type(v.rows()[0].children[1], '2');
  v.ids.addBtn.onclick();
  v.type(v.rows()[1].children[0], 'who');
  v.type(v.rows()[1].children[1], 'Ada');
  v.ids.addBtn.onclick(); // an empty row is left out
  v.ids.callBtn.onclick();
  await v.settle();
  const [name, args] = v.calls.at(-1);
  assert.equal(name, 'app_fetch');
  assert.equal(args.method, 'POST');
  assert.equal(args.path, '/api/my/api/add');
  assert.equal(args.headers['Content-Type'], 'application/json');
  assert.deepEqual(JSON.parse(Buffer.from(args.body, 'base64').toString()), { a: 2, who: 'Ada' });
});

test('a removed parameter is not sent, and an error status is shown as such', async () => {
  const v = await load();
  v.fn('api/hello').onclick();
  v.type(v.rows()[0].children[0], 'x');
  v.type(v.rows()[0].children[1], '1');
  v.rows()[0].children[2].onclick();
  assert.equal(v.rows().length, 1, 'an empty row stays');
  v.setReply({ status: 500, statusText: 'Internal Server Error', headers: { 'content-type': 'text/plain' }, body: Buffer.from('boom').toString('base64') });
  v.ids.callBtn.onclick();
  await v.settle();
  assert.equal(v.calls.at(-1)[1].path, '/api/my/api/hello');
  assert.ok(v.ids.respStatus.className.includes('bad'));
  assert.equal(v.ids.response.textContent, 'boom');
});

test('a sub-path goes after the function, headers are sent as typed', async () => {
  const v = await load();
  v.fn('api/hello').onclick();
  v.ids.subpath.value = '//items/42';
  v.ids.subpath.oninput();
  v.type(v.rows()[0].children[0], 'q');
  v.type(v.rows()[0].children[1], 'x');
  const hdr = () => v.ids.headers.children;
  v.type(hdr()[0].children[0], 'Authorization');
  v.type(hdr()[0].children[1], 'Bearer abc');
  v.ids.addHeaderBtn.onclick();
  v.type(hdr()[1].children[0], 'X-Trace');
  v.type(hdr()[1].children[1], '1');
  assert.equal(v.ids.url.textContent, 'http://app.example/api/my/api/hello/items/42');
  assert.equal(v.ids.request.textContent, 'GET /api/my/api/hello/items/42?q=x\nAuthorization: Bearer abc\nX-Trace: 1');
  v.ids.callBtn.onclick();
  await v.settle();
  assert.deepEqual(JSON.parse(JSON.stringify(v.calls.at(-1))), ['app_fetch', {
    method: 'GET', path: '/api/my/api/hello/items/42?q=x', headers: { Authorization: 'Bearer abc', 'X-Trace': '1' },
  }]);
});

test('POST keeps a Content-Type the user typed', async () => {
  const v = await load();
  v.fn('api/add').onclick();
  v.ids.method.value = 'POST';
  v.ids.method.onchange();
  v.type(v.ids.headers.children[0].children[0], 'content-type');
  v.type(v.ids.headers.children[0].children[1], 'application/vnd.api+json');
  v.ids.callBtn.onclick();
  await v.settle();
  assert.deepEqual(JSON.parse(JSON.stringify(v.calls.at(-1)[1].headers)), { 'content-type': 'application/vnd.api+json' });
});

test('functions without a deploy record show no deploy line (workbench Chat panel)', async () => {
  const v = await load({ records: false });
  assert.equal(v.fn('api/add').children.length, 1);
});
