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

// Code tab of the Chat panel (spec/11-files.md): the files of the app on the
// left, the editor on the right. Clicking a file opens it in the editor; a row's
// icons create a file in a folder and delete the file or the folder.
//
// Loaded by app.html as a plain script, after code-highlight.js: these are
// globals, called from its inline handlers. It uses appName,
// copyTextToClipboard and refreshGitStatus from that page.

// The file in the editor: {path, hash, eol, saved}, or null when none is loaded.
// hash is the version on disk, saved the editor's text as last read or saved.
let filesCurrent = null;
let filesSelected = ''; // the highlighted row, also while its file loads
let filesSaving = false;
let filesCollapsed = new Set();
let filesEntries = [];
// Bumped whenever the editor opens or drops a file; a response whose number is
// no longer current is stale and must not be shown. Same for the tree.
let filesOpenSeq = 0;
let filesTreeSeq = 0;

// ------------------------------------------------------------------- layout

const CODE_LAYOUT_KEY = 'trustant.code';
const CODE_FILES_MIN = 120;
const CODE_EDITOR_MIN = 160;
let codeLayout = null; // {files: shown?, split: share of the width}
let codeTabShown = false;

function loadCodeLayout() {
    let saved = null;
    try { saved = JSON.parse(localStorage.getItem(CODE_LAYOUT_KEY)); } catch (e) { /* storage off, or not JSON */ }
    const split = Number(saved && saved.split);
    return { files: !saved || saved.files !== false, split: split > 0 && split < 1 ? split : 1 / 3 };
}

function applyCodeLayout() {
    const { files, split } = codeLayout;
    document.getElementById('codeFiles').classList.toggle('hidden', !files);
    document.getElementById('codeDivider').classList.toggle('hidden', !files);
    document.getElementById('codeFiles').style.flex = `${split} 1 0px`;
    document.getElementById('codeEditor').style.flex = `${files ? 1 - split : 1} 1 0px`; // alone, a weight below 1 would not fill the tab
    const btn = document.getElementById('codeFilesBtn');
    btn.classList.toggle('is-active', files);
    btn.title = files ? 'Close files' : 'Open files';
    btn.setAttribute('aria-label', btn.title);
    btn.setAttribute('aria-pressed', String(files));
}

function saveCodeLayout() {
    try { localStorage.setItem(CODE_LAYOUT_KEY, JSON.stringify(codeLayout)); } catch (e) { /* storage off */ }
}

function toggleCodeFiles() {
    codeLayout.files = !codeLayout.files;
    applyCodeLayout();
    saveCodeLayout();
    if (codeLayout.files) loadFileTree();
}

// Pointer capture keeps the drag alive over the App preview's iframe.
function startCodeDrag(event) {
    event.preventDefault();
    const divider = document.getElementById('codeDivider');
    const left = document.getElementById('codeFiles').getBoundingClientRect();
    const total = left.width + document.getElementById('codeEditor').getBoundingClientRect().width;
    divider.setPointerCapture(event.pointerId);
    divider.classList.add('is-dragging');
    divider.onpointermove = (e) => {
        const px = Math.max(CODE_FILES_MIN, Math.min(e.clientX - left.left, total - CODE_EDITOR_MIN));
        codeLayout.split = Math.min(.9, Math.max(.1, px / total));
        applyCodeLayout();
    };
    divider.onlostpointercapture = () => {
        divider.onpointermove = divider.onlostpointercapture = null;
        divider.classList.remove('is-dragging');
        saveCodeLayout();
    };
}

// Called by app.html whenever the active Chat tab may have changed.
function showCodeTab(shown) {
    if (!codeLayout) {
        codeLayout = loadCodeLayout();
        applyCodeLayout();
        applyCodeTheme(savedCodeTheme());
        document.getElementById('filesAppName').textContent = appName;
        new ResizeObserver(drawCode).observe(document.getElementById('codeText'));
    }
    const opening = shown && !codeTabShown;
    codeTabShown = shown;
    if (opening) refreshCodeTab();
}

// The assistant, a revert and the terminal change the same files: read again
// the tree and, unless it has unsaved changes, the open file.
function refreshCodeTab() {
    if (!codeTabShown) return;
    loadFileTree();
    reloadOpenFile();
}

