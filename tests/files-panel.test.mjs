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
    let value = '';
    return {
        scrollTop: 0, style: {}, dataset: {},
        // Like a textarea: CRLF becomes LF.
        get value() { return value; },
        set value(v) { value = v.replace(/\r\n/g, '\n'); },
        focus() {}, setSelectionRange() {},
        get textContent() { return text; },
        // Like a browser: replacing the content resets the scroll position.
        set textContent(v) { text = v; this.scrollTop = 0; },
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
    const asked = [];
    const answers = [];
    const $ = (id) => (elements[id] ??= element());
    const context = vm.createContext({
        appName: 'demo',
        document: { getElementById: $, createElement: element, querySelectorAll: () => [] },
        window: { addEventListener() {} },
        confirm: (message) => { asked.push(message); return answers.shift() ?? false; },
        refreshGitStatus: () => { context.gitRefreshes++; },
        gitRefreshes: 0,
        fetch: (url, init = {}) => new Promise((resolve, reject) => pending.push({
            url,
            method: init.method ?? 'GET',
            body: init.body && JSON.parse(init.body),
            reject,
            reply: (data, status = 200) => resolve({
                ok: status < 300, status, json: async () => data, text: async () => JSON.stringify(data),
            }),
        })),
    });
    vm.runInContext(code, context);
    $('fileWindow').classList.add('hidden');
    return { $, pending, context, asked, answers };
}

test('a slow response does not overwrite the file selected after it', async () => {
    const { $, pending, context } = panel();
    context.openFile('a.txt');
    context.openFile('b.txt');
    pending[1].reply({ content: 'B' });
    await tick();
    pending[0].reply({ content: 'A' });
    await tick();
    assert.equal($('fileWindowContent').value, 'B');
});

test('a late failure does not overwrite the current file', async () => {
    const { $, pending, context } = panel();
    context.openFile('a.txt');
    context.openFile('b.txt');
    pending[1].reply({ content: 'B' });
    await tick();
    pending[0].reject(new Error('boom'));
    await tick();
    assert.equal($('fileWindowContent').value, 'B');
});

test('clicking a file opens the window, closing it empties it', async () => {
    const { $, pending, context } = panel();
    context.loadFileTree();
    pending.shift().reply({ files: [{ path: 'a.txt' }] });
    await tick();
    $('filesTree').children[0].onclick();
    assert.equal($('fileWindow').classList.contains('flex'), true);
    assert.equal($('fileWindow').classList.contains('hidden'), false);
    assert.equal($('fileWindowPath').textContent, 'a.txt');
    pending.shift().reply({ content: 'A' });
    await tick();
    assert.equal($('fileWindowContent').value, 'A');

    context.closeFileWindow();
    assert.equal($('fileWindow').classList.contains('hidden'), true);
    assert.equal($('fileWindowContent').value, '');
});

test('a response that arrives after the window was closed is discarded', async () => {
    const { $, pending, context } = panel();
    context.openFile('a.txt');
    context.closeFileWindow();
    pending.shift().reply({ content: 'A' });
    await tick();
    assert.equal($('fileWindowContent').value, '');
});

test('Refresh keeps the scroll position of the tree', async () => {
    const { $, pending, context } = panel();
    $('filesBody').scrollTop = 120;
    context.loadFileTree();
    $('filesBody').scrollTop = 0; // a hidden element loses it
    pending.shift().reply({ files: [{ path: 'a.txt' }] });
    await tick();
    assert.equal($('filesBody').scrollTop, 120);
});

test('folders are marked with arrows, files with a circle', async () => {
    const { $, pending, context } = panel();
    context.loadFileTree();
    pending.shift().reply({ files: [{ path: 'src', dir: true }, { path: 'src/a.ts' }, { path: 'b.txt' }] });
    await tick();
    const rows = $('filesTree').children;
    assert.deepEqual(rows.map((row) => row.children[0].textContent), ['▾ src', '○ a.ts', '○ b.txt']);

    rows.length = 0;
    vm.runInContext("filesCollapsed.add('src'); renderFileTree();", context);
    assert.deepEqual(rows.map((row) => row.children[0].textContent), ['▸ src', '○ b.txt']);
});

// Opens a.txt with the given content and types text over it.
async function editing(content, text, extra = {}) {
    const p = panel();
    p.context.openFile('a.txt');
    p.pending.shift().reply({ content, hash: 'h1', editable: true, ...extra });
    await tick();
    p.$('fileWindowContent').value = text;
    p.context.updateFileSaveBtn();
    return p;
}

