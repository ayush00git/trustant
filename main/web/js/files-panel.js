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

// Files side panel (spec/11-files.md). It opens beside the left rail and closes
// only through its X or the Files icon: it is a panel, not a menu. Clicking a
// file opens it in the file window (#fileWindow), where it can be edited; the
// trash icon of a row deletes the file.
//
// Loaded by app.html as a plain script: these are globals, called from its
// inline handlers. It uses appName, copyTextToClipboard and refreshGitStatus
// from that page.

// The file in the window: {path, hash, eol, saved}, or null when none is loaded.
// hash is the version on disk, saved the editor's text as last read or saved.
let filesCurrent = null;
let filesSaving = false;
let filesCollapsed = new Set();
let filesEntries = [];
// Bumped whenever the file window opens or closes; a response whose number is
// no longer current is stale and must not be shown.
let filesOpenSeq = 0;

function openFilesPanel() {
    const panel = document.getElementById('filesPanel');
    document.getElementById('filesAppName').textContent = appName;
    panel.classList.remove('hidden');
    panel.classList.add('flex');
    const btn = document.getElementById('filesBtn');
    btn.classList.add('is-active');
    btn.setAttribute('aria-pressed', 'true');
    loadFileTree();
}

function closeFilesPanel() {
    const panel = document.getElementById('filesPanel');
    panel.classList.add('hidden');
    panel.classList.remove('flex');
    const btn = document.getElementById('filesBtn');
    btn.classList.remove('is-active');
    btn.setAttribute('aria-pressed', 'false');
}

function toggleFilesPanel() {
    if (document.getElementById('filesPanel').classList.contains('hidden')) openFilesPanel();
    else closeFilesPanel();
}

async function loadFileTree() {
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
        document.getElementById('filesLoading').classList.add('hidden');
        document.getElementById('filesError').textContent = error.message;
        document.getElementById('filesError').classList.remove('hidden');
    }
}

// Build the tree from the flat list. Directories below the root start
// collapsed so a deep project stays readable.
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
        } else {
            row.dataset.path = entry.path;
            row.onclick = () => openFile(entry.path);
            if (entry.deletable) row.appendChild(fileDeleteButton(entry.path));
        }
        tree.appendChild(row);
    }
}

const FILES_TRASH_ICON = '<svg class="w-3.5 h-3.5" fill="none" stroke="currentColor" stroke-width="2" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" d="M19 7l-.867 12.142A2 2 0 0116.138 21H7.862a2 2 0 01-1.995-1.858L5 7m5 4v6m4-6v6m1-10V4a1 1 0 00-1-1h-4a1 1 0 00-1 1v3M4 7h16"/></svg>';

function fileDeleteButton(path) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'nu-tree-delete';
    btn.title = 'Delete';
    btn.setAttribute('aria-label', `Delete ${path}`);
    btn.innerHTML = FILES_TRASH_ICON; // constant markup, never file data
    btn.onclick = (event) => {
        event.stopPropagation(); // the row would open the file
        deleteFile(path);
    };
    return btn;
}

function fileURL(path) {
    return `/api/files/${encodeURIComponent(appName)}?path=${encodeURIComponent(path)}`;
}

// The message of a failed save or delete: {"error": ...}, or plain text.
async function fileError(resp) {
    const text = await resp.text();
    try { return JSON.parse(text).error || text; } catch (e) { return text; }
}

async function deleteFile(path) {
    if (!confirm(`Delete ${path}? Changes that were never committed cannot be recovered.`)) return;
    const errorEl = document.getElementById('filesError');
    let failure = '';
    try {
        const resp = await fetch(fileURL(path), { method: 'DELETE' });
        if (!resp.ok) failure = await fileError(resp);
    } catch (error) {
        failure = error.message;
    }
    await loadFileTree(); // also after a failure: the file may be gone already
    if (failure) {
        errorEl.textContent = `Could not delete ${path}: ${failure}`;
        errorEl.classList.remove('hidden');
    }
    refreshGitStatus();
}

function showFileMessage(text) {
    const el = document.getElementById('fileWindowMessage');
    el.textContent = text;
    el.classList.toggle('hidden', !text);
}

function fileDirty() {
    return filesCurrent !== null
        && document.getElementById('fileWindowContent').value !== filesCurrent.saved;
}