// --------------------------------------------------------------------- tree

async function loadFileTree() {
    const seq = ++filesTreeSeq;
    // Hiding the body can lose its scroll position: put it back afterwards.
    const body = document.getElementById('filesBody');
    const top = body.scrollTop;
    document.getElementById('filesLoading').classList.remove('hidden');
    body.classList.add('hidden');
    document.getElementById('filesError').classList.add('hidden');

    try {
        // no-store: the tree must match the disk now, like `ls` (issue #22).
        const resp = await fetch(`/api/files/${encodeURIComponent(appName)}`, { cache: 'no-store' });
        if (!resp.ok) throw new Error(await resp.text());
        const data = await resp.json();
        if (seq !== filesTreeSeq) return;

        filesEntries = data.files || [];
        document.getElementById('filesTruncated').classList.toggle('hidden', !data.truncated);

        // Forget state about paths that no longer exist.
        const present = new Set(filesEntries.map(e => e.path));
        for (const p of [...filesCollapsed]) {
            if (!present.has(p)) filesCollapsed.delete(p);
        }
        renderFileTree();

        document.getElementById('filesLoading').classList.add('hidden');
        body.classList.remove('hidden');
        body.scrollTop = top;
    } catch (error) {
        if (seq !== filesTreeSeq) return;
        document.getElementById('filesLoading').classList.add('hidden');
        document.getElementById('filesError').textContent = error.message;
        document.getElementById('filesError').classList.remove('hidden');
    }
}

// Build the tree from the flat list.
function renderFileTree() {
    const tree = document.getElementById('filesTree');
    tree.textContent = '';

    for (const entry of filesEntries) {
        const parts = entry.path.split('/');
        const depth = parts.length - 1;

        // Hide anything inside a collapsed ancestor.
        let hidden = false;
        for (let i = 1; i <= depth; i++) {
            if (filesCollapsed.has(parts.slice(0, i).join('/'))) { hidden = true; break; }
        }
        if (hidden) continue;

        const row = document.createElement('div');
        row.className = 'nu-tree-item cursor-pointer';
        row.style.paddingLeft = (depth * 12 + 8) + 'px';
        // Arrows for folders, a circle for files: they have nothing to expand.
        const marker = !entry.dir ? '○ ' : filesCollapsed.has(entry.path) ? '▸ ' : '▾ ';
        const label = document.createElement('span');
        label.className = 'truncate';
        label.textContent = marker + parts[parts.length - 1];
        row.appendChild(label);
        row.title = entry.path;

        if (entry.dir) {
            row.onclick = () => {
                if (filesCollapsed.has(entry.path)) filesCollapsed.delete(entry.path);
                else filesCollapsed.add(entry.path);
                renderFileTree();
            };
            if (entry.deletable) {
                row.appendChild(treeButton('New file in', entry.path, FILES_PLUS_ICON, () => showNewFileModal(entry.path + '/')));
            }
        } else {
            row.dataset.path = entry.path;
            row.classList.toggle('nu-tree-item-active', entry.path === filesSelected);
            row.onclick = () => openFile(entry.path);
        }
        if (entry.deletable) row.appendChild(treeButton('Delete', entry.path, FILES_TRASH_ICON, () => deleteEntry(entry)));
        tree.appendChild(row);
    }
}

const FILES_TRASH_ICON = '<svg class="w-3.5 h-3.5" fill="none" stroke="currentColor" stroke-width="2" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" d="M19 7l-.867 12.142A2 2 0 0116.138 21H7.862a2 2 0 01-1.995-1.858L5 7m5 4v6m4-6v6m1-10V4a1 1 0 00-1-1h-4a1 1 0 00-1 1v3M4 7h16"/></svg>';

const FILES_PLUS_ICON = '<svg class="w-3.5 h-3.5" fill="none" stroke="currentColor" stroke-width="2" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" d="M12 4v16m8-8H4"/></svg>';

