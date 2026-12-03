import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { handoverProgress, handoverSteps } from './takeover-handover-model.ts';

test('handover requires persisted business, traffic, and source evidence in order', () => {
  assert.deepEqual(handoverSteps.map(step => step.id), ['business_validation', 'traffic_switch', 'source_isolation']);
  const lifecycle = { state:'awaiting_confirmation', steps:[] };
  assert.equal(handoverProgress(lifecycle).next, 0);
  for (const [index, step] of handoverSteps.entries()) {
    assert.equal(handoverProgress(lifecycle).canComplete, false);
    lifecycle.steps.push({ step:step.id, confirmedBy:'operator', confirmedAt:'2026-12-02T09:00:00Z' });
    assert.equal(handoverProgress(lifecycle).next, index === 2 ? -1 : index + 1);
  }
  assert.equal(handoverProgress(structuredClone(lifecycle)).canComplete, true);
  for (const state of ['restoring','restore_failed','retiring','retired','retirement_failed','taken_over']) {
    assert.equal(handoverProgress({ ...lifecycle, state }).canComplete, false);
  }
});

test('takeover shares wizard content with Drill and has no obsolete snapshot picker', () => {
  const source = readFileSync(new URL('../../recovery-wizard-modal.tsx', import.meta.url), 'utf8');
  assert.match(source, /Operational readiness/);
  assert.match(source, /mode === 'takeover' \? 1 : 0/);
  assert.match(source, /wizardSteps.length/);
  assert.match(source, /!preparationReady/);
  assert.doesNotMatch(source, /Local Snapshot|Remote Snapshot|Snapshot type|hbdr-filter-drawer/);
  assert.match(source, /detailedRestore/);
  assert.match(source, /const submitLabel = mode === 'drill' \? 'Start Drill' : 'Start takeover'/);
});

test('handover is only appended to successful takeover timeline', () => {
  const source = readFileSync(new URL('./task-ui.tsx', import.meta.url), 'utf8');
  assert.match(source, /task.type === 'takeover' && task.status === 'succeeded' && <>/);
  assert.match(source, /TakeoverLifecyclePanel key=\{task.id\} task=\{task\} timeline/);
  assert.doesNotMatch(source, /title="Recovery result"/);
  const panel = readFileSync(new URL('./takeover-lifecycle-panel.tsx', import.meta.url), 'utf8');
  assert.match(panel, /lifecycle\?\.confirmed && <TimelineItem status="completed" title="Final result"/);
  assert.ok(panel.indexOf('title="Final result"') > panel.indexOf("'Business handover'}"));
  assert.match(panel, /Takeover completed successfully/);
});

test('recovery details are named for the business operation in both entry points', () => {
  for (const path of ['../applications/application-dr-page.tsx', '../tasks/backup-recovery-task-page.tsx']) {
    const source = readFileSync(new URL(path, import.meta.url), 'utf8');
    assert.match(source, /'Takeover Details'/);
    assert.match(source, /'Drill Details'/);
    assert.doesNotMatch(source, /'Restore Details'|'Recovery Details'/);
  }
});

test('persisted lifecycle updates reach list owners and evidence displays login accounts', () => {
  const panel = readFileSync(new URL('./takeover-lifecycle-panel.tsx', import.meta.url), 'utf8');
  assert.match(panel, /notify\?\.\(/);
  assert.match(panel, /\}, \[lifecycle\]\)/);
  assert.match(panel, /evidence.confirmedLogin/);
  assert.match(panel, /step.confirmedLogin/);
  assert.match(panel, /lifecycle.confirmation.confirmedLogin/);
  assert.doesNotMatch(panel, /\{(?:evidence|step|lifecycle.confirmation)\.confirmedBy\}/);
  for (const path of ['../applications/application-dr-page.tsx', '../tasks/backup-recovery-task-page.tsx']) {
    assert.match(readFileSync(new URL(path, import.meta.url), 'utf8'), /onTaskChange=\{latest =>/);
  }
});

test('pending handover uses a waiting stage instead of completed recovery formatting', () => {
  const source = readFileSync(new URL('../applications/application-dr-page.tsx', import.meta.url), 'utf8');
  const start = source.indexOf("if (takeover?.state === 'awaiting_confirmation')");
  const end = source.indexOf('const actionText', start);
  const waiting = source.slice(start, end);
  assert.ok(start > 0 && end > start);
  assert.match(waiting, /Business handover/);
  assert.match(waiting, /Awaiting manual confirmation/);
  assert.match(waiting, /return renderTaskStatusCell\(/);
  assert.match(waiting, /waiting: true/);
  assert.doesNotMatch(waiting, /hbdr-recovery-task-complete|restorePointLabel|100%/);
});
