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

// Files side panel (read-only viewer, spec/11-files.md). It opens
// beside the left rail and closes only through its X or the Files
// icon: it is a panel, not a menu.
//
// Loaded by app.html as a plain script: these are globals, called from its
// onclick attributes. It uses appName and copyTextToClipboard from that page.
let filesCurrentContent = '';
let filesCollapsed = new Set();
let filesEntries = [];
let filesCurrentPath = '';
// Bumped whenever the content pane changes hands; a response whose
// number is no longer current is stale and must not be shown.
let filesOpenSeq = 0;

function openFilesPanel() {
    const panel = document.getElementById('filesPanel');
    document.getElementById('filesAppName').textContent = appName;
    panel.classList.remove('hidden');
    panel.classList.add('flex');
    const btn = document.getElementById('filesBtn');
    btn.classList.add('is-active');
    btn.setAttribute('aria-pressed', 'true');
    resetFileContentPane();
    loadFileTree();
}

function closeFilesPanel() {
    const panel = document.getElementById('filesPanel');
    panel.classList.add('hidden');
    panel.classList.remove('flex');
    const btn = document.getElementById('filesBtn');
    btn.classList.remove('is-active');
    btn.setAttribute('aria-pressed', 'false');
    filesCurrentContent = '';
}

function toggleFilesPanel() {
    if (document.getElementById('filesPanel').classList.contains('hidden')) openFilesPanel();
    else closeFilesPanel();
}

function resetFileContentPane() {
    document.getElementById('filesContent').textContent = '';
    document.getElementById('filesCurrentPath').textContent = 'Select a file';
    document.getElementById('filesCopyBtn').classList.add('hidden');
    filesCurrentContent = '';
    filesCurrentPath = '';
    filesOpenSeq++;
}

async function loadFileTree() {
    // With a file open, keep the body visible: hiding it would lose the
    // scroll position of the content pane.
    if (!filesCurrentPath) {
        document.getElementById('filesLoading').classList.remove('hidden');
        document.getElementById('filesBody').classList.add('hidden');
    }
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

        // Re-sync the open file: reload it if it still exists, clear it if
        // it was moved or deleted.
        if (filesCurrentPath) {
            if (present.has(filesCurrentPath)) openFile(filesCurrentPath, { refresh: true });
            else resetFileContentPane();
        }

        document.getElementById('filesLoading').classList.add('hidden');
        document.getElementById('filesBody').classList.remove('hidden');
    } catch (error) {
        document.getElementById('filesLoading').classList.add('hidden');
        document.getElementById('filesBody').classList.add('hidden');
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
        row.className = 'nu-tree-item cursor-pointer truncate';
        row.style.paddingLeft = (depth * 12 + 8) + 'px';
        // Arrows for folders, a circle for files: they have nothing to expand.
        const marker = !entry.dir ? '○ ' : filesCollapsed.has(entry.path) ? '▸ ' : '▾ ';
        row.textContent = marker + parts[parts.length - 1];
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
        }
        tree.appendChild(row);
    }
}

// With refresh, the current content stays on screen, at the same scroll
// position, until the new content arrives.
async function openFile(path, { refresh = false } = {}) {
    const seq = ++filesOpenSeq;
    const copyBtn = document.getElementById('filesCopyBtn');
    const pathEl = document.getElementById('filesCurrentPath');
    const contentEl = document.getElementById('filesContent');
    pathEl.textContent = path;
    filesCurrentPath = path;
    const showMessage = (text) => {
        contentEl.textContent = text;
        copyBtn.classList.add('hidden');
        filesCurrentContent = '';
    };
    if (!refresh) showMessage('Loading...');

    // Highlight the selected row.
    for (const row of document.querySelectorAll('#filesTree [data-path]')) {
        row.classList.toggle('nu-tree-item-active', row.dataset.path === path);
    }

    try {
        const resp = await fetch(`/api/files/${encodeURIComponent(appName)}?path=${encodeURIComponent(path)}`, { cache: 'no-store' });
        if (!resp.ok) throw new Error(await resp.text());
        const data = await resp.json();
        if (seq !== filesOpenSeq) return;

        if (data.binary) {
            showMessage('Binary file — not shown.');
            return;
        }

        // Content is always inserted as text, never as HTML. These files
        // are written by the assistant, and this page shares an origin
        // with the config and publish APIs, so rendering them as markup
        // would be an XSS vector. Markdown is shown as its source.
        filesCurrentContent = data.content || '';
        const top = refresh ? contentEl.scrollTop : 0;
        contentEl.textContent = filesCurrentContent;
        contentEl.scrollTop = top;
        copyBtn.classList.remove('hidden');
    } catch (error) {
        if (seq !== filesOpenSeq) return;
        showMessage(error.message);
    }
}

async function copyFileContent() {
    if (!await copyTextToClipboard(filesCurrentContent)) {
        document.getElementById('filesError').textContent =
            'Could not copy to the clipboard.';
        document.getElementById('filesError').classList.remove('hidden');
        return;
    }
    const btn = document.getElementById('filesCopyBtn');
    const original = btn.textContent;
    btn.textContent = 'Copied';
    setTimeout(() => { btn.textContent = original; }, 1200);
}