function treeButton(label, path, icon, action) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'nu-tree-action' + (label === 'Delete' ? ' nu-tree-delete' : '');
    btn.title = label === 'Delete' ? label : 'New file here';
    btn.setAttribute('aria-label', `${label} ${path}`);
    btn.innerHTML = icon; // constant markup, never file data
    btn.onclick = (event) => {
        event.stopPropagation(); // the row would open the file or fold the folder
        action();
    };
    return btn;
}

function fileURL(path) {
    return `/api/files/${encodeURIComponent(appName)}?path=${encodeURIComponent(path)}`;
}

// The message of a failed request: {"error": ...}, or plain text.
async function fileError(resp) {
    const text = await resp.text();
    try { return JSON.parse(text).error || text; } catch (e) { return text; }
}

async function deleteEntry(entry) {
    const { path } = entry;
    const what = entry.dir ? `the folder ${path} and everything in it` : path;
    if (!confirm(`Delete ${what}? Changes that were never committed cannot be recovered.`)) return;
    const errorEl = document.getElementById('filesError');
    let failure = '';
    try {
        // dir=true says the question was about a folder. The server refuses when
        // the path is no longer what was listed: the user did not agree to that.
        const resp = await fetch(fileURL(path) + (entry.dir ? '&dir=true' : ''), { method: 'DELETE' });
        if (!resp.ok) failure = await fileError(resp);
    } catch (error) {
        failure = error.message;
    }
    if (!failure && (filesSelected === path || filesSelected.startsWith(path + '/'))) {
        clearEditor(`${filesSelected} was deleted.`);
    }
    await loadFileTree(); // also after a failure: the file may be gone already
    if (failure) {
        errorEl.textContent = `Could not delete ${path}: ${failure}`;
        errorEl.classList.remove('hidden');
    }
    refreshGitStatus();
}

// ----------------------------------------------------------------- new file

function showNewFileModal(folder = '') {
    const input = document.getElementById('newFileName');
    document.getElementById('newFileError').textContent = '';
    showCodeModal('newFileModal');
    input.value = folder;
    input.focus();
    input.setSelectionRange(folder.length, folder.length);
}

async function createNewFile() {
    const path = document.getElementById('newFileName').value.trim();
    const errorEl = document.getElementById('newFileError');
    const btn = document.getElementById('newFileCreateBtn');
    if (!path || path.endsWith('/')) {
        errorEl.textContent = 'Type the name of the file, for example index.html';
        return;
    }
    btn.disabled = true;
    errorEl.textContent = '';
    let created;
    try {
        const resp = await fetch(fileURL(path), { method: 'POST' });
        if (!resp.ok) throw new Error(await fileError(resp));
        created = (await resp.json()).path;
    } catch (error) {
        errorEl.textContent = error.message;
        return;
    } finally {
        btn.disabled = false;
    }
    hideCodeModal('newFileModal');
    refreshGitStatus();
    // Unfold its folders, so the new row is visible.
    const parts = created.split('/');
    for (let i = 1; i < parts.length; i++) filesCollapsed.delete(parts.slice(0, i).join('/'));
    await loadFileTree();
    await openFile(created);
    // Most dotfiles are not listed (spec/11-files.md): say where it went.
    if (filesCurrent && filesCurrent.path === created && !filesEntries.some((e) => e.path === created)) {
        showFileMessage('Created. Files like this one are hidden from the list.');
    }
}

// ------------------------------------------------------------------- editor

function showFileMessage(text) {
    const el = document.getElementById('codeMessage');
    el.textContent = text;
    el.classList.toggle('hidden', !text);
}

function fileDirty() {
    return filesCurrent !== null
        && document.getElementById('codeText').value !== filesCurrent.saved;
}

function updateFileSaveBtn() {
    document.getElementById('codeDirty').classList.toggle('hidden', !fileDirty());
    document.getElementById('codeSaveBtn').disabled = filesSaving || !fileDirty();
}

function selectFile(path) {
    filesSelected = path;
    document.getElementById('codePath').textContent = path;
    document.getElementById('codePath').title = path;
    for (const row of document.querySelectorAll('#filesTree [data-path]')) {
        row.classList.toggle('nu-tree-item-active', row.dataset.path === path);
    }
}

// Sets the editor's text and its colours.
function setEditorText(text) {
    document.getElementById('codeText').value = text;
    highlightCode();
}

