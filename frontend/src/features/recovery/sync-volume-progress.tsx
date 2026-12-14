import React from 'react';
import type { ApiTask, ApiTaskEvent } from './types';
import { syncVolumeDisplay } from './sync-volume-model';
import { TimelineItem } from './timeline-item';
import { TransferProgress } from './transfer-progress';
import { formatLocalDateTime } from '../../lib/date-time';

function dataSize(bytes: number): string {
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) { value /= 1024; unit += 1; }
  return `${value.toFixed(unit === 0 ? 0 : 2)} ${units[unit]}`;
}

export function SyncVolumeProgress({ task, events, completed, progressStale = false, children }: { task: ApiTask; events: ApiTaskEvent[]; completed: boolean; progressStale?: boolean; children?: React.ReactNode }) {
  const summary = syncVolumeDisplay(task, events, completed);
  const percent = summary.percent;
  const counts = [
    `Volumes discovered: ${summary.volumes.length}`,
    ...(summary.failed ? [`Failed: ${summary.failed}`] : []),
    ...(summary.canceled ? [`Canceled: ${summary.canceled}`] : []),
  ];
  const discoveryDone = completed || summary.discoveryComplete;
  const discoveryAt = summary.discoveryCompletedAt || summary.discoveryStartedAt;
  const failed = ['failed', 'canceled', 'cancelled'].includes(task.status);
  const activeStatus = progressStale ? 'waiting' : 'in_progress';
  const total = summary.volumes.length;
  const progressSummary = [
    completed ? `${dataSize(summary.bytesDone)} processed` : percent !== undefined ? `${dataSize(summary.bytesDone)} / ~${dataSize(summary.totalBytes)} · ~${percent.toFixed(2)}%` : `${dataSize(summary.bytesDone)} processed · Total pending`,
    `${summary.completed}/${total} volumes`,
    ...(completed ? ['Completed'] : !progressStale && summary.speedBytesPerSecond > 0 ? [`${dataSize(summary.speedBytesPerSecond)}/s`] : []),
  ].join(' · ');
  const snapshots = summary.volumes.filter(volume => volume.snapshotReady).length;
  const mounted = summary.volumes.filter(volume => volume.temporaryVolumeReady).length;
  const preparation = [
    { title: 'Creating CSI snapshots', doneTitle: 'CSI snapshots ready', count: snapshots, at: summary.snapshotStartedAt },
    { title: 'Preparing and mounting temporary volumes', doneTitle: 'Temporary volumes ready', count: mounted, at: summary.temporaryVolumeStartedAt },
  ];
  return <div className="hbdr-task-detail-events hbdr-sync-volume-timeline" aria-label="Volume backup events">
    {summary.discoveryStartedAt && <TimelineItem status={discoveryDone ? 'completed' : failed ? 'failed' : activeStatus} className="hbdr-task-log-entry" title={<><time>[{formatLocalDateTime(discoveryAt)}]</time><span>{discoveryDone ? 'Volume discovery completed.' : 'Discovering volume data.'} {counts.join(' · ')}</span></>} />}
    {summary.csi && preparation.filter(stage => stage.at).map(stage => <TimelineItem key={stage.title} status={total > 0 && stage.count === total ? 'completed' : failed ? 'failed' : activeStatus} className="hbdr-task-log-entry" title={<><time>[{formatLocalDateTime(stage.at)}]</time><span>{total > 0 && stage.count === total ? stage.doneTitle : stage.title} · Ready: {stage.count}/{total}</span></>} />)}
    {summary.csi && summary.storageClasses.map(({ snapshotClass, backupStorageClass, at }) => <TimelineItem
      key={JSON.stringify([snapshotClass, backupStorageClass])}
      status="completed"
      className="hbdr-task-log-entry"
      title={<>{at && <time>[{formatLocalDateTime(at)}]</time>}<span>Snapshot class: <strong>{snapshotClass}</strong> · Backup storage class: <strong>{backupStorageClass}</strong></span></>}
    />)}
    {(summary.transferStartedAt || completed) && <TimelineItem status={completed ? 'completed' : failed ? 'failed' : activeStatus} className="hbdr-task-log-entry" title={<>{summary.transferStartedAt && <time>[{formatLocalDateTime(summary.transferStartedAt)}]</time>}<span>{summary.csi ? 'Scanning and backing up snapshot data.' : 'Scanning and backing up live volume data.'}</span></>}>
    <div className="hbdr-sync-transfer-body">
      <TransferProgress percent={completed ? 100 : percent} active={!completed && !failed && !progressStale} label={completed ? 'Volume data backup completed' : 'Volume data backup progress'} />
      <div className="hbdr-sync-volume-context hbdr-sync-transfer-summary" role="status" title={progressSummary}>{progressSummary}</div>
      {summary.volumes.length > 0 && <details><summary>Volume details</summary>
      {!completed && <div className="hbdr-sync-volume-context">{summary.activity}</div>}
      {summary.lastObservedAt && <div className="hbdr-sync-volume-context">Last observed: {formatLocalDateTime(summary.lastObservedAt)}</div>}
      {summary.volumes.map(volume => <div className="hbdr-sync-volume-row" key={volume.id}>
        <div className="hbdr-sync-volume-heading"><strong className="hbdr-sync-volume-name" title={volume.label}>{volume.label}</strong><span>{volume.state}</span></div>
        <div className="hbdr-sync-volume-context">{volume.context}</div>
        {volume.preparationMessage && <div className="hbdr-sync-volume-context">{volume.preparationMessage}</div>}
        <div className="hbdr-sync-volume-context" title="Processed / total · ~ indicates an estimated total">{dataSize(volume.bytesDone)}{volume.state === 'Completed' ? ` / ${dataSize(volume.bytesDone)}` : volume.knownTotal ? ` / ~${dataSize(volume.totalBytes)}` : ' · Total pending'}</div>
      </div>)}
      </details>}
    </div>
    </TimelineItem>}
    {completed && <TimelineItem status="completed" className="hbdr-task-log-entry" title={<><time>[{formatLocalDateTime(summary.transferCompletedAt || task.completedAt) || '-'}]</time><span>Volume data backup completed.</span></>} />}
    {children}
  </div>;
}
