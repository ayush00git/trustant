// Copyright 2025-2026 Nuvolaris Inc
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published
// by the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

// Hermes install on demand (spec/331-hermes.md): one modal that shows the
// steps of /api/hermes/install with a progress bar each, and lets the user
// retry the failed step, repeat the whole install and restart the services.
// Opened by app.html when the chat selects Hermes before it is installed, and
// by the Hermes card of configure.html.
(function (root) {
    'use strict';

    // What a step's bar shows: pure, so tests/hermes.test.mjs can check it.
    function stepBar(step) {
        switch (step && step.state) {
            case 'done': return { width: 100, kind: 'done' };
            case 'running': return { width: 100, kind: 'running' };
            case 'error': return { width: 100, kind: 'error' };
            default: return { width: 0, kind: 'pending' };
        }
    }

    // Which actions the modal offers for a status from /api/hermes/status.
    function actionsFor(status) {
        const job = (status && status.job) || {};
        if (job.running) return [];
        const failed = (job.steps || []).find((s) => s.state === 'error');
        const actions = [];
        if (failed) actions.push({ id: 'retry', label: 'Retry this step', from: failed.id });
        if (status && status.installed) {
            actions.push({ id: 'restart', label: 'Restart services' });
            actions.push({ id: 'install', label: 'Repeat install' });
        } else {
            actions.push({ id: 'install', label: failed ? 'Start over' : 'Install Hermes' });
        }
        return actions;
    }

    // The install is over and usable: tell whoever asked for it.
    function isReady(status) {
        const job = (status && status.job) || {};
        return !!(status && status.installed && !job.running && !job.error && status.gateway);
    }

    const api = { stepBar, actionsFor, isReady };

    if (typeof document !== 'undefined') {
        const COLORS = { done: '#16a34a', running: 'var(--nu-accent, #f97316)', error: '#dc2626', pending: 'transparent' };
        let modal = null, timer = null, onInstalled = null, reported = false, busy = false;

        function el(tag, className, text) {
            const node = document.createElement(tag);
            if (className) node.className = className;
            if (text != null) node.textContent = text;
            return node;
        }

        function build() {
            const style = el('style');
            style.textContent = '@keyframes hermes-run{0%{opacity:.35}50%{opacity:1}100%{opacity:.35}}' +
                '.hermes-bar{height:6px;border-radius:3px;background:var(--nu-rule,#e5e7eb);overflow:hidden}' +
                '.hermes-bar>div{height:100%;transition:width .3s}' +
                '.hermes-bar>div.running{animation:hermes-run 1.2s ease-in-out infinite}';
            document.head.appendChild(style);

            modal = el('div', 'fixed inset-0 nu-modal-scrim hidden items-center justify-center z-50');
            const box = el('div', 'nu-modal p-6 w-full max-w-xl mx-4 max-h-[90vh] overflow-y-auto');
            box.appendChild(el('h3', 'text-lg font-medium mb-1', 'Hermes'));
            box.appendChild(el('p', 'text-sm text-[color:var(--nu-muted)] mb-4',
                'Hermes is installed on demand: about 2 GB are downloaded to your workspace, which takes a few minutes and needs internet access. It is installed once and its services keep running afterwards.'));
            const overall = el('div', 'hermes-bar mb-1');
            overall.appendChild(el('div'));
            box.appendChild(overall);
            box.appendChild(el('div', 'text-xs text-[color:var(--nu-muted)] mb-4'));
            box.appendChild(el('div', 'space-y-3 mb-4'));
            const details = el('details', 'mb-4');
            details.appendChild(el('summary', 'text-sm cursor-pointer text-[color:var(--nu-muted)]', 'Log'));
            details.appendChild(el('pre', 'nu-mono text-xs bg-[color:var(--nu-rule)] rounded p-2 mt-2 overflow-auto max-h-48'));
            box.appendChild(details);
            box.appendChild(el('div', 'text-sm mb-3 hidden'));
            box.appendChild(el('div', 'flex flex-wrap justify-end gap-2'));
            modal.appendChild(box);
            document.body.appendChild(modal);
        }

        function render(status) {
            const box = modal.firstChild;
            const [, , overall, summary, list, details, message, buttons] = box.children;
            const job = status.job || {};
            overall.firstChild.style.width = (job.percent || 0) + '%';
            overall.firstChild.style.background = COLORS.done;
            summary.textContent = job.running ? 'Installing… ' + (job.percent || 0) + '%'
                : status.installed ? 'Installed. Gateway ' + (status.gateway ? 'running' : 'stopped') +
                    ', admin ' + (status.dashboard ? 'running' : 'stopped') + '.'
                    : 'Not installed.';

            list.textContent = '';
            for (const step of job.steps || []) {
                const bar = stepBar(step);
                const row = el('div');
                const head = el('div', 'flex justify-between text-sm mb-1');
                head.appendChild(el('span', null, step.title));
                head.appendChild(el('span', 'text-xs text-[color:var(--nu-muted)]', bar.kind === 'pending' ? '' : bar.kind));
                row.appendChild(head);
                const track = el('div', 'hermes-bar');
                const fill = el('div', bar.kind === 'running' ? 'running' : '');
                fill.style.width = bar.width + '%';
                fill.style.background = COLORS[bar.kind];
                track.appendChild(fill);
                row.appendChild(track);
                if (step.detail) row.appendChild(el('div', 'text-xs mt-1 text-red-600 break-words', step.detail));
                list.appendChild(row);
            }

            const pre = details.lastChild;
            pre.textContent = (job.log || []).join('\n');
            pre.scrollTop = pre.scrollHeight;

            buttons.textContent = '';
            for (const action of actionsFor(status)) {
                const button = el('button', 'nu-btn ' + (action.id === 'restart' ? 'nu-btn-secondary' : 'nu-btn-primary'), action.label);
                button.type = 'button';
                button.disabled = busy;
                button.onclick = () => act(action);
                buttons.appendChild(button);
            }
            const close = el('button', 'nu-btn nu-btn-secondary', 'Close');
            close.type = 'button';
            close.onclick = hide;
            buttons.appendChild(close);

            if (isReady(status) && !reported && onInstalled) {
                reported = true;
                onInstalled(status);
            }
        }

        function showMessage(text) {
            const message = modal.firstChild.children[6];
            message.textContent = text || '';
            message.classList.toggle('hidden', !text);
        }

        async function refresh() {
            try {
                const resp = await fetch('/api/hermes/status');
                if (resp.ok) render(await resp.json());
            } catch (e) {
                console.error('Hermes status:', e);
            }
        }

        async function act(action) {
            busy = true;
            showMessage('');
            try {
                const url = action.id === 'restart' ? '/api/hermes/restart'
                    : '/api/hermes/install' + (action.from ? '?from=' + encodeURIComponent(action.from) : '');
                if (action.id !== 'restart') reported = false;
                const resp = await fetch(url, { method: 'POST' });
                const data = await resp.json().catch(() => ({}));
                if (!resp.ok) showMessage(data.error || 'Request failed');
                else if (action.id === 'restart') showMessage('Services restarted.');
            } catch (e) {
                showMessage(String(e.message || e));
            }
            busy = false;
            refresh();
        }

        function hide() {
            clearInterval(timer);
            timer = null;
            modal.classList.add('hidden');
            modal.classList.remove('flex');
        }

        // open({ onInstalled }): onInstalled(status) is called once Hermes is
        // installed with its gateway running — at once when it already is.
        api.open = function (options) {
            if (!modal) build();
            onInstalled = (options && options.onInstalled) || null;
            reported = false;
            showMessage('');
            modal.classList.remove('hidden');
            modal.classList.add('flex');
            refresh();
            clearInterval(timer);
            timer = setInterval(refresh, 1500);
        };
        api.close = hide;
    }

    root.TrustantHermes = api;
    if (typeof module !== 'undefined' && module.exports) module.exports = api;
})(typeof window !== 'undefined' ? window : globalThis);