// Leaves the editor empty, with a message in place of the file.
function clearEditor(message) {
    filesOpenSeq++;
    filesCurrent = null;
    selectFile('');
    setEditorText('');
    document.getElementById('codeText').readOnly = true;
    document.getElementById('codeCopyBtn').classList.add('hidden');
    document.getElementById('codeSaveBtn').classList.add('hidden');
    updateFileSaveBtn();
    showFileMessage(message);
}

// Open a file in the editor, always read afresh from the disk.
async function openFile(path) {
    const editor = document.getElementById('codeText');
    if (fileDirty()) {
        if (filesCurrent.path === path) { editor.focus(); return; }
        if (!confirm(`${filesCurrent.path} has unsaved changes. Discard them and open ${path}?`)) return;
    }
    clearEditor('Loading...');
    selectFile(path);
    const seq = filesOpenSeq;

    try {
        const resp = await fetch(fileURL(path), { cache: 'no-store' });
        if (!resp.ok) throw new Error(await resp.text());
        const data = await resp.json();
        if (seq !== filesOpenSeq) return;

        if (data.binary) {
            showFileMessage('Binary file — not shown.');
            return;
        }
        showFileContent(path, data);
        editor.scrollTop = 0;
        editor.scrollLeft = 0;
        editor.setSelectionRange(0, 0);
        if (data.editable) editor.focus();
    } catch (error) {
        if (seq !== filesOpenSeq) return;
        showFileMessage(error.message);
    }
}

// Content is always inserted as text, never as HTML: the value of the textarea,
// and text nodes in the coloured layer. These files are written by the
// assistant, and this page shares an origin with the config and publish APIs,
// so rendering them as markup would be an XSS vector. Markdown is shown as its
// source.
function showFileContent(path, data) {
    const editor = document.getElementById('codeText');
    const content = data.content || '';
    selectFile(path);
    setEditorText(content);
    // A textarea turns CRLF into LF: remember it, and compare with what the
    // editor holds rather than with the raw content.
    filesCurrent = { path, hash: data.hash, eol: content.includes('\r\n') ? '\r\n' : '\n', saved: editor.value };
    editor.readOnly = !data.editable;
    document.getElementById('codeCopyBtn').classList.remove('hidden');
    document.getElementById('codeSaveBtn').classList.toggle('hidden', !data.editable);
    updateFileSaveBtn();
    showFileMessage(data.editable ? '' : 'Read-only: this file is managed by Trustant, or is not UTF-8 text.');
}

// Shows the version on disk of the open file, keeping the caret and the scroll.
// A file with unsaved changes is left alone: saving it detects the conflict.
async function reloadOpenFile() {
    const file = filesCurrent;
    if (!file || filesSaving || fileDirty()) return;
    const seq = filesOpenSeq;
    let resp, data;
    try {
        resp = await fetch(fileURL(file.path), { cache: 'no-store' });
        if (resp.ok) data = await resp.json();
    } catch (error) {
        return; // the text shown stays, and saving it checks the disk anyway
    }
    if (seq !== filesOpenSeq || filesSaving || fileDirty()) return;
    if (resp.status === 404) { clearEditor(`${file.path} no longer exists.`); return; }
    if (!data || (!data.binary && data.hash === file.hash)) return;
    if (data.binary) { openFile(file.path); return; }
    const editor = document.getElementById('codeText');
    const { scrollTop, scrollLeft, selectionStart, selectionEnd } = editor;
    showFileContent(file.path, data);
    editor.setSelectionRange(selectionStart, selectionEnd);
    editor.scrollTop = scrollTop;
    editor.scrollLeft = scrollLeft;
}