function updateFileSaveBtn() {
    document.getElementById('fileWindowSaveBtn').disabled = filesSaving || !fileDirty();
}

// Open the file window on a file, always read afresh from the disk.
async function openFile(path) {
    const seq = ++filesOpenSeq;
    const win = document.getElementById('fileWindow');
    const copyBtn = document.getElementById('fileWindowCopyBtn');
    const saveBtn = document.getElementById('fileWindowSaveBtn');
    const editor = document.getElementById('fileWindowContent');
    document.getElementById('fileWindowPath').textContent = path;
    copyBtn.classList.add('hidden');
    saveBtn.classList.add('hidden');
    filesCurrent = null;
    editor.value = '';
    editor.readOnly = true;
    showFileMessage('Loading...');
    win.classList.remove('hidden');
    win.classList.add('flex');

    // Highlight the selected row.
    for (const row of document.querySelectorAll('#filesTree [data-path]')) {
        row.classList.toggle('nu-tree-item-active', row.dataset.path === path);
    }

    try {
        const resp = await fetch(fileURL(path), { cache: 'no-store' });
        if (!resp.ok) throw new Error(await resp.text());
        const data = await resp.json();
        if (seq !== filesOpenSeq) return;

        if (data.binary) {
            showFileMessage('Binary file — not shown.');
            return;
        }

        // Content is always inserted as text, never as HTML. These files
        // are written by the assistant, and this page shares an origin
        // with the config and publish APIs, so rendering them as markup
        // would be an XSS vector. Markdown is shown as its source.
        const content = data.content || '';
        editor.value = content;
        editor.scrollTop = 0;
        // A textarea turns CRLF into LF: remember it, and compare with what the
        // editor holds rather than with the raw content.
        filesCurrent = { path, hash: data.hash, eol: content.includes('\r\n') ? '\r\n' : '\n', saved: editor.value };
        copyBtn.classList.remove('hidden');
        if (data.editable) {
            editor.readOnly = false;
            saveBtn.classList.remove('hidden');
            updateFileSaveBtn();
            showFileMessage('');
            editor.focus();
            editor.setSelectionRange(0, 0);
        } else {
            showFileMessage('Read-only: this file is managed by Trustant, or is not UTF-8 text.');
        }
    } catch (error) {
        if (seq !== filesOpenSeq) return;
        showFileMessage(error.message);
    }
}

async function saveFileContent() {
    if (filesSaving || !fileDirty()) return;
    const seq = filesOpenSeq;
    const file = filesCurrent;
    const editor = document.getElementById('fileWindowContent');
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
            editor.value = data.content;
            file.saved = editor.value;
            showFileMessage('Saved. The part managed by Trustant was kept as it was.');
        }
    } catch (error) {
        if (seq === filesOpenSeq) showFileMessage(`Not saved: ${error.message}`);
    } finally {
        filesSaving = false;
        updateFileSaveBtn();
    }
}

function fileEditorKey(event) {
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 's') {
        event.preventDefault(); // the browser's own Save page
        saveFileContent();
    } else if (event.key === 'Tab' && !event.shiftKey && !event.target.readOnly) {
        // Indent; Shift+Tab still moves the focus out. insertText keeps undo.
        event.preventDefault();
        document.execCommand('insertText', false, '  ');
    }
}

// Also called by the page on every Escape, when the window may not be open.
function closeFileWindow() {
    const win = document.getElementById('fileWindow');
    if (win.classList.contains('hidden')) return;
    if (fileDirty() && !confirm('You have unsaved changes. Are you sure you want to close?')) return;
    win.classList.add('hidden');
    win.classList.remove('flex');
    filesCurrent = null;
    document.getElementById('fileWindowContent').value = '';
    showFileMessage('');
    filesOpenSeq++;
}

window.addEventListener('beforeunload', (event) => {
    if (fileDirty()) event.preventDefault();
});

// Copies what the editor shows, unsaved changes included.
async function copyFileContent() {
    const ok = await copyTextToClipboard(document.getElementById('fileWindowContent').value);
    const btn = document.getElementById('fileWindowCopyBtn');
    btn.textContent = ok ? 'Copied' : 'Copy failed';
    setTimeout(() => { btn.textContent = 'Copy'; }, 1200);
}
