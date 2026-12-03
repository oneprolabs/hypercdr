import assert from 'node:assert/strict';
import test from 'node:test';
import { preferTaskSnapshot, transferPercent } from './progress-snapshot.ts';
import './sync-volume-model.test.mjs';

test('confirmed takeover wins over stale execution snapshots in either merge order', () => {
  const awaiting = { id: 'takeover', type: 'takeover', status: 'succeeded', completedAt: '2026-12-03T01:17:50Z', payload: { takeoverLifecycle: { state: 'awaiting_confirmation' } } };
  const confirmed = { ...awaiting, payload: { takeoverLifecycle: { state: 'taken_over', confirmedAt: '2026-12-03T02:09:43Z' } } };
  assert.equal(preferTaskSnapshot(awaiting, confirmed), confirmed);
  assert.equal(preferTaskSnapshot(confirmed, awaiting), confirmed);
});

test('byte progress does not reset when percent is missing or rounded to zero', () => {
  for (const percent of [undefined, 0, 99]) {
    assert.equal(transferPercent({ knownTotal: true, allTotalsKnown: true, bytesDone: 80, totalBytes: 100, percent }), 80);
  }
});

test('unknown or incomplete totals are indeterminate rather than zero percent', () => {
  for (const patch of [{ allTotalsKnown: false }, { knownTotal: false }, { totalBytes: 0 }, { bytesDone: NaN }]) {
    assert.equal(transferPercent({ knownTotal: true, allTotalsKnown: true, bytesDone: 80, totalBytes: 100, ...patch }), undefined);
  }
});

test('valid denominator changes are not hidden behind a monotonic percentage', () => {
  assert.equal(transferPercent({ knownTotal: true, allTotalsKnown: true, bytesDone: 80, totalBytes: 200 }), 40);
});

test('persisted cleanup failure wins over a newer local running timestamp', () => {
  const running = { id: 'cleanup', type: 'protection-cleanup', status: 'running', payload: { lastStatusAt: '2026-11-12T05:00:02Z' } };
  for (const status of ['failed', 'canceled', 'timeout', 'FAILED']) {
    const terminal = { ...running, status, completedAt: '2026-11-12T05:00:01Z', payload: { lastStatusAt: '2026-11-12T05:00:01Z' } };
    assert.equal(preferTaskSnapshot(running, terminal), terminal);
    assert.equal(preferTaskSnapshot(terminal, running), terminal);
  }
});

for (const type of ['backup', 'drill']) {
  test(`${type} rejects delayed snapshots and preserves terminal state`, () => {
    const older = { id: 'task', type, status: 'running', payload: { lastStatusAt: '2026-11-05T01:00:00Z' } };
    const newer = { ...older, payload: { lastStatusAt: '2026-11-05T01:00:02Z' } };
    assert.equal(preferTaskSnapshot(newer, older), newer);
    assert.equal(preferTaskSnapshot(older, newer), newer);
    const nextStage = { ...newer, progress: 0, payload: { lastStatusAt: '2026-11-05T01:00:03Z', stage: 'finalizing' } };
    assert.equal(preferTaskSnapshot(newer, nextStage), nextStage);
    const completed = { ...newer, status: 'succeeded' };
    assert.equal(preferTaskSnapshot(completed, newer), completed);
  });
}