async function saveFileContent() {
    if (filesSaving || !fileDirty()) return;
    const seq = filesOpenSeq;
    const file = filesCurrent;
    const editor = document.getElementById('codeText');
    const text = editor.value;
    const put = () => fetch(fileURL(file.path), {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ content: text.replace(/\n/g, file.eol), hash: file.hash })
    });

    filesSaving = true;
    updateFileSaveBtn();
    showFileMessage('Saving...');
    try {
        let resp = await put();
        // Changed on disk meanwhile, usually by the assistant. Never overwrite
        // it silently; the new hash makes the second save just as safe.
        while (resp.status === 409) {
            const conflict = await resp.json();
            if (seq !== filesOpenSeq) return;
            if (!confirm(`${file.path} changed on disk since you opened it. Overwrite it with your version?`)) {
                showFileMessage('Not saved: the file changed on disk. Copy your version, then reopen the file to see the new one.');
                return;
            }
            file.hash = conflict.hash;
            resp = await put();
        }
        if (!resp.ok) throw new Error(await fileError(resp));
        const data = await resp.json();
        refreshGitStatus();
        if (seq !== filesOpenSeq) return;

        file.hash = data.hash;
        file.saved = text;
        showFileMessage('Saved.');
        // AGENTS.md and .gitignore come back with their managed block restored.
        // Text typed during the save is kept.
        if (data.content.replace(/\r\n/g, '\n') !== text && editor.value === text) {
            setEditorText(data.content);
            file.saved = editor.value;
            showFileMessage('Saved. The part managed by Trustant was restored; your own text is kept.');
        }
    } catch (error) {
        if (seq === filesOpenSeq) showFileMessage(`Not saved: ${error.message}`);
    } finally {
        filesSaving = false;
        updateFileSaveBtn();
    }
}

// What Tab inserts: the indentation the file already uses. Makefiles and Go
// take a real tab whatever they hold; with nothing to go by, two spaces, or four
// in Python.
function indentUnit(text, path) {
    const name = path.split('/').pop().toLowerCase();
    if (/^(gnu)?makefile$|\.(mk|go)$/.test(name)) return '\t';
    let tabs = 0;
    let previous = 0;
    const steps = {}; // how often a line is indented by n spaces more than the one above
    for (const line of text.split('\n')) {
        if (!line.trim()) continue;
        if (line[0] === '\t') { tabs++; continue; }
        const spaces = line.length - line.trimStart().length;
        const step = spaces - previous;
        if (step === 2 || step === 4 || step === 8) steps[step] = (steps[step] || 0) + 1;
        previous = spaces;
    }
    const [best] = Object.entries(steps).sort((a, b) => b[1] - a[1]);
    if (tabs > Object.values(steps).reduce((sum, n) => sum + n, 0)) return '\t';
    return ' '.repeat(best ? Number(best[0]) : name.endsWith('.py') ? 4 : 2);
}

function fileEditorKey(event) {
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 's') {
        event.preventDefault(); // the browser's own Save page
        saveFileContent();
    } else if (event.key === 'Tab' && !event.shiftKey && !event.target.readOnly) {
        // Indent; Shift+Tab still moves the focus out. insertText keeps undo.
        event.preventDefault();
        document.execCommand('insertText', false, indentUnit(event.target.value, filesSelected));
    }
}

window.addEventListener('beforeunload', (event) => {
    if (fileDirty()) event.preventDefault();
});

// Copies what the editor shows, unsaved changes included.
async function copyFileContent() {
    const ok = await copyTextToClipboard(document.getElementById('codeText').value);
    const btn = document.getElementById('codeCopyBtn');
    btn.textContent = ok ? 'Copied' : 'Copy failed';
    setTimeout(() => { btn.textContent = 'Copy'; }, 1200);
}

function codeEdited() {
    updateFileSaveBtn();
    highlightCode();
}

// The textarea's own text is transparent: what is seen is #codeColors under it,
// drawn with the same font metrics. Only the visible lines are in the DOM, so
// a large file scrolls and types like a small one.
const CODE_LINE = 18; // px; the line-height and padding of .code-text
const CODE_PAD = 8;
const CODE_LONG_LINE = 5000; // characters; longer (minified) lines stay plain
let codeLines = [[]];

function highlightCode() {
    codeLines = CodeHighlight.lines(document.getElementById('codeText').value, filesSelected);
    document.getElementById('codeBody').style.setProperty('--code-digits', String(codeLines.length).length);
    drawCode();
}

