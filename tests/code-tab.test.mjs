// Code tab (spec/11-files.md): runs web/js/code-highlight.js and code-tab.js
// against a stub DOM, with fetches resolved by hand to control their order.
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const code = ['code-highlight', 'code-tab']
    .map((name) => fs.readFileSync(new URL(`../main/web/js/${name}.js`, import.meta.url), 'utf8')).join('\n');

const tick = () => new Promise((resolve) => setImmediate(resolve));

function element() {
    const classes = new Set();
    let text = '';
    let value = '';
    return {
        scrollTop: 0, scrollLeft: 0, clientHeight: 180, selectionStart: 0, selectionEnd: 0, dataset: {},
        style: { setProperty() {} },
        // Like a textarea: CRLF becomes LF.
        get value() { return value; },
        set value(v) { value = v.replace(/\r\n/g, '\n'); },
        focus() {}, setSelectionRange(a, b) { this.selectionStart = a; this.selectionEnd = b; },
        get textContent() { return text; },
        // Like a browser: replacing the content resets the scroll position.
        set textContent(v) { text = v; this.scrollTop = 0; },
        children: [],
        appendChild(child) { this.children.push(child); },
        replaceChildren(...children) { this.children = children; },
        setAttribute() {},
        classList: {
            add: (c) => classes.add(c),
            remove: (c) => classes.delete(c),
            contains: (c) => classes.has(c),
            toggle: (c, on) => (on ? classes.add(c) : classes.delete(c)),
        },
    };
}

