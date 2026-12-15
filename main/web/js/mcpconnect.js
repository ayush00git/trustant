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

// Configure MCP (spec/1-index.md, issue #320): how to connect Claude,
// Claude Code and Codex to the local Trustant (trumcp). The menus belong to
// the installer: the macOS menu bar icon and the Windows tray icon have an
// MCP submenu with one checkmark item per agent. On Linux there is no
// installer menu, so the trumcp commands are shown.
window.McpConnect = (() => {
    const AGENTS = [
        { item: 'Claude', name: 'Claude (the desktop app)', flag: 'd' },
        { item: 'Claude Code', name: 'Claude Code', flag: 'c' },
        { item: 'Codex', name: 'Codex', flag: 'x' },
    ];

    // The browser runs on the host: on Windows Trustant runs in WSL but the
    // page is opened by a Windows browser.
    function osOf(nav) {
        const p = String((nav && ((nav.userAgentData && nav.userAgentData.platform) || nav.platform || nav.userAgent)) || '');
        if (/mac/i.test(p)) return 'mac';
        if (/win/i.test(p)) return 'windows';
        return 'linux';
    }

    // steps returns the instructions for one OS as {intro, steps[], code?}.
    function steps(os) {
        const menu = os === 'mac'
            ? 'Click the Trustant icon in the menu bar (top right of the screen)'
            : 'Click the Trustant icon in the system tray (bottom right of the taskbar; it may be hidden under ^)';
        const after = [
            'Restart the agent, then ask it: "list the Trustant apps".',
            'An item is greyed out when that agent is not installed or was never started: its configuration file is missing. Start the agent once, then come back.',
        ];
        if (os === 'linux') {
            return {
                intro: 'Run trumcp, installed by start.sh, on this machine:',
                code: [
                    '~/.local/bin/trumcp -d   # Claude (desktop app)',
                    '~/.local/bin/trumcp -c   # Claude Code',
                    '~/.local/bin/trumcp -x   # Codex',
                    '~/.local/bin/trumcp -l   # show where it is registered',
                    '~/.local/bin/trumcp -C -D -X   # disconnect',
                ].join('\n'),
                steps: [after[0], 'Registering fails when the agent\'s configuration file is missing: start the agent once first.'],
            };
        }
        return {
            intro: 'Trustant connects to your agents through its own menu:',
            steps: [
                menu + ', then open MCP.',
                'Check ' + AGENTS.map((a) => a.item).join(', ') + ': a checkmark means the agent is connected to Trustant; click it again to disconnect.',
                ...after,
            ],
        };
    }

    function render(os) {
        const s = steps(os);
        document.querySelectorAll('[data-mcp-os]').forEach((b) => {
            b.classList.toggle('nu-btn-primary', b.dataset.mcpOs === os);
            b.classList.toggle('nu-btn-secondary', b.dataset.mcpOs !== os);
        });
        document.getElementById('mcpIntro').textContent = s.intro;
        const code = document.getElementById('mcpCode');
        code.textContent = s.code || '';
        code.classList.toggle('hidden', !s.code);
        const list = document.getElementById('mcpSteps');
        list.replaceChildren(...s.steps.map((t) => {
            const li = document.createElement('li');
            li.textContent = t;
            return li;
        }));
    }

    function open() {
        render(osOf(window.navigator));
        const m = document.getElementById('mcpModal');
        m.classList.remove('hidden');
        m.classList.add('flex');
    }

    function close() {
        const m = document.getElementById('mcpModal');
        m.classList.add('hidden');
        m.classList.remove('flex');
    }

    return { AGENTS, osOf, steps, render, open, close };
})();
