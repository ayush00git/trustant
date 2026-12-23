// Configure MCP on the splash (spec/1-index.md, issue #320).
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const code = fs.readFileSync(new URL('../main/web/js/mcpconnect.js', import.meta.url), 'utf8');
const ctx = { window: {} };
vm.runInNewContext(code, ctx);
const M = ctx.window.McpConnect;

test('the Trustant menu is the only way, no Linux', () => {
    const s = M.steps();
    const text = s.intro + ' ' + s.steps.join(' ');
    for (const w of ['menu bar', 'system tray', 'macOS', 'Windows', 'Enable MCP', 'Claude', 'Claude Code', 'checkmark', 'list the Trustant apps']) {
        assert.ok(text.includes(w), w);
    }
    assert.ok(!text.includes('Codex') && !text.includes('trumcp') && !text.includes('Linux'));
    assert.equal(s.code, undefined);
    assert.equal(M.osOf, undefined);
});

test('icons: MCP, Claude as inline SVG', () => {
    for (const n of ['mcp', 'claude']) {
        const svg = M.icon(n, 20);
        assert.match(svg, /^<svg [^>]*width="20"[^>]*><path d="[^"]+"\/><\/svg>$/, n);
    }
    assert.match(M.icon('claude'), /#D97757/);
    assert.deepEqual([...M.AGENTS].map((a) => a.icon), ['claude', 'claude']);
});
