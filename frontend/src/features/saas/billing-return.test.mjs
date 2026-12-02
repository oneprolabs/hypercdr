import assert from 'node:assert/strict';
import test from 'node:test';
import { clearBillingReturn, isBillingConfirmation, refreshBillingReturn } from './billing-return.ts';

test('confirmation is visible for both Checkout and billing portal returns', () => {
  for (const billing of ['success', 'return']) assert.equal(isBillingConfirmation(`https://example.test/?billing=${billing}`), true);
  for (const billing of ['', 'canceled', 'unknown']) assert.equal(isBillingConfirmation(`https://example.test/?billing=${billing}`), false);
});

test('payment returns retry until confirmed and stop after a bounded wait', async () => {
  for (const confirmAt of [3, Infinity]) {
    const pending = [];
    const delays = [];
    const timers = { setTimeout: (callback, delay) => { pending.push(callback); delays.push(delay); return pending.length; }, clearTimeout: () => {} };
    let attempts = 0;
    let completed = 0;
    refreshBillingReturn('https://example.test/?billing=success', async () => ++attempts >= confirmAt, () => completed++, timers);
    while (pending.length) { pending.shift()(); await new Promise(resolve => setImmediate(resolve)); }
    assert.equal(attempts, Math.min(30, confirmAt));
    assert.equal(delays[0], 0);
    assert.ok(delays.slice(1).every(delay => delay === 1000));
    assert.equal(completed, 1);
  }
});

test('normal navigation never polls and unmount cancels in-flight return refresh', async () => {
  let pending;
  let cleared = false;
  const timers = { setTimeout: callback => { pending = callback; return 1; }, clearTimeout: () => { cleared = true; } };
  refreshBillingReturn('https://example.test/', async () => assert.fail('normal page must not poll'), () => {}, timers);
  assert.equal(pending, undefined);
  let finish;
  const stop = refreshBillingReturn('https://example.test/?billing=return', () => new Promise(resolve => { finish = resolve; }), () => assert.fail('unmounted'), timers);
  pending();
  stop();
  finish(false);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(cleared, true);
});

for (const billing of ['success', 'canceled', 'return']) {
  test(`consumes ${billing} once and preserves navigation state`, () => {
    const state = { view: 'extension:license' };
    const calls = [];
    const history = { state, replaceState: (...args) => calls.push(args) };
    clearBillingReturn(history, `https://example.test/?billing=${billing}&session_id=checkout&auth=login#section`);
    assert.equal(calls.length, 1);
    assert.equal(calls[0][0], state);
    assert.equal(calls[0][2], 'https://example.test/?auth=login#section');
    clearBillingReturn(history, calls[0][2]);
    assert.equal(calls.length, 1);
  });
}

test('leaves unrelated URLs and unrecognized return values untouched', () => {
  const history = { replaceState: () => assert.fail('must not modify history') };
  clearBillingReturn(history, 'https://example.test/?session_id=other');
  clearBillingReturn(history, 'https://example.test/?billing=unknown&session_id=other');
});
