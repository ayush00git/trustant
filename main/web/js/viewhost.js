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

/*
 * The workbench as a minimal MCP Apps host (spec/23-browsers.md).
 *
 * A browser panel is the same single-file view the /mcp server serves as
 * a tab of ui://trustant/workbench.html. Here it runs in a sandboxed iframe with no
 * allow-same-origin, so it has an opaque origin: it cannot read this page,
 * its cookies or the session, and it talks to us only through postMessage,
 * speaking the MCP Apps ui/* JSON-RPC of mcpview-bridge.js. We answer the
 * handshake and relay tools/call to POST /api/browse/call, which runs the same
 * Go handlers as the MCP tools. trustant-auth.js adds the CSRF header to that
 * fetch, as for every other /api call of this page.
 *
 * window.TrustantViewHost.mount(container, browserId, app, options)
 *   options.onToolResult(name, result): called when a view's tool call
 *   answered; the Env tab's env_save is how the page starts its redeploy.
 * window.TrustantViewHost.setTheme('light' | 'dark')
 *
 * app is the name the page fixed at load. It is never re-read from the NAME
 * cookie: opening another app in a second tab rewrites that cookie, and this
 * panel would then browse and change the other app's services.
 */
(function () {
    'use strict';

    const PROTOCOL = '2026-01-26';

    // The workbench theme, given to every view as MCP Apps hostContext.theme:
    // in the URL for the first paint, in the ui/initialize reply, and as a
    // host-context-changed notification when the user toggles it.
    let theme = document.documentElement.dataset.theme === 'dark' ? 'dark' : 'light';
    const frames = new Set();

    // The frame's own background, seen while a view loads: no white flash in dark.
    function frameBackground() {
        return theme === 'dark' ? '#1c1c1c' : '#fff';
    }

    function setTheme(t) {
        theme = t === 'dark' ? 'dark' : 'light';
        for (const f of Array.from(frames)) {
            if (!f.isConnected) { frames.delete(f); continue; }
            f.style.background = frameBackground();
            if (f.contentWindow) {
                f.contentWindow.postMessage({ jsonrpc: '2.0', method: 'ui/notifications/host-context-changed', params: { theme: theme } }, '*');
            }
        }
    }

    async function callTool(app, params) {
        const p = params || {};
        const resp = await fetch('/api/browse/call', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ app: app, name: p.name, arguments: p.arguments || {} })
        });
        let data = null;
        try { data = await resp.json(); } catch (e) { data = null; }
        if (!resp.ok) throw new Error((data && data.error) || ('HTTP ' + resp.status));
        return data;
    }

    function mount(container, browserId, app, options) {
        const onToolResult = options && options.onToolResult;
        const frame = document.createElement('iframe');
        // allow-downloads: the bucket views save files; allow-popups: open
        // links. Never allow-same-origin — that would hand the view this page.
        frame.setAttribute('sandbox', 'allow-scripts allow-forms allow-popups allow-downloads');
        frame.setAttribute('title', browserId + ' browser');
        frame.src = '/api/browse/view/' + encodeURIComponent(browserId) + '?theme=' + theme;
        frame.style.cssText = 'border:0;width:100%;height:100%;display:block;background:' + frameBackground();
        container.appendChild(frame);
        frames.add(frame);

        function post(msg) {
            if (frame.contentWindow) frame.contentWindow.postMessage(msg, '*');
        }
        function reply(id, result) { post({ jsonrpc: '2.0', id: id, result: result }); }
        function fail(id, code, message) { post({ jsonrpc: '2.0', id: id, error: { code: code, message: message } }); }

        function onMessage(ev) {
            // The panel was closed: stop listening.
            if (!frame.isConnected) {
                window.removeEventListener('message', onMessage);
                return;
            }
            if (ev.source !== frame.contentWindow) return;
            const m = ev.data;
            if (!m || m.jsonrpc !== '2.0' || typeof m.method !== 'string') return;
            const hasId = m.id !== undefined && m.id !== null;

            switch (m.method) {
            case 'ui/initialize':
                reply(m.id, {
                    protocolVersion: PROTOCOL,
                    hostInfo: { name: 'trustant-workbench', version: '1' },
                    hostCapabilities: { openLinks: {}, serverTools: {} },
                    hostContext: { displayMode: 'inline', availableDisplayModes: ['inline'], theme: theme }
                });
                break;
            case 'tools/call':
                callTool(app, m.params).then(
                    (result) => {
                        reply(m.id, result);
                        if (onToolResult) onToolResult(m.params && m.params.name, result);
                    },
                    (err) => fail(m.id, -32603, err.message || String(err))
                );
                break;
            case 'ui/open-link': {
                const url = m.params && m.params.url;
                if (typeof url === 'string' && /^https?:\/\//i.test(url)) {
                    window.open(url, '_blank', 'noopener');
                    reply(m.id, {});
                } else {
                    fail(m.id, -32602, 'only http(s) links can be opened');
                }
                break;
            }
            default:
                // Notifications (initialized, size-changed) need no answer: the
                // panel gives the view its full size. Requests we do not
                // support (ui/message has no chat to go to here) are refused,
                // which the bridge handles.
                if (hasId) fail(m.id, -32601, 'not supported in the workbench: ' + m.method);
            }
        }
        window.addEventListener('message', onMessage);
        return frame;
    }

    window.TrustantViewHost = { mount: mount, setTheme: setTheme };
})();
