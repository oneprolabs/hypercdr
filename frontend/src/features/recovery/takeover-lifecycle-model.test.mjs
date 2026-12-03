import test from 'node:test';
import assert from 'node:assert/strict';
import { takeoverPresentation } from './takeover-lifecycle-model.ts';

test('successful restore does not automatically mean production handover', () => {
  assert.equal(takeoverPresentation({ type: 'takeover', status: 'succeeded' }).label, 'Awaiting business handover');
  assert.equal(takeoverPresentation({ type: 'drill', status: 'succeeded' }), null);
  assert.equal(takeoverPresentation({ type: 'takeover', status: 'succeeded' }).state, 'awaiting_confirmation');
});

test('persisted handover and retirement states override execution success', () => {
  for (const [state, label] of Object.entries({ taken_over: 'Taken over', retiring: 'Retiring', retirement_failed: 'Retirement failed', retired: 'Retired' })) {
    assert.equal(takeoverPresentation({ type: 'takeover', status: 'succeeded', payload: { takeoverLifecycle: { state } } }).label, label);
  }
  assert.equal(takeoverPresentation({ type: 'takeover', status: 'failed' }).label, 'Restore failed');
  assert.equal(takeoverPresentation({ type: 'takeover', status: 'succeeded', payload: { takeoverLifecycle: { state: 'unknown' } } }).label, 'Awaiting business handover');
});
