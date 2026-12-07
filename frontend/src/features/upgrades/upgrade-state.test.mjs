import test from 'node:test';
import assert from 'node:assert/strict';
import { releaseManifestReady, releaseManifestMessage, upgradeFailureMessage, upgradeStageMessage } from './upgrade-state.ts';

test('traffic switching and draining remain explicit unfinished upgrade stages', () => {
 assert.match(upgradeStageMessage('switching_traffic'), /Switching traffic/);
 assert.match(upgradeStageMessage('draining_old_services'), /serving traffic.*old connections/);
 assert.doesNotMatch(upgradeStageMessage('draining_old_services'), /completed/i);
 assert.equal(upgradeStageMessage('future_stage'), 'future_stage');
});

test('unloaded and failed manifests are not presented as missing components', () => {
 assert.equal(releaseManifestReady(undefined), false);
 assert.equal(releaseManifestReady({}), false);
 assert.match(releaseManifestMessage(true, ''), /Loading/);
 assert.match(releaseManifestMessage(false, 'GitHub timed out'), /could not be loaded.*GitHub timed out/);
 assert.match(releaseManifestMessage(false, '', 'ce-v0.0.73'), /ce-v0.0.73.*unavailable/);
 assert.doesNotMatch(releaseManifestMessage(false, ''), /Not included|No image/);
 assert.equal(releaseManifestReady({ velero: { version: 'v1.18.2-hcdr.10' } }), true);
});

test('upgrade failure preserves component and request location for retry', () => {
 const message = upgradeFailureMessage({ message: 'Registry request timed out', details: { component: 'oadp-aws-plugin' }, requestId: 'request-159' });
 assert.match(message, /oadp-aws-plugin/);
 assert.match(message, /Registry request timed out/);
 assert.match(message, /request-159/);
 assert.equal(upgradeFailureMessage(null), 'Platform upgrade could not start.');
});