function panel(stored = {}) {
    const elements = {};
    const pending = [];
    const asked = [];
    const answers = [];
    const $ = (id) => (elements[id] ??= element());
    const context = vm.createContext({
        appName: 'demo',
        document: { getElementById: $, createElement: element, querySelectorAll: () => [] },
        window: { addEventListener() {} },
        ResizeObserver: class { observe() {} },
        localStorage: { getItem: (k) => stored[k] ?? null, setItem: (k, v) => { stored[k] = v; } },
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
    return { $, pending, context, asked, answers, stored };
}

test('a slow response does not overwrite the file selected after it', async () => {
    const { $, pending, context } = panel();
    context.openFile('a.txt');
    context.openFile('b.txt');
    pending[1].reply({ content: 'B' });
    await tick();
    pending[0].reply({ content: 'A' });
    await tick();
    assert.equal($('codeText').value, 'B');
});

test('a late failure does not overwrite the current file', async () => {
    const { $, pending, context } = panel();
    context.openFile('a.txt');
    context.openFile('b.txt');
    pending[1].reply({ content: 'B' });
    await tick();
    pending[0].reject(new Error('boom'));
    await tick();
    assert.equal($('codeText').value, 'B');
});

test('clicking a file opens it and keeps its row highlighted', async () => {
    const { $, pending, context } = panel();
    context.loadFileTree();
    pending.shift().reply({ files: [{ path: 'a.txt' }] });
    await tick();
    $('filesTree').children[0].onclick();
    assert.equal($('codePath').textContent, 'a.txt');
    pending.shift().reply({ content: 'A' });
    await tick();
    assert.equal($('codeText').value, 'A');
    $('filesTree').children.length = 0;
    context.renderFileTree();
    assert.equal($('filesTree').children[0].classList.contains('nu-tree-item-active'), true);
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
    p.$('codeText').value = text;
    p.context.updateFileSaveBtn();
    return p;
}

test('Save sends the text with the hash it was read with', async () => {
    const { $, pending, context } = await editing('old', 'new');
    assert.equal($('codeSaveBtn').disabled, false);
    context.saveFileContent();
    const put = pending.shift();
    assert.equal(put.method, 'PUT');
    assert.deepEqual(put.body, { content: 'new', hash: 'h1' });
    put.reply({ content: 'new', hash: 'h2' });
    await tick();
    assert.equal($('codeMessage').textContent, 'Saved.');
    assert.equal($('codeSaveBtn').disabled, true);
    assert.equal(context.gitRefreshes, 1);

    $('codeText').value = 'newer';
    context.saveFileContent();
    assert.equal(pending.shift().body.hash, 'h2');
});

test('CRLF line endings survive a save, and do not count as a change', async () => {
    const { $, pending, context } = await editing('a\r\nb\r\n', 'a\nb\n');
    assert.equal($('codeSaveBtn').disabled, true);
    $('codeText').value = 'a\nc\n';
    context.saveFileContent();
    const put = pending.shift();
    assert.equal(put.body.content, 'a\r\nc\r\n');
    put.reply({ content: 'a\r\nc\r\n', hash: 'h2' });
    await tick();
    assert.equal($('codeMessage').textContent, 'Saved.');
});

test('a file changed on disk is overwritten only when confirmed', async () => {
    const { $, pending, context, asked, answers } = await editing('old', 'mine');
    context.saveFileContent();
    pending.shift().reply({ error: 'changed', hash: 'h9' }, 409);
    await tick();
    assert.equal(asked.length, 1);
    assert.equal(pending.length, 0);
    assert.equal($('codeText').value, 'mine');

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
    assert.equal($('codeMessage').textContent, 'Not saved: The file no longer exists');
    assert.equal($('codeText').value, 'mine');
    assert.equal($('codeSaveBtn').disabled, false);
});

test('opening another file with unsaved changes asks first', async () => {
    const { $, pending, context, asked, answers } = await editing('old', 'mine');
    context.openFile('b.txt');
    assert.equal(asked.length, 1);
    assert.equal(pending.length, 0);
    assert.equal($('codeText').value, 'mine');
    context.openFile('a.txt'); // the same file: nothing to ask, nothing lost
    assert.equal(asked.length, 1);
    assert.equal($('codeText').value, 'mine');
    answers.push(true);
    context.openFile('b.txt');
    pending.shift().reply({ content: 'B' });
    await tick();
    assert.equal($('codeText').value, 'B');
});

test('a managed file is read-only', async () => {
    const { $ } = await editing('old', 'old', { editable: false });
    assert.equal($('codeText').readOnly, true);
    assert.equal($('codeSaveBtn').classList.contains('hidden'), true);
});

test('only what is deletable has a trash icon, and it asks first', async () => {
    const { $, pending, context, asked, answers } = panel();
    context.loadFileTree();
    pending.shift().reply({ files: [{ path: 'node_modules', dir: true }, { path: '.env' }, { path: 'a.txt', deletable: true }] });
    await tick();
    const [modules, env, a] = $('filesTree').children;
    assert.deepEqual([modules, env, a].map((row) => row.children.length), [1, 1, 2]);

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

test('deleting a folder drops the open file it holds, not one beside it', async () => {
    for (const [open, left] of [['src/a.txt', ''], ['src2/a.txt', 'x']]) {
        const { $, pending, context, asked, answers } = panel();
        context.openFile(open);
        pending.shift().reply({ content: 'x', editable: true });
        await tick();
        answers.push(true);
        context.deleteEntry({ path: 'src', dir: true });
        assert.match(asked[0], /the folder src and everything in it/);
        pending.shift().reply({ status: 'ok' });
        await tick();
        assert.equal($('codeText').value, left);
    }
});

test('a file replaced by a folder is not deleted, and the new list is shown', async () => {
    const { $, pending, context, answers } = panel();
    answers.push(true);
    context.deleteEntry({ path: 'scratch' }); // as listed, before the folder took its place
    const del = pending.shift();
    assert.match(del.url, /path=scratch$/);
    del.reply({ error: 'It is now a folder' }, 409);
    await tick();
    pending.shift().reply({ files: [{ path: 'scratch', dir: true, deletable: true }] });
    await tick();
    assert.equal($('filesError').textContent, 'Could not delete scratch: It is now a folder');
    assert.equal($('filesError').classList.contains('hidden'), false);

    answers.push(true);
    context.deleteEntry({ path: 'scratch', dir: true });
    assert.match(pending.shift().url, /path=scratch&dir=true$/);
});

test('New file creates it, unfolds its folder and opens it', async () => {
    const { $, pending, context } = panel();
    vm.runInContext("filesCollapsed.add('src')", context);
    context.showNewFileModal('src/');
    assert.equal($('newFileName').value, 'src/');
    context.createNewFile(); // no name yet
    assert.equal(pending.length, 0);

    $('newFileName').value = 'src/new.css';
    context.createNewFile();
    let req = pending.shift();
    assert.equal(req.method, 'POST');
    assert.match(req.url, /path=src%2Fnew\.css$/);
    req.reply({ error: 'already exists' }, 409);
    await tick();
    assert.equal($('newFileError').textContent, 'already exists');
    assert.equal($('newFileModal').classList.contains('hidden'), false);

    context.createNewFile();
    pending.shift().reply({ path: 'src/new.css' });
    await tick();
    assert.equal($('newFileModal').classList.contains('hidden'), true);
    pending.shift().reply({ files: [{ path: 'src', dir: true }, { path: 'src/new.css' }] });
    await tick();
    assert.equal($('filesTree').children.length, 2);
    pending.shift().reply({ content: '', hash: 'h', editable: true });
    await tick();
    assert.equal($('codePath').textContent, 'src/new.css');
    assert.equal($('codeText').readOnly, false);
});

test('coming back to the tab shows the version on disk, but never over unsaved changes', async () => {
    const { $, pending, context } = await editing('old', 'old');
    const back = async (reply, status) => {
        context.showCodeTab(false);
        context.showCodeTab(true);
        pending.shift().reply({ files: [] });
        if (reply) pending.shift().reply(reply, status);
        await tick();
        assert.equal(pending.length, 0);
    };
    $('codeText').scrollTop = 50;
    await back({ content: 'agent', hash: 'h2', editable: true });
    assert.equal($('codeText').value, 'agent');
    assert.equal($('codeText').scrollTop, 50);

    $('codeText').value = 'mine';
    await back();
    assert.equal($('codeText').value, 'mine');

    $('codeText').value = 'agent';
    await back({}, 404);
    assert.equal($('codeText').value, '');
    assert.equal($('codeMessage').textContent, 'a.txt no longer exists.');
});

test('files start at a third, and the layout is remembered', () => {
    const first = panel();
    first.context.showCodeTab(true);
    assert.equal(first.$('codeFiles').style.flex, `${1 / 3} 1 0px`);
    assert.equal(first.$('codeFiles').classList.contains('hidden'), false);
    first.context.toggleCodeFiles();
    assert.equal(first.$('codeFiles').classList.contains('hidden'), true);
    assert.equal(first.$('codeEditor').style.flex, '1 1 0px');

    const again = panel(first.stored);
    again.context.showCodeTab(true);
    assert.equal(again.$('codeFiles').classList.contains('hidden'), true);
    again.context.toggleCodeFiles();
    assert.equal(again.$('codeFiles').classList.contains('hidden'), false);

    const broken = panel({ 'trustant.code': '{"split":"x"', 'trustant-code-theme': 'gone' });
    broken.context.showCodeTab(true);
    assert.equal(broken.$('codeFiles').style.flex, `${1 / 3} 1 0px`);
    assert.equal(broken.$('codeView').dataset.codeTheme, 'basic-light');
});

test('a theme is applied by Save only, which also closes the window', () => {
    const { $, context, stored } = panel();
    context.showCodeTab(true);
    context.showCodeThemeModal();
    $('codeThemeList').children[3].onclick();
    assert.equal($('codeView').dataset.codeTheme, 'basic-light');
    context.hideCodeModal('codeThemeModal');
    assert.equal(stored['trustant-code-theme'], undefined);

    context.showCodeThemeModal();
    $('codeThemeList').children[3].onclick();
    context.saveCodeTheme();
    assert.equal($('codeView').dataset.codeTheme, 'hack-the-box');
    assert.equal(stored['trustant-code-theme'], 'hack-the-box');
    assert.equal($('codeThemeModal').classList.contains('hidden'), true);
});

test('highlighting never changes the text', () => {
    const { context } = panel();
    const lines = (text, path) => {
        context.args = [text, path];
        return vm.runInContext('CodeHighlight.lines(...args)', context);
    };
    const samples = ['', '\n', 'const a = /[\'"/]/g; // x\n`a\n${b}`', '<a b="c">d &amp; <script>let x = 1</script>', "don't 'open",
        '"""doc\nx', '/* open', '#!/bin/sh\necho "$X" # y', 'é 漢字 🎉\tend', '{"a": [1, true]}', '.a { color: #fff }', '<', '```\nx'];
    for (const ext of ['ts', 'tsx', 'py', 'html', 'css', 'json', 'yml', 'sh', 'toml', 'md', 'sql', 'go', 'txt']) {
        for (const text of samples) {
            assert.equal(lines(text, 'a.' + ext).map((line) => line.map((t) => t[1]).join('')).join('\n'), text, `${ext}: ${text}`);
        }
    }
    assert.deepEqual(JSON.parse(JSON.stringify(lines('return 1', 'a.js'))), [[['k', 'return'], ['', ' '], ['n', '1']]]);
});

test('Tab inserts the indentation of the file', () => {
    const { $, context } = panel();
    const inserted = [];
    context.document.execCommand = (command, ui, text) => inserted.push(text);
    const tab = (path, text) => {
        context.selectFile(path);
        context.fileEditorKey({ key: 'Tab', target: { value: text, readOnly: false }, preventDefault() {} });
        return inserted.pop();
    };
    assert.equal(tab('Makefile', ''), '\t');
    assert.equal(tab('src/main.go', ''), '\t');
    assert.equal(tab('a.conf', 'a {\n\tb;\n\tc;\n}\n'), '\t');
    assert.equal(tab('a.js', 'a {\n  b {\n    c\n  }\n}\n'), '  ');
    assert.equal(tab('a.js', 'a {\n    b {\n        c\n    }\n}\n'), '    ');
    assert.equal(tab('new.py', ''), '    ');
    assert.equal(tab('new.css', ''), '  ');
});
