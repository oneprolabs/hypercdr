import assert from 'node:assert/strict';
import test from 'node:test';
import { selectPointedPlanTask } from './plan-task-selection.ts';

test('stable pointer wins over misleading timestamps and statuses', () => {
  const pointed = { id: 'task-current', createdAt: '2026-08-27T01:00:00Z', status: 'running' };
  const future = { id: 'task-future', createdAt: '2036-08-27T01:00:00Z', status: 'failed' };
  assert.equal(selectPointedPlanTask([future, pointed], pointed.id), pointed);
});

test('missing pointed task does not fall back to another operation', () => {
  assert.equal(selectPointedPlanTask([{ id: 'task-old', createdAt: '2026-08-27T01:00:00Z' }], 'task-current'), undefined);
});

test('legacy plan without a pointer has deterministic compatibility fallback', () => {
  assert.equal(selectPointedPlanTask([
    { id: 'task-old', createdAt: '2026-08-27T01:00:00Z' },
    { id: 'task-new', createdAt: '2026-08-27T02:00:00Z' },
  ])?.id, 'task-new');
});

test('accepted submission immediately replaces the pointer captured before POST', () => {
  const old = { id: 'old', createdAt: '2036-01-01T00:00:00Z' };
  const accepted = { id: 'accepted', createdAt: '2026-01-01T00:00:00Z' };
  const submission = { id: accepted.id, previousTaskId: old.id };
  assert.equal(selectPointedPlanTask([old, accepted], old.id, submission), accepted);
  assert.equal(selectPointedPlanTask([accepted], old.id, submission), accepted);
  assert.equal(selectPointedPlanTask([old, accepted], undefined, submission), accepted);
  assert.equal(selectPointedPlanTask([old, accepted], accepted.id, submission), accepted);
});

test('a later authoritative task pointer is not pinned to the local submission', () => {
  const accepted = { id: 'accepted' };
  const later = { id: 'later' };
  assert.equal(selectPointedPlanTask([accepted, later], later.id, { id: accepted.id, previousTaskId: 'old' }), later);
  assert.equal(selectPointedPlanTask([accepted], later.id, { id: accepted.id, previousTaskId: 'old' }), undefined);
});
