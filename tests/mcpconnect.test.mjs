// Configure MCP on the splash (spec/1-index.md, issue #320).
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const code = fs.readFileSync(new URL('../main/web/js/mcpconnect.js', import.meta.url), 'utf8');
const ctx = { window: {} };
vm.runInNewContext(code, ctx);
const M = ctx.window.McpConnect;

test('the OS is the browser host', () => {
    assert.equal(M.osOf({ userAgentData: { platform: 'macOS' } }), 'mac');
    assert.equal(M.osOf({ platform: 'MacIntel' }), 'mac');
    assert.equal(M.osOf({ platform: 'Win32' }), 'windows');
    assert.equal(M.osOf({ platform: 'Linux x86_64' }), 'linux');
    assert.equal(M.osOf(undefined), 'linux');
});

test('mac and windows point to the installer menu with the two agents', () => {
    for (const [os, where] of [['mac', 'menu bar'], ['windows', 'system tray']]) {
        const s = M.steps(os);
        const text = s.steps.join(' ');
        assert.ok(text.includes(where), os);
        assert.ok(text.includes('MCP'), os);
        for (const a of ['Claude', 'Claude Code']) assert.ok(text.includes(a), a);
        assert.ok(!text.includes('Codex'), os);
        assert.ok(text.includes('checkmark'));
        assert.equal(s.code, undefined);
    }
});

test('linux shows the trumcp commands', () => {
    const s = M.steps('linux');
    for (const f of ['-d', '-c', '-l', '-C -D']) assert.ok(s.code.includes('trumcp ' + f), f);
    assert.ok(!s.code.includes('-x') && !s.code.includes('Codex'));
});

test('icons: MCP, Claude as inline SVG', () => {
    for (const n of ['mcp', 'claude']) {
        const svg = M.icon(n, 20);
        assert.match(svg, /^<svg [^>]*width="20"[^>]*><path d="[^"]+"\/><\/svg>$/, n);
    }
    assert.match(M.icon('claude'), /#D97757/);
    assert.deepEqual([...M.AGENTS].map((a) => a.icon), ['claude', 'claude']);
});