function drawCode() {
    const editor = document.getElementById('codeText');
    const colors = document.getElementById('codeColors');
    const gutter = document.getElementById('codeGutter');
    const first = Math.max(0, Math.floor(editor.scrollTop / CODE_LINE) - 5);
    const last = Math.min(codeLines.length, first + Math.ceil(editor.clientHeight / CODE_LINE) + 10);
    const rows = [];
    const numbers = [];
    for (let i = first; i < last; i++) {
        const row = document.createElement('div');
        let tokens = codeLines[i];
        const text = tokens.map((t) => t[1]).join('');
        if (text.length > CODE_LONG_LINE) tokens = [['', text]];
        for (const [kind, part] of tokens) {
            const span = document.createElement('span');
            if (kind) span.className = 'ct-' + kind;
            span.textContent = part;
            row.appendChild(span);
        }
        rows.push(row);
        const number = document.createElement('div');
        number.textContent = filesCurrent ? String(i + 1) : '';
        numbers.push(number);
    }
    colors.replaceChildren(...rows);
    gutter.replaceChildren(...numbers);
    const y = CODE_PAD + first * CODE_LINE - editor.scrollTop;
    colors.style.transform = `translate(${-editor.scrollLeft}px, ${y}px)`;
    gutter.style.transform = `translateY(${y}px)`;
}

// ------------------------------------------------------------------- themes

// The colours are the [data-code-theme] blocks of trustant-ui.css. They belong
// to the Code tab alone: the workbench's light/dark button does not touch them.
const CODE_THEMES = [
    { id: 'basic-light', label: 'Basic Light' },
    { id: 'basic-dark', label: 'Basic Dark' },
    { id: 'usualalteration', label: 'Usualalteration' },
    { id: 'hack-the-box', label: 'Hack The Box' },
    { id: 'monokai-dark', label: 'Monokai Dark' },
    { id: 'quiet-light', label: 'Quiet Light' },
    { id: 'solarized-light', label: 'Solarized Light' }
];
const CODE_THEME_KEY = 'trustant-code-theme';
let codeThemePicked = '';

function savedCodeTheme() {
    let id = null;
    try { id = localStorage.getItem(CODE_THEME_KEY); } catch (e) { /* storage off */ }
    return CODE_THEMES.some((t) => t.id === id) ? id : CODE_THEMES[0].id;
}

function applyCodeTheme(id) {
    document.getElementById('codeView').dataset.codeTheme = id;
}

function showCodeThemeModal() {
    pickCodeTheme(document.getElementById('codeView').dataset.codeTheme);
    showCodeModal('codeThemeModal');
}

// Picking only marks the choice: it takes effect with Save.
function pickCodeTheme(id) {
    codeThemePicked = id;
    const list = document.getElementById('codeThemeList');
    list.replaceChildren(...CODE_THEMES.map((theme) => {
        const card = document.createElement('button');
        card.type = 'button';
        card.className = 'code-theme-card' + (theme.id === id ? ' is-picked' : '');
        card.dataset.codeTheme = theme.id;
        card.setAttribute('role', 'radio');
        card.setAttribute('aria-checked', String(theme.id === id));
        const name = document.createElement('span');
        name.className = 'code-theme-name';
        name.textContent = theme.label;
        const sample = document.createElement('span');
        sample.className = 'code-theme-sample';
        for (const [kind, text] of CodeHighlight.lines('const hi = greet("you", 42); // hello', 'a.js')[0]) {
            const span = document.createElement('span');
            if (kind) span.className = 'ct-' + kind;
            span.textContent = text;
            sample.appendChild(span);
        }
        card.appendChild(name);
        card.appendChild(sample);
        card.onclick = () => {
            pickCodeTheme(theme.id);
            // The cards were redrawn: keep the keyboard focus where it was.
            list.children[CODE_THEMES.indexOf(theme)].focus();
        };
        return card;
    }));
}

function saveCodeTheme() {
    applyCodeTheme(codeThemePicked);
    try { localStorage.setItem(CODE_THEME_KEY, codeThemePicked); } catch (e) { /* storage off */ }
    hideCodeModal('codeThemeModal');
}

// ------------------------------------------------------------------ windows

function showCodeModal(id) {
    document.getElementById(id).classList.remove('hidden');
    document.getElementById(id).classList.add('flex');
}

function hideCodeModal(id) {
    document.getElementById(id).classList.add('hidden');
    document.getElementById(id).classList.remove('flex');
}
