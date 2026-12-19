// Hermes install modal (main/web/js/hermes.js): the pure parts.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const { stepBar, actionsFor, isReady } = require('../main/web/js/hermes.js');

test('a step bar follows the step state', () => {
    assert.deepEqual(stepBar({ state: 'pending' }), { width: 0, kind: 'pending' });
    assert.equal(stepBar({ state: 'running' }).kind, 'running');
    assert.deepEqual(stepBar({ state: 'done' }), { width: 100, kind: 'done' });
    assert.equal(stepBar({ state: 'error' }).kind, 'error');
});

test('no action while the install runs', () => {
    assert.deepEqual(actionsFor({ installed: false, job: { running: true, steps: [] } }), []);
});

test('not installed: install; after a failure: retry that step or start over', () => {
    assert.deepEqual(actionsFor({ installed: false, job: { steps: [] } }).map((a) => a.label), ['Install Hermes']);
    const failed = actionsFor({ installed: false, job: { steps: [{ id: 'venv', state: 'error' }] } });
    assert.deepEqual(failed.map((a) => a.id), ['retry', 'install']);
    assert.equal(failed[0].from, 'venv');
});

test('installed: restart the services or repeat the install', () => {
    assert.deepEqual(actionsFor({ installed: true, job: { steps: [] } }).map((a) => a.id), ['restart', 'install']);
});

test('ready only when installed, idle, without error and with the gateway up', () => {
    assert.equal(isReady({ installed: true, gateway: true, job: {} }), true);
    assert.equal(isReady({ installed: true, gateway: false, job: {} }), false);
    assert.equal(isReady({ installed: true, gateway: true, job: { running: true } }), false);
    assert.equal(isReady({ installed: true, gateway: true, job: { error: 'x' } }), false);
    assert.equal(isReady({ installed: false, gateway: true, job: {} }), false);
});