test('Save sends the text with the hash it was read with', async () => {
    const { $, pending, context } = await editing('old', 'new');
    assert.equal($('fileWindowSaveBtn').disabled, false);
    context.saveFileContent();
    const put = pending.shift();
    assert.equal(put.method, 'PUT');
    assert.deepEqual(put.body, { content: 'new', hash: 'h1' });
    put.reply({ content: 'new', hash: 'h2' });
    await tick();
    assert.equal($('fileWindowMessage').textContent, 'Saved.');
    assert.equal($('fileWindowSaveBtn').disabled, true);
    assert.equal(context.gitRefreshes, 1);

    $('fileWindowContent').value = 'newer';
    context.saveFileContent();
    assert.equal(pending.shift().body.hash, 'h2');
});

test('CRLF line endings survive a save, and do not count as a change', async () => {
    const { $, pending, context } = await editing('a\r\nb\r\n', 'a\nb\n');
    assert.equal($('fileWindowSaveBtn').disabled, true);
    $('fileWindowContent').value = 'a\nc\n';
    context.saveFileContent();
    const put = pending.shift();
    assert.equal(put.body.content, 'a\r\nc\r\n');
    put.reply({ content: 'a\r\nc\r\n', hash: 'h2' });
    await tick();
    assert.equal($('fileWindowMessage').textContent, 'Saved.');
});

test('a file changed on disk is overwritten only when confirmed', async () => {
    const { $, pending, context, asked, answers } = await editing('old', 'mine');
    context.saveFileContent();
    pending.shift().reply({ error: 'changed', hash: 'h9' }, 409);
    await tick();
    assert.equal(asked.length, 1);
    assert.equal(pending.length, 0);
    assert.equal($('fileWindowContent').value, 'mine');

    answers.push(true);
    context.saveFileContent();
    pending.shift().reply({ error: 'changed', hash: 'h9' }, 409);
    await tick();
    assert.deepEqual(pending.shift().body, { content: 'mine', hash: 'h9' });
});

test('a failed save keeps the text and can be retried', async () => {
    const { $, pending, context } = await editing('old', 'mine');
    context.saveFileContent();
    pending.shift().reply({ error: 'The file no longer exists' }, 404);
    await tick();
    assert.equal($('fileWindowMessage').textContent, 'Not saved: The file no longer exists');
    assert.equal($('fileWindowContent').value, 'mine');
    assert.equal($('fileWindowSaveBtn').disabled, false);
});

test('closing with unsaved changes asks first', async () => {
    const { $, context, asked, answers } = await editing('old', 'mine');
    context.closeFileWindow();
    assert.equal($('fileWindow').classList.contains('hidden'), false);
    assert.equal($('fileWindowContent').value, 'mine');
    answers.push(true);
    context.closeFileWindow();
    assert.equal($('fileWindow').classList.contains('hidden'), true);
    context.closeFileWindow(); // Escape with no window open
    assert.equal(asked.length, 2);
});

test('a managed file is read-only', async () => {
    const { $ } = await editing('old', 'old', { editable: false });
    assert.equal($('fileWindowContent').readOnly, true);
    assert.equal($('fileWindowSaveBtn').classList.contains('hidden'), true);
});

test('only deletable files have a trash icon, and it asks first', async () => {
    const { $, pending, context, asked, answers } = panel();
    context.loadFileTree();
    pending.shift().reply({ files: [{ path: 'src', dir: true }, { path: '.env' }, { path: 'a.txt', deletable: true }] });
    await tick();
    const [src, env, a] = $('filesTree').children;
    assert.deepEqual([src, env, a].map((row) => row.children.length), [1, 1, 2]);

    let stopped = 0;
    const click = () => a.children[1].onclick({ stopPropagation: () => stopped++ });
    click();
    assert.equal(asked.length, 1);
    assert.equal(pending.length, 0);

    answers.push(true);
    click();
    const del = pending.shift();
    assert.equal(del.method, 'DELETE');
    assert.match(del.url, /path=a\.txt$/);
    del.reply({ error: 'denied' }, 403);
    await tick();
    pending.shift().reply({ files: [] });
    await tick();
    assert.equal($('filesError').textContent, 'Could not delete a.txt: denied');
    assert.equal($('filesError').classList.contains('hidden'), false);
    assert.equal(stopped, 2);
});
