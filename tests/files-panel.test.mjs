// Files side panel (spec/11-files.md): runs web/js/files-panel.js against
// a stub DOM, with fetches resolved by hand to control their order.
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const code = fs.readFileSync(new URL('../main/web/js/files-panel.js', import.meta.url), 'utf8');

const tick = () => new Promise((resolve) => setImmediate(resolve));

function element() {
    const classes = new Set();
    let text = '';
    return {
        scrollTop: 0, style: {}, dataset: {},
        get textContent() { return text; },
        // Like a browser: replacing the content resets the scroll position.
        set textContent(value) { text = value; this.scrollTop = 0; },
        children: [],
        appendChild(child) { this.children.push(child); },
        setAttribute() {},
        classList: {
            add: (c) => classes.add(c),
            remove: (c) => classes.delete(c),
            contains: (c) => classes.has(c),
            toggle: (c, on) => (on ? classes.add(c) : classes.delete(c)),
        },
    };
}

function panel() {
    const elements = {};
    const pending = [];
    const $ = (id) => (elements[id] ??= element());
    const context = vm.createContext({
        appName: 'demo',
        document: { getElementById: $, createElement: element, querySelectorAll: () => [] },
        fetch: (url) => new Promise((resolve, reject) => pending.push({
            url,
            reject,
            reply: (data) => resolve({ ok: true, json: async () => data }),
        })),
    });
    vm.runInContext(code, context);
    return { $, pending, context };
}

async function withOpenFile() {
    const p = panel();
    p.context.openFile('a.txt');
    p.pending.shift().reply({ content: 'old' });
    await tick();
    p.$('filesContent').scrollTop = 120;
    return p;
}

test('a slow response does not overwrite the file selected after it', async () => {
    const { $, pending, context } = panel();
    context.openFile('a.txt');
    context.openFile('b.txt');
    pending[1].reply({ content: 'B' });
    await tick();
    pending[0].reply({ content: 'A' });
    await tick();
    assert.equal($('filesContent').textContent, 'B');
});

test('a late failure does not overwrite the current file', async () => {
    const { $, pending, context } = panel();
    context.openFile('a.txt');
    context.openFile('b.txt');
    pending[1].reply({ content: 'B' });
    await tick();
    pending[0].reject(new Error('boom'));
    await tick();
    assert.equal($('filesContent').textContent, 'B');
});

test('of two loads of the same file the newer one wins', async () => {
    const { $, pending, context } = panel();
    context.openFile('a.txt');
    context.openFile('a.txt', { refresh: true });
    pending[1].reply({ content: 'new' });
    await tick();
    pending[0].reply({ content: 'old' });
    await tick();
    assert.equal($('filesContent').textContent, 'new');
});

test('Refresh keeps the content and the scroll position', async () => {
    const { $, pending, context } = await withOpenFile();
    context.loadFileTree();
    assert.equal($('filesBody').classList.contains('hidden'), false);
    pending.shift().reply({ files: [{ path: 'a.txt' }] });
    await tick();
    assert.equal($('filesContent').textContent, 'old');
    pending.shift().reply({ content: 'new' });
    await tick();
    assert.equal($('filesContent').textContent, 'new');
    assert.equal($('filesContent').scrollTop, 120);
});

test('Refresh clears a file that was deleted', async () => {
    const { $, pending, context } = await withOpenFile();
    context.loadFileTree();
    pending.shift().reply({ files: [] });
    await tick();
    assert.equal($('filesContent').textContent, '');
    assert.equal($('filesCurrentPath').textContent, 'Select a file');
});

test('folders are marked with arrows, files with a circle', async () => {
    const { $, pending, context } = panel();
    context.loadFileTree();
    pending.shift().reply({ files: [{ path: 'src', dir: true }, { path: 'src/a.ts' }, { path: 'b.txt' }] });
    await tick();
    const rows = $('filesTree').children;
    assert.deepEqual(rows.map((row) => row.textContent), ['▾ src', '○ a.ts', '○ b.txt']);

    rows.length = 0;
    vm.runInContext("filesCollapsed.add('src'); renderFileTree();", context);
    assert.deepEqual(rows.map((row) => row.textContent), ['▸ src', '○ b.txt']);
});
