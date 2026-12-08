import assert from 'node:assert/strict';
import test from 'node:test';
import { flexAdjustmentAction, flexConfigurationDefaults, formatClusterCapacity, formatSubscriptionPrice, subscriptionCheckoutAvailable, subscriptionNotice, subscriptionStatusLabel, subscriptionStatusTone, workerQuotaNotice } from './subscription-model.ts';

test('pending reductions expose a cancellation action instead of a disabled adjustment', () => {
  const subscription = { plan: { maxClusters: 11 }, pendingQuantity: 10, pendingEffectiveAt: '2027-01-02T04:33:04Z' };
  for (const quantity of [11, 12, 9, NaN]) assert.equal(flexAdjustmentAction(subscription, quantity), 'cancel_reduction');
  const cleared = { ...subscription, pendingQuantity: 0, pendingEffectiveAt: undefined };
  assert.equal(flexAdjustmentAction(cleared, 11), 'unchanged');
  assert.equal(flexAdjustmentAction(cleared, 12), 'quantity');
  assert.equal(flexAdjustmentAction(cleared, 9), 'quantity');
});

test('subscription colors distinguish health, scheduled changes and payment problems', () => {
  assert.equal(subscriptionStatusTone('active'), 'success');
  assert.equal(subscriptionStatusTone('active', true), 'warning');
  for (const status of ['past_due', 'unpaid', 'incomplete_expired']) assert.equal(subscriptionStatusTone(status, true), 'danger');
  for (const status of ['incomplete', 'paused']) assert.equal(subscriptionStatusTone(status), 'warning');
  for (const status of ['canceled', 'unknown']) assert.equal(subscriptionStatusTone(status), 'neutral');
});

test('Flex configuration preserves paid capacity and billing cycle but ignores expired Free history', () => {
  const subscription = { plan: { id: 'flex-annual', maxClusters: 40, interval: 'year' } };
  assert.deepEqual(flexConfigurationDefaults(1, subscription, true), { nodes: 40, interval: 'year' });
  assert.deepEqual(flexConfigurationDefaults(45, subscription, true), { nodes: 45, interval: 'year' });
  assert.deepEqual(flexConfigurationDefaults(1, subscription, false), { nodes: 3, interval: 'month' });
  assert.deepEqual(flexConfigurationDefaults(0, null, false), { nodes: 3, interval: 'month' });
  assert.deepEqual(flexConfigurationDefaults(2, { plan: { id: 'flex-monthly', maxClusters: 4, interval: 'month' }, pendingQuantity: 3 }, true), { nodes: 4, interval: 'month' });
});

test('worker quota notices distinguish grace from restrictions and preserve recovery points', () => {
  assert.equal(workerQuotaNotice({ workerNodesOverLimit: false, workerTasksBlocked: false }), '');
  const grace = workerQuotaNotice({ workerNodesOverLimit: true, workerTasksBlocked: false }, '2026-12-31 12:00');
  assert.match(grace, /ends 2026-12-31 12:00/);
  assert.match(grace, /All tasks remain available/);
  assert.match(grace, /afterward, new Sync, Drill and recovery tasks will be restricted/);
  const blocked = workerQuotaNotice({ workerNodesOverLimit: true, workerTasksBlocked: true });
  assert.match(blocked, /grace period has ended/);
  assert.match(blocked, /New Sync, Drill and recovery tasks are restricted/);
  for (const message of [grace, blocked]) {
    assert.match(message, /Existing recovery points are retained/);
    assert.match(message, /running tasks are not interrupted/);
  }
  assert.match(workerQuotaNotice({ workerNodesOverLimit: true, workerTasksBlocked: false }), /grace period is active/);
});

test('subscription prices use currency minor units and the configured billing period', () => {
  assert.equal(formatSubscriptionPrice({ amountMinor: 1299, currency: 'usd', interval: 'month' }), '$12.99 / month');
  assert.equal(formatSubscriptionPrice({ amountMinor: 1200, currency: 'jpy', interval: 'year' }), '¥1,200 / year');
});

test('subscription notices distinguish paid access, scheduled cancellation and failed payment', () => {
  assert.equal(subscriptionNotice(null, false), '');
  assert.match(subscriptionNotice({ status: 'active', cancelAtPeriodEnd: true }, true), /Cancellation is scheduled/);
  assert.match(subscriptionNotice({ status: 'past_due' }, true), /overdue/);
  assert.match(subscriptionNotice({ status: 'canceled' }, false), /free one-cluster/);
  assert.match(subscriptionNotice({ status: 'canceled' }, true), /paid capacity remains/);
  assert.equal(subscriptionStatusLabel('trialing'), 'Trial');
  assert.equal(subscriptionStatusLabel('unknown'), 'Status unavailable');
});

test('approved prices and explicit unlimited capacity remain distinct from zero capacity', () => {
  assert.equal(formatSubscriptionPrice({ amountMinor: 10000, currency: 'usd', interval: 'month' }), '$100.00 / month');
  assert.equal(formatSubscriptionPrice({ amountMinor: 50000, currency: 'usd', interval: 'month' }), '$500.00 / month');
  assert.equal(formatClusterCapacity({ maxClusters: 5 }), '5');
  assert.equal(formatClusterCapacity({ maxClusters: 0, unlimited: true }), 'Unlimited');
  assert.equal(formatClusterCapacity({ maxClusters: 0 }), '0');
});

test('only absent or terminal subscriptions can start another checkout', () => {
  assert.equal(subscriptionCheckoutAvailable(null), true);
  for (const status of ['canceled', 'incomplete_expired']) assert.equal(subscriptionCheckoutAvailable({ status }), true);
  for (const status of ['active', 'past_due', 'unpaid', 'incomplete', 'trialing', 'paused', 'unknown']) assert.equal(subscriptionCheckoutAvailable({ status }), false);
});
