// Responsive device preview (spec/3-app.md "Device Preview"): the sizing logic
// of web/js/device-preview.js.
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const code = fs.readFileSync(new URL('../main/web/js/device-preview.js', import.meta.url), 'utf8');
const P = vm.runInNewContext(`${code}\nDevicePreview`);
const same = (got, w, h, device = '') => assert.deepEqual({ ...got }, { w, h, device });

test('typed values are clamped, invalid ones ignored', () => {
    assert.equal(P.dimension('512', 640), 512);
    assert.equal(P.dimension('1', 640), P.MIN);
    assert.equal(P.dimension('99999', 640), P.MAX);
    for (const bad of ['', ' ', 'abc', 'Infinity']) assert.equal(P.dimension(bad, 640), 640);
});

test('picking a device sets its size, Responsive keeps the current one', () => {
    const se = P.pick({ w: 640, h: 800, device: '' }, 'iphone-se');
    same(se, 375, 667, 'iphone-se');
    same(P.pick(se, ''), 375, 667);
});

test('every device fits the allowed range', () => {
    for (const d of P.DEVICES) {
        assert.ok(Math.min(d.w, d.h) >= P.MIN && Math.max(d.w, d.h) <= P.MAX, d.id);
    }
});

test('rotating swaps the sides, keeps the device and survives a reload', () => {
    const turned = P.rotate(P.pick(null, 'iphone-se'));
    same(turned, 667, 375, 'iphone-se');
    same(P.parse(JSON.stringify(turned)), 667, 375, 'iphone-se');
});

test('a stored size is validated', () => {
    for (const bad of [null, '', 'x', 'null', '{}', '{"w":"a","h":5}']) same(P.parse(bad), 640, 800);
    same(P.parse('{"w":1,"h":99999,"device":""}'), P.MIN, P.MAX);
    same(P.parse('{"w":500,"h":600,"device":"iphone-se"}'), 500, 600);
    same(P.parse('{"w":500,"h":600,"device":"gone"}'), 500, 600);
});

test('the frame is scaled down to fit, never up', () => {
    assert.equal(P.fit(400, 800, 1000, 1000), 1);
    assert.equal(P.fit(400, 800, 1000, 400), 0.5);
    assert.ok(P.fit(400, 800, -40, -40) > 0);
});

test('dragging follows the pointer on a centered, scaled frame', () => {
    const start = P.pick(null, 'iphone-se');
    same(P.drag(start, 'x', 50, 99, 1), 475, 667);
    same(P.drag(start, 'y', 99, 50, 0.5), 375, 867);
    same(P.drag(start, 'xy', -5000, 5000, 1), P.MIN, P.MAX);
});
