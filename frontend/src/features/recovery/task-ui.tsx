import { getTask, retryTemporaryCleanup, skipTaskReadiness } from '../../api/tasks';
import { taskStartupPresentation } from './submission-feedback';
import React from 'react';
import { createPortal } from 'react-dom';
import { ConfirmDialog } from '../../components/confirm-dialog';
import { TakeoverLifecyclePanel } from './takeover-lifecycle-panel';
import { takeoverPresentation } from './takeover-lifecycle-model';
import { SYNC_ERROR_CATALOG } from './sync-error-catalog';
import { AlertTriangle, Boxes, Calendar, ClipboardList, Clock, FileCog, Gauge, HardDrive, KeyRound, MoreVertical, Network, RefreshCw, Settings2, User, X } from 'lucide-react';
import { formatLocalDateTime, parseUTCInstant } from '../../lib/date-time';
import type { AppItem, ResourceCategoryKey, ResourceKindSummary, ResourceRef } from '../clusters/types';
import type { ApiRestorePoint, ApiTask, ApiTaskEvent, VolumeProgressInfo } from './types';
import { isActiveTaskStatus, isFailedStatus, taskAbortPending, taskAbortUnconfirmed, taskHasWarning, taskTerminationPresentation } from './task-status';
import { preferTaskSnapshot, transferPercent } from './progress-snapshot';
import { SyncVolumeProgress } from './sync-volume-progress';
import { syncVolumeDisplay } from './sync-volume-model';
import { TransferProgress } from './transfer-progress';
import { backupRestorePointChanges } from './recovery-detail-model';
import { TimelineItem } from './timeline-item';
import { followTimeline } from './timeline-scroll';
import { workloadReadinessEvents, workloadReadinessSnapshot, type WorkloadTimelineEvent } from './workload-readiness';
import { groupTaskEventsByStage, keyTaskEvents, latestVisibleTaskEvent, reachedTaskStages } from './task-stage-model';
export { groupTaskEventsByStage, keyTaskEvents, latestVisibleTaskEvent, reachedTaskStages } from './task-stage-model';

function SkipWorkloadReadinessAction({ task, onTaskChange }: { task: ApiTask; onTaskChange?: (task: ApiTask) => void }) {
  const [confirmOpen, setConfirmOpen] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [requested, setRequested] = React.useState(false);
  const [error, setError] = React.useState('');
  if (requested || task.payload?.skipWaitForWorkloadReady) return null;

  const confirmSkip = async () => {
    setError('');
    setBusy(true);
    try {
      await skipTaskReadiness(task.id);
      setConfirmOpen(false);
      setRequested(true);
      onTaskChange?.({ ...task, payload: { ...task.payload, skipWaitForWorkloadReady: true } });
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Unable to skip workload readiness.');
    } finally {
      setBusy(false);
    }
  };

  return <span className="hbdr-readiness-skip-action">
    <button type="button" onClick={() => { setError(''); setConfirmOpen(true); }}>Skip waiting</button>
    {confirmOpen && createPortal(
      <ConfirmDialog
        open={confirmOpen}
        title="Skip workload readiness check?"
        description="The drill will finish without confirming that the restored workloads are ready."
        confirmLabel="Skip waiting"
        busy={busy}
        onClose={() => setConfirmOpen(false)}
        onConfirm={() => void confirmSkip()}
      >
        {error && <p role="alert" className="text-red-700">{error}</p>}
      </ConfirmDialog>,
      document.body,
    )}
  </span>;
}

export function formatBytes(bytes: number): string {
  if (!bytes) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
  let value = bytes;
  let unitIndex = 0;
  while (value >= 1024 && unitIndex < units.length - 1) {
    value /= 1024;
    unitIndex += 1;
  }
  const decimals = value >= 100 || unitIndex === 0 ? 0 : value >= 10 ? 1 : 2;
  return `${value.toFixed(decimals)} ${units[unitIndex]}`;
}

export function numberFromUnknown(value: unknown): number {
  if (typeof value === 'number' && Number.isFinite(value)) return value;
  if (typeof value === 'string') {
    const parsed = Number(value.trim());
    return Number.isFinite(parsed) ? parsed : 0;
  }
  return 0;
}

export function recordFromUnknown(value: unknown): Record<string, any> {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, any> : {};
}

export function restorePointOriginalSize(point: ApiRestorePoint): { label: string; title: string; bytes: number } {
  const metadata = recordFromUnknown(point.metadata);
  const restorePointSize = recordFromUnknown(metadata.restorePointSize);
  const directSize = recordFromUnknown(metadata.size);
  const velero = recordFromUnknown(metadata.velero);
  const veleroRestorePointSize = recordFromUnknown(velero.restorePointSize);
  const veleroSize = recordFromUnknown(velero.size);
  const size = Object.keys(restorePointSize).length > 0
    ? restorePointSize
    : Object.keys(directSize).length > 0
      ? directSize
      : Object.keys(veleroRestorePointSize).length > 0
        ? veleroRestorePointSize
        : veleroSize;
  const metadataBytes = numberFromUnknown(size.metadataBytes);
  const volumeBytes = numberFromUnknown(size.volumeBytes);
  const uploadedBytes = numberFromUnknown(size.uploadedBytes);
  const uploadedVolumeBytes = numberFromUnknown(size.uploadedVolumeBytes);
  const totalBytes = numberFromUnknown(size.totalBytes) || metadataBytes + volumeBytes || numberFromUnknown(point.sizeBytes);
  const sizeStatus = String(metadata.sizeStatus || velero.sizeStatus || size.sizeStatus || '').trim();

  if (!totalBytes) {
    return { label: 'Unknown', title: 'Total size unavailable', bytes: 0 };
  }

  const label = formatBytes(totalBytes);
  const parts = [
    `Total: ${label}`,
    `Metadata: ${metadataBytes > 0 ? formatBytes(metadataBytes) : 'Unknown'}`,
    `Volume: ${volumeBytes > 0 ? formatBytes(volumeBytes) : 'Unknown'}`,
    uploadedBytes > 0 ? `Uploaded: ${formatBytes(uploadedBytes)}` : '',
    uploadedVolumeBytes > 0 ? `Uploaded volume: ${formatBytes(uploadedVolumeBytes)}` : '',
    sizeStatus ? `Status: ${sizeStatus}` : '',
  ].filter(Boolean);
  return { label, title: parts.join('; '), bytes: totalBytes };
}

export function formatSignedBytes(bytes: number): string {
  if (!bytes) return '0 B';
  const prefix = bytes < 0 ? '-' : '';
  return `${prefix}${formatBytes(Math.abs(bytes))}`;
}

export function restorePointStorageSize(point: ApiRestorePoint): { label: string; title: string; bytes: number } {
  const metadata = recordFromUnknown(point.metadata);
  const increment = recordFromUnknown(metadata.storageIncrementSize);
  const bytes = numberFromUnknown(increment.bytes);
  const planTotalBytes = numberFromUnknown(increment.planTotalBytes);
  const previousTotalBytes = numberFromUnknown(increment.previousTotalBytes);
  const hasPrevious = Boolean(increment.hasPrevious);
  if (!bytes && !planTotalBytes) {
    return { label: 'Unknown', title: 'Storage increment unavailable', bytes: 0 };
  }
  const label = formatSignedBytes(bytes || planTotalBytes);
  const parts = [
    hasPrevious ? `Net change: ${label}` : `Initial stored size: ${label}`,
    planTotalBytes ? `Plan total: ${formatBytes(planTotalBytes)}` : '',
    hasPrevious ? `Previous total: ${formatBytes(previousTotalBytes)}` : '',
  ].filter(Boolean);
  return { label, title: parts.join('; '), bytes: bytes || planTotalBytes };
}

export function formatBytesPerSecond(bytes: number): string {
  if (!bytes || bytes < 0) return '';
  return `${formatBytes(bytes)}/s`;
}

export function formatEta(seconds: number): string {
  if (!seconds || seconds < 1) return '';
  if (seconds < 60) return `${Math.round(seconds)}s left`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m ${Math.round(seconds % 60)}s left`;
  const hours = Math.floor(minutes / 60);
  return `${hours}h ${minutes % 60}m left`;
}

export function formatPercent(value: number): string {
  if (!Number.isFinite(value)) return '0.00';
  return Math.max(0, Math.min(100, value)).toFixed(2);
}

export function latestVolumeProgress(events?: ApiTaskEvent[]): VolumeProgressInfo | null {
  if (!events?.length) return null;
  const ordered = [...events].sort((a, b) => Date.parse(a.createdAt) - Date.parse(b.createdAt));
  for (let index = ordered.length - 1; index >= 0; index -= 1) {
    const progress = ordered[index]?.payload?.velero?.volumeProgress;
    if (!progress || typeof progress !== 'object') continue;
    return {
      operation: typeof progress.operation === 'string' ? progress.operation : undefined,
      bytesDone: Number(progress.bytesDone || 0),
      totalBytes: Number(progress.totalBytes || 0),
	  incrementalBytes: Number(progress.incrementalBytes || 0),
	  incrementalCount: Number(progress.incrementalCount || 0),
      knownTotal: transferPercent(progress) !== undefined,
      allTotalsKnown: Boolean(progress.allTotalsKnown),
      percent: transferPercent(progress) ?? 0,
      speedBytesPerSecond: Number(progress.speedBytesPerSecond || 0),
      etaSeconds: Number(progress.etaSeconds || 0),
      itemCount: Number(progress.itemCount || 0),
      runningCount: Number(progress.runningCount || 0),
      completedCount: Number(progress.completedCount || 0),
      failedCount: Number(progress.failedCount || 0),
    };
  }
  return null;
}

export function taskProgressInfo(task: ApiTask, events?: ApiTaskEvent[]): VolumeProgressInfo | null {
  const persisted = task.payload?.volumeProgress;
  if (persisted && typeof persisted === 'object') {
    const current = latestVolumeProgress([{ id: task.id, taskId: task.id, level: 'info', reason: 'progress', message: '', createdAt: String(task.payload?.lastStatusAt || task.createdAt), payload: { velero: { volumeProgress: persisted } } }]);
    return current;
  }
  const metrics = task.payload?.progressMetrics && typeof task.payload.progressMetrics === 'object'
    ? task.payload.progressMetrics
    : task.payload || {};
  const totalBytes = Number(metrics.totalBytes || 0);
  const syncedBytes = Number(metrics.syncedBytes || 0);
  if (totalBytes > 0) {
    return {
      bytesDone: Math.max(0, syncedBytes),
      totalBytes,
      knownTotal: true,
      allTotalsKnown: true,
      percent: Number(metrics.percent || (syncedBytes > 0 ? (syncedBytes * 100) / totalBytes : 0)),
      speedBytesPerSecond: Number(metrics.speedBytesPerSecond || 0),
      etaSeconds: Number(metrics.etaSeconds || 0),
    };
  }
  if (['succeeded', 'failed', 'canceled', 'cancelled'].includes(task.status)) {
    return null;
  }
  const volume = latestVolumeProgress(events);
  if (!volume || !volume.knownTotal || !volume.allTotalsKnown || volume.totalBytes <= 0) {
    return null;
  }
  return volume;
}

export function hasTaskEventReason(events: ApiTaskEvent[] | undefined, reasons: string[]): boolean {
  if (!events?.length) return false;
  const allowed = new Set(reasons);
  return events.some(event => allowed.has(event.reason));
}

export function latestTaskMessage(events: ApiTaskEvent[] | undefined, fallback: string): string {
  return events?.at(-1)?.message || fallback;
}

export type TaskActivity = {
  label: string;
  transferring: boolean;
};

export function taskCurrentActivity(task: ApiTask, events: ApiTaskEvent[] | undefined): TaskActivity {
  const type = String(task.type || '').toLowerCase();
  const status = String(task.status || '').toLowerCase();
  const recovery = type === 'drill' || type === 'restore' || type === 'takeover';
  const orderedEvents = [...(events || [])].sort((left, right) => {
    const timeOrder = (parseUTCInstant(left.createdAt)?.getTime() || 0) - (parseUTCInstant(right.createdAt)?.getTime() || 0);
    return timeOrder || String(left.id || '').localeCompare(String(right.id || ''));
  });
  const latest = orderedEvents.at(-1);
  const reason = String(latest?.reason || '').toLowerCase();
  const reasons = new Set(orderedEvents.map(event => String(event.reason || '').toLowerCase()));
  const volume = taskProgressInfo(task, orderedEvents);
  const laterWorkflowStage = [...orderedEvents].reverse().find(event =>
    ['finalizing', 'backup_completed', 'restore_completed', 'application_readiness_check_started', 'application_ready', 'completed'].includes(String(event.reason || '').toLowerCase()),
  );
  const transferring = Boolean(
    volume && !laterWorkflowStage && !['finalizing', 'canceling'].includes(status)
      && ['progress', 'backup_progress', 'restore_progress'].includes(reason),
  );

  if (status === 'canceling') return { label: task.payload?.abortRequested ? 'Aborting' : recovery ? 'Canceling recovery' : 'Canceling sync', transferring: false };
  if (status === 'finalizing' || reasons.has('finalizing')) return { label: recovery ? 'Finalizing recovery' : 'Creating restore point', transferring: false };
  // Resolve the furthest confirmed phase, rather than trusting whichever
  // event happened to arrive last. This keeps the label monotonic while live
  // progress events are appended.
  if (reasons.has('application_ready')) return { label: 'Validating recovered application', transferring: false };
  if (reasons.has('application_readiness_check_started')) return { label: 'Waiting for workload readiness', transferring: false };
  if (reasons.has('restore_completed')) return { label: 'Restoring Kubernetes resources', transferring: false };
  if (reasons.has('backup_completed')) return { label: 'Creating restore point', transferring: false };
  if (transferring) return { label: recovery ? 'Restoring persistent volume data' : 'Backing up persistent volume data', transferring: true };
  if (reasons.has('accepted')) return { label: recovery ? 'Preparing target environment' : 'Preparing backup', transferring: false };
  if (reasons.has('dispatched')) return { label: 'Waiting for cluster agent', transferring: false };
  if (reasons.has('storage_preflight_succeeded') || reasons.has('storage_preflight_skipped')) return { label: 'Preparing task dispatch', transferring: false };
  if (reasons.has('storage_preflight_started')) return { label: 'Checking storage readiness', transferring: false };
  if (recovery) return { label: recoveryPreparingMessage(orderedEvents, type).replace(/\.\.\.$/, ''), transferring: false };
  return { label: syncPreparingMessage(orderedEvents).replace(/\.\.\.$/, ''), transferring: false };
}

export function eventRestoreResultErrors(event?: ApiTaskEvent | null): string[] {
  const restoreResults = event?.payload?.velero?.restoreResults || event?.payload?.restoreResults;
  const errors = restoreResults?.errors;
  return Array.isArray(errors) ? errors.map(error => String(error)).filter(Boolean) : [];
}

export function taskFailureDetails(task: ApiTask, events?: ApiTaskEvent[]): string[] {
  const details: string[] = [];
  if (task.errorMessage) details.push(task.errorMessage);
  dataPathFailureDetails(task.payload).forEach(detail => details.push(detail));
  volumeFailureDetails(task.payload).forEach(detail => details.push(detail));
  const seen = new Set(details);
  (events || []).forEach(event => {
    dataPathFailureDetails(event.payload).forEach(detail => {
      if (!seen.has(detail)) {
        details.push(detail);
        seen.add(detail);
      }
    });
    volumeFailureDetails(event.payload).forEach(detail => {
      if (!seen.has(detail)) {
        details.push(detail);
        seen.add(detail);
      }
    });
    eventRestoreResultErrors(event).forEach(error => {
      if (!seen.has(error)) {
        details.push(error);
        seen.add(error);
      }
    });
  });
  if (details.length === 0 && task.errorCode) details.push(task.errorCode);
  return details;
}

function dataPathFailureDetails(payload: any): string[] {
  const velero = recordFromUnknown(payload?.velero) || {};
  const failure = recordFromUnknown(payload?.dataPathFailure) || recordFromUnknown(velero.dataPathFailure) || {};
  return [
    failure.pod ? `Restore data-path Pod: ${failure.pod}` : '',
    failure.node ? `Target node: ${failure.node}` : '',
    failure.logDetail ? `Original Kopia/Velero log: ${failure.logDetail}` : '',
  ].filter(Boolean);
}

export type ErrorMessageDefinition = {
  code: string;
  aliases: string[];
  title: string;
  description: string;
  detail: string;
  match?: (message: string) => boolean;
};

export const ERROR_MESSAGE_CATALOG: ErrorMessageDefinition[] = [
  ...SYNC_ERROR_CATALOG,
  {
    code: '100000',
    aliases: ['TASK_FAILED', 'UNKNOWN_ERROR'],
    title: 'Task failed',
    description: 'The task failed. Open details to review the reported error.',
    detail: 'The platform did not match this failure to a known error type. Review the original error, task events, and technical payload.',
  },
  {
    code: '110001',
    aliases: ['AGENT_OFFLINE', 'DISPATCH_WAITING_AGENT'],
    title: 'Cluster is offline',
    description: 'Reconnecting to source cluster agent. Pending tasks will resume automatically.',
    detail: 'The source cluster agent is not connected to the platform. The task can continue after the WebSocket connection is restored.',
  },
  {
    code: '110002',
    aliases: ['DISPATCH_FAILED'],
    title: 'Task dispatch failed',
    description: 'The platform could not dispatch the task to the cluster agent.',
    detail: 'The platform failed to send the task command to the agent. Check agent connectivity and platform task dispatch events.',
  },
  {
    code: '110003',
    aliases: ['LOCAL_LEDGER_WRITE_FAILED'],
    title: 'Agent state storage is not writable',
    description: 'The cluster agent could not write its local task ledger. Sync cannot start until agent state storage is writable.',
    detail: 'The agent failed to persist task or event state under /var/lib/hypercdr-agent. Check the agent state PVC, storage backend health, mount mode, and node storage status before retrying.',
    match: message => message.includes('/var/lib/hypercdr-agent') && message.includes('read-only file system'),
  },
  {
    code: '120001',
    aliases: ['BACKUP_REPOSITORY_CONNECTION_FAILED'],
    title: 'Backup repository connection failed',
    description: 'The cluster agent could not connect to the backup repository.',
    detail: 'The cluster agent could not connect to the configured backup repository. Check endpoint, credentials, bucket, TLS settings, and network access.',
    match: message => message.includes('backup repository connection'),
  },
  {
    code: '120002',
    aliases: ['KOPIA_REPOSITORY_NOT_INITIALIZED'],
    title: 'Kopia repository is not initialized',
    description: 'Kopia repository is missing or not initialized for this storage location.',
    detail: 'The Kopia repository required for file-system volume backup is missing or not initialized. Reconfigure or retry the BackupStorageLocation for this cluster, then run sync again.',
    match: message => message.includes('repository not initialized in the provided storage'),
  },
  {
    code: '120003',
    aliases: ['STORAGE_PREFLIGHT_FAILED'],
    title: 'Storage preflight failed',
    description: 'The cluster agent could not finish preparing backup storage before the backup or restore started.',
    detail: 'Review the storage error in the task details and the Velero BackupStorageLocation status on the cluster running this task, then retry.',
  },
  {
    code: '120004',
    aliases: ['STORAGE_FAILED'],
    title: 'Storage configuration failed',
    description: 'Backup storage configuration failed for the cluster.',
    detail: 'The cluster could not complete BackupStorageLocation setup. Check Velero namespace resources, repository credentials, and object storage connectivity.',
  },
  {
    code: '120005',
    aliases: ['BSL_UNAVAILABLE'],
    title: 'Backup storage location is unavailable',
    description: 'Velero could not validate the configured BackupStorageLocation.',
    detail: 'Review the displayed reason. Verify the ObjectStore plugin, endpoint, bucket, credentials, TLS trust, and network access, then use the reconfigure icon to retry.',
  },
  {
    code: '130002',
    aliases: ['VOLUME_BACKUP_FAILED', 'BACKUP_FAILED', 'VELERO_BACKUP_FAILED'],
    title: 'Volume data backup failed',
    description: 'One or more persistent volume backups failed during data transfer.',
    detail: 'Velero reported a data path backup failure. Check pod volume backup details, repository state, and volume backup task events.',
    match: message => message.includes('data path backup failed'),
  },
  {
    code: '130003',
    aliases: ['BACKUP_PARTIALLY_FAILED'],
    title: 'Backup partially failed',
    description: 'Velero completed with partial failures. Review task details for affected resources.',
    detail: 'The backup reached a partially failed state. Some resources or volume data may not be protected by this restore point.',
    match: message => message.includes('PartiallyFailed'),
  },
  {
    code: '130004',
    aliases: ['SYNC_FAILED'],
    title: 'Sync failed',
    description: 'The sync task failed before a usable restore point was created.',
    detail: 'The backup or restore point indexing workflow failed. Review Velero backup status, task events, and repository state.',
  },
  {
    code: '130005',
    aliases: ['SYNC_FORCE_STOPPED'],
    title: 'Sync canceled',
    description: 'The sync task was canceled by user.',
    detail: 'The platform requested Velero to delete the running backup. No restore point is created for this canceled sync task.',
  },
  {
    code: '130006',
    aliases: ['SYNC_FORCE_STOP_FAILED', 'BACKUP_CANCEL_DELETE_FAILED', 'BACKUP_CANCEL_SUBMIT_FAILED'],
    title: 'Cancel sync failed',
    description: 'The running sync task could not be canceled.',
    detail: 'The platform could not complete the Velero backup delete request. Check the source cluster agent, Velero DeleteBackupRequest, and Backup CR status.',
  },
  {
    code: 'TASK_ABORTED_BY_USER',
    aliases: [],
    title: 'Aborted by user',
    description: 'The current task was aborted at the user’s request.',
    detail: 'Task execution was stopped. Completed changes were not rolled back. The DR configuration was not removed by this action.',
  },
  {
    code: 'TASK_ABORT_FAILED',
    aliases: ['TASK_ABORT_STOP_FAILED', 'TASK_ABORT_STOP_TIMEOUT', 'TASK_ABORT_TIMEOUT'],
    title: 'Force abort failed',
    description: 'The agent could not confirm that all task operations stopped.',
    detail: 'Check the task’s cluster connectivity and background operation status, then retry Force Abort. Do not assume that the task has stopped.',
  },
  {
    code: 'RESTORE_TEMPORARY_VOLUME_UNAVAILABLE',
    aliases: [],
    title: 'Restore storage unavailable',
    description: 'The target storage cannot provision or attach the temporary restore volume.',
    detail: 'Review the reported Pod, storage class, capacity, and replica scheduling. Free or expand target storage, then retry Drill. Source data is unchanged.',
  },
  {
    code: 'TARGET_CLUSTER_API_UNAVAILABLE',
    aliases: ['TARGET_API_UNAVAILABLE'],
    title: 'Target cluster API unavailable',
    description: 'The target cluster Kubernetes API was temporarily unavailable during restore.',
    detail: 'Check target cluster control-plane health and the last reported volume progress before retrying. Source application and backup data were preserved.',
  },
  {
    code: '140001',
    aliases: ['RESTORE_FAILED', 'RESTORE_SUBMIT_FAILED'],
    title: 'Restore failed',
    description: 'The restore task failed before the target namespace became usable.',
    detail: 'Velero restore failed. Review restore result errors, namespace conflicts, transforms, and target cluster resources.',
  },
  {
    code: '140002',
    aliases: ['DRILL_FAILED'],
    title: 'Drill failed',
    description: 'The drill task failed before validation could complete.',
    detail: 'The drill restore did not complete successfully. Review restore result errors and target namespace resources.',
  },
  {
    code: '140003',
    aliases: ['TAKEOVER_FAILED'],
    title: 'Takeover failed',
    description: 'The takeover task failed before the target namespace became active.',
    detail: 'The takeover restore did not complete successfully. Review restore errors and target cluster readiness before retrying.',
  },
  {
    code: '140004',
    aliases: ['RECOVERY_TASK_FAILED'],
    title: 'Recovery task failed',
    description: 'The recovery task failed. Review task details for the root cause.',
    detail: 'The recovery workflow failed. Review the original error, task events, and technical payload.',
  },
  {
    code: '140005',
    aliases: ['RESTORE_WORKLOAD_IMAGE_PULL_FAILED'],
    title: 'Restored workload image pull failed',
    description: 'A restored Pod cannot start because its container image could not be pulled.',
    detail: 'Verify that the image exists in the configured registry, the restored image reference includes the correct registry port and project, registry CA trust is installed on every target node, and image pull credentials are available.',
  },
  {
    code: '140015',
    aliases: ['RESTORE_WORKLOAD_UNSCHEDULABLE'],
    title: 'Restored workload cannot be scheduled',
    description: 'Kubernetes repeatedly reported the same scheduling conflict for a restored Pod.',
    detail: 'Review the Pod and the scheduler message in Waiting for Workloads. Check target node taints, tolerations, and pod anti-affinity before retrying.',
  },
  {
    code: '140016',
    aliases: ['RESTORE_READINESS_TIMEOUT', 'RESTORE_READINESS_READ_FAILED'],
    title: 'Restored workload readiness could not be confirmed',
    description: 'The restored application did not reach a confirmed ready state.',
    detail: 'Review the last workload status or Kubernetes API error in Waiting for Workloads before retrying.',
  },
  {
    code: '140006',
    aliases: ['RESTORE_VOLUME_DEPENDENCY_MISSING'],
    title: 'Volume restore dependency is missing',
    description: 'Volume data restoration cannot start because a required persistent volume claim is missing.',
    detail: 'Retry the drill with Replace conflict handling after the previous target namespace is fully removed. Verify that the target StorageClass and provisioner are healthy and that the restored PVC is created before the workload Pod starts.',
  },
  {
    code: '140007',
    aliases: ['RESTORE_WORKLOAD_CRASH_LOOP'],
    title: 'Restored workload is crash looping',
    description: 'A restored container repeatedly exited and the application could not become ready.',
    detail: 'Review the restored Pod logs, last container exit reason, restored volume permissions, secrets, configuration, and application startup requirements.',
  },
  {
    code: '140008',
    aliases: ['RESTORE_STALE_STATE_CLEANUP_TIMEOUT'],
    title: 'Previous restore cleanup timed out',
    description: 'The target cluster could not remove stale Velero restore state before starting this recovery.',
    detail: 'Inspect deleting Velero Restore and PodVolumeRestore objects on the target cluster. Resolve stuck finalizers or controllers, confirm the stale objects are removed, and then retry the drill.',
    match: message => message.toLowerCase().includes('timed out waiting for stale restore state to be deleted'),
  },
  {
    code: '140009',
    aliases: ['RESTORE_VOLUME_START_TIMEOUT'],
    title: 'Volume restoration did not start',
    description: 'Persistent volume data restoration did not start within the allowed observation window.',
    detail: 'Check the PodVolumeRestore name and elapsed time in task details. Verify that the restored PVC exists and is Bound, the target StorageClass and Longhorn replicas are healthy, and the workload volume can be mounted on a target node.',
  },
  {
    code: '140010',
    aliases: ['RESTORE_VOLUME_DATA_PATH_FAILED'],
    title: 'Persistent volume restoration failed',
    description: 'Velero could not complete restoration of persistent volume data.',
    detail: 'Check the affected namespace, volume, node and original error below. Resolve target storage or object-storage errors before retrying. This message alone does not establish a Kopia failure.',
  },
  {
    code: '140014',
    aliases: ['RESTORE_VOLUME_EXPOSING_POD_FAILED'],
    title: 'Temporary restore Pod terminated',
    description: 'Volume restoration was canceled after the temporary data-mover Pod became abnormal.',
    detail: 'Inspect the volume and node events below. DetachedUnexpectedly indicates a storage engine interruption: repair the storage engine and node iSCSI service before retrying. For OOMKilled or Evicted, resolve node resource pressure. Pod termination alone does not identify the root cause; do not delete business volumes.',
    match: message => message.toLowerCase().includes('exposing pod') && message.toLowerCase().includes('abnormal'),
  },
  {
    code: '140011',
    aliases: ['RESTORE_VOLUME_FILESYSTEM_READ_ONLY'],
    title: 'Target volume filesystem is read-only',
    description: 'Persistent volume restoration stopped because the target filesystem became read-only.',
    detail: 'Inspect and repair the target Longhorn volume and filesystem, or remove the failed Drill target and allow HyperCDR to create a clean writable volume before retrying.',
    match: message => message.toLowerCase().includes('read-only file system'),
  },
  {
    code: '140012',
    aliases: ['RESTORE_VOLUME_PROGRESS_STALLED', 'RESTORE_VELERO_STALLED'],
    title: 'Persistent volume restoration stalled',
    description: 'Persistent volume restoration stopped making progress while Velero still reported the Restore as running.',
    detail: 'Check the PodVolumeRestore and its hosting Pod, target storage health, Kubernetes API and etcd availability, and Kopia/Velero logs before retrying.',
  },
  {
    code: '140013',
    aliases: ['RESTORE_WORKLOAD_VOLUME_MOUNT_FAILED'],
    title: 'Restored volume could not be mounted',
    description: 'The restored workload could not mount its persistent volume during readiness validation.',
    detail: 'Inspect the target PVC, Longhorn volume attachment and filesystem error. Repair or recreate the target volume, then retry the Drill.',
  },
];

export const ERROR_MESSAGE_BY_CODE = new Map(ERROR_MESSAGE_CATALOG.map(item => [item.code, item]));

export const ERROR_CODE_BY_ALIAS = new Map(ERROR_MESSAGE_CATALOG.flatMap(item => item.aliases.map(alias => [alias, item.code] as const)));

export function taskFailureText(task: ApiTask, events?: ApiTaskEvent[]): string {
  const details = taskFailureDetails(task, events);
  return details.length > 0 ? summarizeTaskFailure(details[0]) : 'View details';
}

function storagePreflightDiagnostic(code: string, evidence: string) {
  if (code !== '120003') return undefined;
  if (/DNS lookup failed|lookup [^\s]+.*(?:no such host|server misbehaving|timeout)/i.test(evidence)) {
    const host = evidence.match(/DNS lookup failed for ([a-z0-9.-]+?)(?=\.\s|\.$|\s|$)|\blookup ([a-z0-9.-]+)(?=\s|:)/i);
    const endpoint = host?.[1] || host?.[2];
    return {
      title: 'Object storage DNS lookup failed',
      description: endpoint ? `Velero could not resolve ${endpoint} using cluster DNS.` : 'Velero could not resolve the object storage endpoint using cluster DNS.',
      solution: 'Retry the task. If the error recurs, check resolution of the bucket hostname from the Velero Pod and verify cluster DNS and its upstream resolvers.',
    };
  }
  if (/TLS verification|x509:|tls:/i.test(evidence)) return {
    title: 'Object storage TLS connection failed',
    description: 'Velero could not establish a trusted TLS connection to object storage.',
    solution: 'Check the endpoint hostname, certificate validity and trusted CA from the Velero Pod, then retry.',
  };
  if (/NoSuchBucket/i.test(evidence)) return {
    title: 'Object storage bucket was not found',
    description: 'The object storage service reported that the configured bucket does not exist.',
    solution: 'Verify the bucket name, endpoint and region in the repository configuration, then retry.',
  };
  if (/AccessDenied|InvalidAccessKeyId|SignatureDoesNotMatch|HTTP 40[13]/i.test(evidence)) return {
    title: 'Object storage rejected the request',
    description: 'The object storage service rejected the storage validation request.',
    solution: 'Check the specific provider error below. Verify the access key, endpoint and signing region or the bucket policy and list permission, then retry.',
  };
  if (/Could not connect to the object storage endpoint|object storage request timed out/i.test(evidence)) return {
    title: 'Object storage connection failed',
    description: 'Velero could not complete the request to the object storage endpoint.',
    solution: 'Verify connectivity from the Velero Pod to the endpoint port, including outbound firewall and network policy, then retry.',
  };
  return undefined;
}

export function taskFailureSummary(task: ApiTask, events?: ApiTaskEvent[]): { code: string; title: string; description: string; fullText: string } {
  const details = taskFailureDetails(task, events);
  const firstDetail = details[0] || task.errorMessage || task.errorCode || 'Task failed';
  const code = resolveErrorCode(task.errorCode, firstDetail);
  const definition = errorMessageDefinition(code);
  const diagnostic = storagePreflightDiagnostic(code, [task.errorMessage, ...details].join(' '));
  const taskLabel = taskDetailLabel(task.type);
  const unmatched = code === '100000';
  const originalCode = String(task.errorCode || '').trim();
  const termination = taskTerminationPresentation(task);
  const fullText = [
    originalCode && !/^\d{6}$/.test(originalCode) ? `Original error code: ${originalCode}` : '',
    definition.detail,
    ...(details.length > 0 ? details : [firstDetail]),
  ].filter(Boolean).join('\n');
  return {
    code,
    title: termination?.title || diagnostic?.title || (unmatched ? `${taskLabel} failed` : definition.title),
    description: termination?.detail || diagnostic?.description || (unmatched
      ? `The ${taskLabel.toLowerCase()} task failed. Open details to review the reported cause.`
      : definition.description),
    fullText,
  };
}

export function normalizeErrorCode(code?: string): string {
  const raw = String(code || '').trim();
  if (ERROR_MESSAGE_BY_CODE.has(raw)) return raw;
  if (/^\d{6}$/.test(raw)) return raw;
  const normalized = raw.replace(/[^a-zA-Z0-9_:-]+/g, '_').replace(/^_+|_+$/g, '').toUpperCase();
  const mapped = ERROR_CODE_BY_ALIAS.get(normalized);
  return mapped || '100000';
}

export function resolveErrorCode(rawCode: string | undefined, message: string): string {
  const normalized = normalizeErrorCode(rawCode);
  if (SYNC_ERROR_CATALOG.some(item => item.code === normalized)) return normalized;
  const matched = ERROR_MESSAGE_CATALOG.find(item => item.match?.(message));
  if (matched) return matched.code;
  if (rawCode && normalized !== '100000') return normalized;
  return normalized;
}

export function errorMessageDefinition(code: string): ErrorMessageDefinition {
  return ERROR_MESSAGE_BY_CODE.get(code) || ERROR_MESSAGE_BY_CODE.get('100000')!;
}

export function volumeFailureDetails(payload: any): string[] {
  const velero = recordFromUnknown(payload?.velero) || {};
  const volumeProgress = recordFromUnknown(payload?.volumeProgress) || recordFromUnknown(velero.volumeProgress) || {};
  const items = Array.isArray(volumeProgress.items) ? volumeProgress.items : [];
  return items
    .map(item => {
      const record = recordFromUnknown(item) || {};
      const message = String(record.message || '').trim();
      if (!message) return '';
      const name = String(record.name || '').trim();
      const phase = String(record.phase || '').trim();
      const prefix = ['Volume operation', name, phase].filter(Boolean).join(' ');
      const context = ['namespace', 'volume', 'pod', 'node']
        .map(field => record[field] ? `${field}: ${String(record[field])}` : '')
        .filter(Boolean);
      const diagnostics = Array.isArray(record.diagnostics) ? record.diagnostics.filter(value => typeof value === 'string') : [];
      return [`${prefix}: ${humanizeBackupFailureMessage(message)}`, ...context, ...diagnostics].join(' · ');
    })
    .filter(Boolean);
}

export function humanizeBackupFailureMessage(message: string): string {
  if (message.includes('repository not initialized in the provided storage')) {
    return `${message}. Kopia repository is missing or not initialized. Reconfigure or retry the BackupStorageLocation for this cluster, then run sync again. If the object storage kopia directory was deleted manually, the repository must be initialized again first.`;
  }
  return message;
}

export function summarizeTaskFailure(message: string): string {
  if (!message) return 'View details';
  if (message.includes('repository not initialized in the provided storage')) return 'Kopia repository is not initialized';
  if (message.includes('backup repository connection')) return 'Backup repository connection failed';
  if (message.includes('data path backup failed')) return 'Volume data backup failed';
  if (message.includes('PartiallyFailed')) return 'Backup partially failed';
  if (message.length > 96) return `${message.slice(0, 93).trim()}...`;
  return message;
}

export function TaskErrorStatus({
  code,
  title,
  description,
  detail,
  onClick,
}: {
  code?: string;
  title: string;
  description?: string;
  detail?: string;
  onClick?: (event: React.MouseEvent<HTMLElement>) => void;
}) {
  const errorCode = normalizeErrorCode(code);
  const stopTableEvent = (event: React.SyntheticEvent<HTMLElement>) => {
    event.stopPropagation();
  };
  const content = (
    <span className="hbdr-dr-task-error-title">
      <strong><b>[{errorCode}]</b> {title}</strong>
    </span>
  );
  if (onClick) {
    return (
      <button
        type="button"
        className="hbdr-dr-task-error"
        onPointerDown={stopTableEvent}
        onMouseDown={stopTableEvent}
        onClick={event => {
          event.stopPropagation();
          onClick(event);
        }}
      >
        {content}
      </button>
    );
  }
  return (
    <span className="hbdr-dr-task-error">
      {content}
    </span>
  );
}

export function TaskErrorDetailBlock({
  failure,
  details,
  onRetry,
}: {
  failure: { code: string; title: string; description: string; fullText: string };
  details?: string[];
  onRetry?: () => void;
}) {
  const fullDetails = details && details.length > 0 ? details : failure.fullText ? [failure.fullText] : [];
  const definition = errorMessageDefinition(failure.code);
  const possibleCause = productTaskMessage(fullDetails[0] || failure.description || 'No specific cause was reported.');
  const solution = storagePreflightDiagnostic(failure.code, [failure.description, ...fullDetails].join(' '))?.solution
    || taskFailureSolution(failure.code, fullDetails, definition.detail);
  const unconfirmed = failure.code === 'TASK_ABORT_FAILED' && failure.title === 'Abort not confirmed';
  return (
    <div className={`hbdr-task-detail-error${unconfirmed ? ' is-warning' : ''}`}>
      <header>
        <small>{unconfirmed ? 'Termination status' : 'Error summary'}</small>
        <strong>[{failure.code}] {failure.title}</strong>
        <span>{productTaskMessage(failure.description)}</span>
      </header>
      <div className="hbdr-task-detail-error-sections">
        <section>
          <b>Possible cause</b>
          <p>{possibleCause}</p>
        </section>
        <section>
          <b>Solution</b>
          <p>{solution}</p>
        </section>
        <section>
          <b>Technical details</b>
          {fullDetails.length > 0 ? (
            fullDetails.map((detail, index) => <p key={`${index}-${detail}`}>{detail}</p>)
          ) : (
            <p>No detailed error was reported by the task.</p>
          )}
        </section>
      </div>
      {onRetry && <div className="hbdr-task-detail-error-actions"><button type="button" onClick={onRetry}><RefreshCw size={13} />Retry recovery</button></div>}
    </div>
  );
}

function taskFailureSolution(code: string, details: string[], fallback: string): string {
  const evidence = details.join(' ').toLowerCase();
  if (code === '140005') {
    if (/timeout|timed out|i\/o timeout|connection refused|no route|dial tcp/.test(evidence)) {
      return 'Verify outbound DNS and TCP 443 access from every target worker node to the registry shown in the technical details. If direct access is blocked, map the image to an internal registry in Advanced options and retry.';
    }
    if (/unauthorized|authentication required|denied|pull access/.test(evidence)) {
      return 'Create or copy an imagePullSecret in the target namespace, attach it to the restored ServiceAccount or Pod template, verify registry permission, and retry.';
    }
    if (/not found|manifest unknown/.test(evidence)) {
      return 'Confirm that the exact repository and tag or digest exists. Map it to an available target-registry image in Advanced options, then retry.';
    }
  }
  if (code === '140011') {
    return 'Inspect the target Longhorn volume and run an appropriate filesystem repair while it is safely detached, or remove the failed Drill target so HyperCDR can create a clean writable volume. Confirm the volume is writable before retrying.';
  }
  if (code === '140010' || code === '140012') {
    return 'Inspect the DataDownload or PodVolumeRestore, its hosting Pod and storage events. Verify target storage health, object-storage connectivity and Kubernetes API availability, then retry after resolving the reported error.';
  }
  if (code === '140013') {
    return 'Inspect the PVC and Longhorn attachment on the target node. Repair the filesystem or recreate the failed Drill volume, confirm it mounts read-write, and retry.';
  }
  return productTaskMessage(fallback);
}

function ProtectionCleanupTimeline({ task, events }: { task: ApiTask; events: ApiTaskEvent[] }) {
  const failed = isFailedStatus(task.status);
  const succeeded = task.status === 'succeeded';
  const finalizing = Boolean(task.payload?.cleanupAgentCompleted);
  const preparing = !formatLocalDateTime(task.acceptedAt) && !formatLocalDateTime(task.startedAt) && !finalizing && !succeeded;
  const preparationReasons = new Set(['protection_cleanup_requested', 'requested', 'queued', 'dispatched', 'accepted', 'started']);
  const preparation = events.filter(event => preparationReasons.has(event.reason));
  const finalization = events.filter(event => ['cleanup_finalizing', 'PROTECTION_CLEANUP_PLATFORM_FAILED'].includes(event.reason));
  const resources = events.filter(event => !preparation.includes(event) && !finalization.includes(event) && event.reason !== 'finalizing');
  return (
    <div className="hbdr-task-stage-groups" aria-label="Cleanup stages" aria-live="polite">
      <TimelineItem title="Preparing Cleanup" status={preparing ? failed ? 'failed' : 'in_progress' : 'completed'} className="hbdr-task-stage-group">
        {preparation.length > 0 && <div className="hbdr-task-detail-events" aria-label="Cleanup preparation events">
          {preparation.map(event => <TaskStageEvent key={event.id} event={event} current={false} />)}
        </div>}
      </TimelineItem>
      {(!preparing || resources.length > 0) && (
        <TimelineItem title="Cleaning Up Resources" status={finalizing || succeeded ? 'completed' : failed ? 'failed' : 'in_progress'} className="hbdr-task-stage-group">
          {resources.length > 0 && <div className="hbdr-task-detail-events" aria-label="Resource cleanup events">
            {resources.map(event => {
              const result = event.payload?.velero;
              const prefix = typeof result?.prefix === 'string' && typeof result?.deletedObjects === 'number' ? result.prefix : '';
              if (!prefix) return <TaskStageEvent key={event.id} event={event} current={false} />;
              const [category, name] = prefix.split('/').filter(Boolean).slice(-2);
              const label = category === 'restores' ? 'restore' : category === 'kopia' ? 'Kopia' : category === 'backups' ? 'backup' : 'storage';
              const count = result.deletedObjects;
              const summary = `Deleted ${count} ${label} ${count === 1 ? 'object' : 'objects'} · ${name}`;
              return <TaskStageEvent key={event.id} event={event} current={false} summary={summary} technicalDetail={prefix} />;
            })}
          </div>}
        </TimelineItem>
      )}
      {finalizing && (
        <TimelineItem title="Finalizing Cleanup" status={succeeded ? 'completed' : failed ? 'failed' : 'in_progress'} className="hbdr-task-stage-group">
          {finalization.length > 0 ? <div className="hbdr-task-detail-events" aria-label="Cleanup finalization events">
            {finalization.map(event => <TaskStageEvent key={event.id} event={event} current={!failed && !succeeded}
              summary={succeeded && event.reason === 'cleanup_finalizing' ? 'Historical tasks and protection plan records deleted.' : undefined} />)}
          </div> : <p className="hbdr-task-detail-empty">Waiting for resource cleanup to finish across the plan.</p>}
        </TimelineItem>
      )}
    </div>
  );
}

export function TaskProcessTimeline({ task, events, onTaskChange, progressStale = false }: { task: ApiTask; events: ApiTaskEvent[]; onTaskChange?: (task: ApiTask) => void; progressStale?: boolean }) {
  const timelineRef = React.useRef<HTMLDivElement>(null);
  React.useEffect(() => {
    if (timelineRef.current) return followTimeline(timelineRef.current);
  }, [task.id]);
  if (task.type === 'protection-cleanup' && !['drill', 'takeover'].includes(task.payload?.cleanupMode)) {
    return <div className="hbdr-task-detail-section" ref={timelineRef}><ProtectionCleanupTimeline task={task} events={events} /></div>;
  }
  const terminal = !isActiveTaskStatus(task.status);
  const abortPending = taskAbortPending(task);
  const abortUnconfirmed = taskAbortUnconfirmed(task);
  const aborting = abortPending || abortUnconfirmed;
  const termination = taskTerminationPresentation(task);
  const visibleEvents = keyTaskEvents(events.filter(event => !event.taskId || event.taskId === task.id));
  const stageGroups = groupTaskEventsByStage(task, visibleEvents);
  const reachedStages = reachedTaskStages(stageGroups);
  const transferStage = ['drill', 'restore', 'takeover'].includes(task.type) ? 'restoring_data' : 'backing_up_data';
  const transferStatus = stageGroups.find(stage => stage.id === transferStage)?.status;
  const transferCompleted = transferStatus === 'completed';
  const backupEnded = transferCompleted || (terminal && transferStatus === 'failed');
  const showCleanup = task.type === 'backup' && (backupEnded || terminal)
    && Boolean(task.payload?.temporaryCleanup || task.payload?.dataProtectionMode === 'snapshot-crash-consistent');
  const renderedStages = showCleanup
    ? stageGroups.filter(stage => stage.id === 'backing_up_data' || reachedStages.includes(stage))
    : reachedStages;
  const transferActive = !terminal && !aborting && !progressStale && stageGroups.find(stage => stage.id === transferStage)?.status === 'in_progress';
  let transferProgress = taskProgressInfo(task, events) || latestVolumeProgress(events);
  if (transferCompleted && !transferProgress?.knownTotal) {
    const completedEvents = events.filter(event => {
      const progress = event.payload?.velero?.volumeProgress;
      return progress && transferPercent(progress) === 100;
    });
    transferProgress = latestVolumeProgress(completedEvents) || transferProgress;
  }
  const workloadEvents = workloadReadinessEvents(task, events);
  return (
    <div className="hbdr-task-detail-section" ref={timelineRef}>
      {aborting && <div className="hbdr-recovery-preflight-warning" role="status">
        <strong>{termination?.title}</strong>
        <p>{termination?.detail}</p>
      </div>}
      <div className="hbdr-task-stage-groups" aria-label="Task stages" aria-live="polite">
        {renderedStages.map(stage => {
          const cleanupNode = showCleanup && stage.id === 'backing_up_data';
          const stageEvents = stage.events.filter(event => !(stage.id === 'backing_up_data' && ['progress', 'backup_progress'].includes(event.reason) && event.level !== 'error' && event.level !== 'warning' && event.level !== 'warn' && event.payload?.velero?.volumeProgress));
          const volumeTimeline = stage.id === 'backing_up_data' && stage.status !== 'not_started';
          const eventNodes = stageEvents.map(event => (
            <TaskStageEvent key={event.id} event={event}
              summary={task.type === 'storage-sync' && event.reason === 'finalizing' ? 'Finalizing backup storage setup.' : undefined}
              current={!terminal && !aborting && !progressStale && event.id === stage.currentEventId} />
          ));
          const cleanup = cleanupNode && <TemporaryCleanupStage key={task.id} task={task} awaitingReport={backupEnded} />;
          const readinessStage = stage.id === 'waiting_for_workloads';
          const readinessSkipped = readinessStage && task.type === 'drill' && String(task.payload?.readinessStage || '').toLowerCase() === 'skipped';
          const canSkipReadiness = readinessStage && !terminal && !aborting && task.type === 'drill'
            && String(task.payload?.readinessStage || '').toLowerCase() === 'started';
          const title = task.type === 'takeover' ? stage.name.replace(/Drill/gi, 'Restore') : stage.name;
          return (
          <TimelineItem
            key={stage.id}
            status={stage.status === 'in_progress' ? aborting ? 'warning' : progressStale ? 'waiting' : stage.status : stage.status}
            title={<>{title}{canSkipReadiness && <SkipWorkloadReadinessAction key={task.id} task={task} onTaskChange={onTaskChange} />}</>}
            className="hbdr-task-stage-group"
          >
            {volumeTimeline && <SyncVolumeProgress task={task} events={events} completed={transferCompleted} progressStale={progressStale}>
              {eventNodes}
              {cleanup}
            </SyncVolumeProgress>}
            {stage.id === transferStage && stage.status !== 'not_started' && transferStage !== 'backing_up_data' && !aborting && (
              <div className="hbdr-task-status-detail hbdr-task-log-progress" role="status" aria-live="polite">
                <TransferProgress percent={transferCompleted ? 100 : transferProgress?.knownTotal ? transferProgress.percent : undefined} label="Volume data restore progress" active={transferActive} />
                <span>{progressStale && !transferCompleted ? 'Last reported progress. ' : !transferActive && !transferCompleted ? 'Data restoration stopped. ' : ''}{transferProgress?.knownTotal ? `${formatPercent(transferProgress.percent)}% · ${formatBytes(transferProgress.bytesDone)} / ${formatBytes(transferProgress.totalBytes)}${transferActive && transferProgress.speedBytesPerSecond > 0 ? ` · ${formatBytesPerSecond(transferProgress.speedBytesPerSecond)}` : ''}` : transferCompleted ? 'Data transfer completed.' : transferActive ? 'Determining transfer size…' : 'Total size was not determined.'}</span>
              </div>
            )}
            {readinessSkipped && <div className="hbdr-task-status-detail">Workload readiness check skipped.</div>}
            {stage.id === 'waiting_for_workloads' && workloadEvents.length > 0 && <div className="hbdr-task-detail-events" aria-label="Workload readiness events">
              {workloadEvents.map(event => <WorkloadReadinessEvent key={event.id} event={event} />)}
              {stage.status === 'failed' && <WorkloadReadinessEvent event={{ id: 'readiness-failed', at: task.completedAt || stage.events.at(-1)?.createdAt || '', status: 'failed', summary: /TIMEOUT/.test(task.errorCode || '') ? 'Timed out waiting for workloads to become ready.' : 'Workload readiness check failed.', detail: task.errorMessage || stage.events.find(event => event.level === 'error')?.message || 'See the final task result for diagnostic details.' }} />}
            </div>}
            {!volumeTimeline && (stageEvents.length > 0 || cleanupNode) && !(stage.id === 'waiting_for_workloads' && workloadEvents.length > 0) && (
              <div className="hbdr-task-detail-events" aria-label={`${stage.name} events`}>
                {eventNodes}
                {cleanup}
              </div>
            )}
          </TimelineItem>
          );
        })}
        {task.type === 'takeover' && task.status === 'succeeded' && <>
          <TakeoverLifecyclePanel key={task.id} task={task} timeline onTaskChange={onTaskChange} />
        </>}
        {renderedStages.length === 0 && <p className="hbdr-task-detail-empty">Waiting for task events...</p>}
      </div>
    </div>
  );
}

function WorkloadReadinessEvent({ event }: { event: WorkloadTimelineEvent }) {
  const imageAddress = event.image && <div className="hbdr-task-image-address"><code title={event.image}>{event.image}</code></div>;
  return <TimelineItem status={event.status} title={<><time>[{formatLocalDateTime(event.at) || '-'}]</time><span>{event.summary}{event.count && event.count > 1 ? ` (${event.count} occurrences)` : ''}</span></>} className="hbdr-task-log-entry">
    {imageAddress}
    {event.detail && ['warning', 'failed'].includes(event.status) && <details className="hbdr-task-log-detail"><summary>Error details</summary><p>{event.detail}</p>{event.count && event.count > 1 && event.lastAt && <p>Last observed: {formatLocalDateTime(event.lastAt)}</p>}</details>}
  </TimelineItem>;
}

function TaskStageEvent({ event, current, summary, technicalDetail }: { event: ApiTaskEvent; current: boolean; summary?: string; technicalDetail?: string }) {
  const errors = eventRestoreResultErrors(event);
  const presentation = taskEventPresentation(event);
  const level = String(event.level || '').toLowerCase();
  const pointState = level === 'error' || errors.length > 0
    ? 'failed'
    : level === 'warning' || level === 'warn'
      ? 'warning'
      : current
        ? 'in_progress'
        : 'completed';
  return (
    <TimelineItem
      status={pointState}
      title={<><time>[{formatLocalDateTime(event.createdAt) || '-'}]</time><span>{summary ?? presentation.summary}</span></>}
      className="hbdr-task-log-entry"
    >
      {presentation.detail && <p className="hbdr-task-log-detail">{presentation.detail}</p>}
      {technicalDetail && <details className="hbdr-task-log-detail"><summary>Object storage path</summary><p className="break-all"><code>{technicalDetail}</code></p></details>}
      {errors.length > 0 && <ul>{errors.map((error, index) => <li key={`${index}-${error}`}>{error}</li>)}</ul>}
    </TimelineItem>
  );
}

export function latestVisibleTaskEventMessage(events: ApiTaskEvent[] | undefined): string {
  const event = latestVisibleTaskEvent(events);
  return event ? taskProcessEventMessage(event) : 'Waiting for task events...';
}

export type TaskStatusDisplay = {
  stage: string;
  detail: string;
  progress?: number;
  dataTransfer: boolean;
  warning?: boolean;
};

/** Stable two-line status model: stage title on line one, event/data on line two. */
export function taskStatusDisplay(task: ApiTask, events: ApiTaskEvent[]): TaskStatusDisplay {
	const termination = taskTerminationPresentation(task);
	if (termination) {
		return { stage: termination.title, detail: termination.detail, dataTransfer: false, warning: termination.warning };
	}
	const takeover = takeoverPresentation(task);
	if (takeover && !isActiveTaskStatus(task.status)) return { stage: takeover.label, detail: takeover.detail, dataTransfer: false };
	const startup = taskStartupPresentation(task, events);
	if (startup) return startup;
	if (task.type === 'backup' && task.status === 'queued' && !(Date.parse(task.dispatchedAt || '') > 0) && !(Date.parse(task.startedAt || '') > 0)) {
		return { stage: 'Queued', detail: 'Waiting for cluster capacity, configuration, or agent availability.', dataTransfer: false };
	}
  if (task.status === 'canceling' && task.payload?.abortRequested) {
    return { stage: 'Aborting', detail: task.errorMessage || 'Waiting for the agent to stop task execution.', dataTransfer: false };
  }
  if (task.type === 'backup' && task.status === 'finalizing' && ['data_ready', 'deleting_old_point'].includes(String(task.payload?.quotaStage || ''))) {
    return { stage: 'Creating Restore Point', detail: task.errorMessage || 'Backup data is ready. Replacing an old restore point to release quota.', dataTransfer: false };
  }
  const visible = keyTaskEvents(events.filter(event => !event.taskId || event.taskId === task.id));
  const groups = groupTaskEventsByStage(task, visible);
  // Persisted recoveryStages are authoritative. Event reasons such as
  // `progress` are intentionally generic and can otherwise keep selecting the
  // completed data-transfer stage after readiness validation has started.
  const current = groups.find(group => group.status === 'failed') || groups.find(group => group.currentEventId && group.status === 'in_progress') || [...groups].reverse().find(group => group.status === 'in_progress') || groups.find(group => group.currentEventId);
  const latest = latestVisibleTaskEvent(visible);
  const fallback = current?.id === 'waiting_for_workloads'
    ? workloadReadinessSnapshot(task, events)?.summary || 'Waiting for restored workloads and pods to become ready.'
    : latest ? taskEventPresentation(latest).summary : 'Waiting for task events...';
  const recovery = ['drill', 'restore', 'takeover'].includes(String(task.type || '').toLowerCase());
  const dataStage = recovery ? 'restoring_data' : 'backing_up_data';
  const dataTransfer = current?.id === dataStage;
  if (task.type === 'backup' && dataTransfer) {
    const summary = syncVolumeDisplay(task, events);
    return {
      stage: summary.showTransfer ? 'Backing Up Data' : 'Discovering volume data',
      detail: !summary.showTransfer ? `Volumes discovered: ${summary.volumes.length}`
        : summary.percent !== undefined ? `${formatBytes(summary.bytesDone)} / ${formatBytes(summary.totalBytes)}${summary.speedBytesPerSecond > 0 ? ` · ${formatBytesPerSecond(summary.speedBytesPerSecond)}` : ''} · Estimated`
        : `${summary.bytesDone > 0 ? `Processed ${formatBytes(summary.bytesDone)}` : 'Waiting for byte counts'} · Completed ${summary.completed}/${summary.volumes.length} · ${summary.activity}`,
      progress: summary.showTransfer ? summary.percent : undefined,
      dataTransfer: summary.showTransfer,
    };
  }
  const progress = dataTransfer ? taskProgressInfo(task, visible) : null;
  const detail = dataTransfer && progress?.knownTotal && progress.totalBytes > 0
    ? `${formatBytes(progress.bytesDone)} / ${formatBytes(progress.totalBytes)}${progress.speedBytesPerSecond > 0 ? ` · ${formatBytesPerSecond(progress.speedBytesPerSecond)}` : ''}`
    : fallback;
  return {
    stage: current?.name || (recovery ? 'Preparing Restore' : 'Preparing Backup'),
    detail,
    progress: dataTransfer
      ? (progress?.knownTotal ? Math.max(0, Math.min(100, progress.percent)) : undefined)
      : undefined,
    dataTransfer,
  };
}

export function taskProcessEventMessage(event: ApiTaskEvent): string {
  const message = String(event.message || '').trim();
  const messages: Record<string, string> = {
    storage_preflight_started: 'Storage readiness check started.',
    storage_preflight_succeeded: 'Storage readiness check completed successfully.',
    storage_preflight_skipped: message || 'Storage is already configured; readiness check skipped.',
    dispatched: 'Task was dispatched to the cluster agent.',
    accepted: 'Cluster agent accepted the task and started processing.',
    progress: message || 'Task is in progress.',
    backup_progress: 'Persistent volume data backup is in progress.',
    restore_progress: 'Persistent volume data restoration is in progress.',
    finalizing: 'Data transfer completed; final task records are being prepared.',
    backup_completed: 'Backup and restore point creation completed successfully.',
    restore_completed: 'Resource and volume data restoration completed successfully.',
    application_readiness_check_started: 'Restored application readiness validation started.',
    application_ready: 'Restored application readiness validation completed successfully.',
    completed: message || 'Task completed successfully.',
  };
  const fallback = /[\u3400-\u9fff]/.test(message)
    ? `${String(event.reason || 'Task event').replace(/[._]/g, ' ')}.`
    : message;
  return productTaskMessage(messages[event.reason] || fallback || `${String(event.reason || 'Task event').replace(/[._]/g, ' ')}.`);
}

export function taskEventPresentation(event: ApiTaskEvent): { summary: string; detail: string } {
  const payload = recordFromUnknown(event.payload);
  const summary = productTaskMessage(String(payload.summary || '').trim()) || taskProcessEventMessage(event);
  const rawDetail = payload.detail;
  if (typeof rawDetail === 'string' && rawDetail.trim()) return { summary, detail: rawDetail.trim() };
  if (rawDetail && typeof rawDetail === 'object') {
    const detail = Object.entries(rawDetail as Record<string, unknown>)
      .map(([key, value]) => `${key.replace(/([A-Z])/g, ' $1').replace(/^./, char => char.toUpperCase())}: ${typeof value === 'string' ? value : JSON.stringify(value)}`)
      .filter(Boolean).join('\n');
    if (detail) return { summary, detail };
  }
  const errors = eventRestoreResultErrors(event);
  return { summary, detail: errors.join('\n') };
}

export function productTaskMessage(message: string): string {
  const cleaned = String(message || '')
    .replace(/\bHyperCDR Agent\s+/gi, '')
    .replace(/\bVelero\s+/gi, '')
    .trim();
  return cleaned ? cleaned.charAt(0).toUpperCase() + cleaned.slice(1) : cleaned;
}

const pendingTemporaryCleanup = { status: 'pending' };

function TemporaryCleanupStage({ task, awaitingReport }: { task: ApiTask; awaitingReport: boolean }) {
  const [retrying, setRetrying] = React.useState(false);
  const [retryError, setRetryError] = React.useState('');
  const [submitted, setSubmitted] = React.useState(false);
  const [latest, setLatest] = React.useState<ApiTask>();
  const observed = (latest?.id === task.id ? preferTaskSnapshot(task, latest) : task).payload?.temporaryCleanup;
  const cleanup = observed || (awaitingReport && task.payload?.dataProtectionMode === 'snapshot-crash-consistent' ? pendingTemporaryCleanup : undefined);

  React.useEffect(() => {
    if (task.type !== 'backup' || !cleanup || cleanup.status === 'completed') return;
    let active = true;
    const timer = window.setInterval(() => {
      void getTask(task.id).then(result => {
        if (active) setLatest(result);
      }).catch(() => undefined);
    }, 5000);
    return () => { active = false; window.clearInterval(timer); };
  }, [task.id, task.type, cleanup?.status]);

  if (task.type !== 'backup' || !cleanup) return null;

  if (!['waiting', 'pending', 'failed', 'completed'].includes(cleanup.status)) return null;

  const stageStatus = cleanup.status === 'completed' ? 'completed' : cleanup.status === 'failed' ? 'warning' : 'waiting';
  const remaining: { upload: string; detail?: string; status?: string }[] = Array.isArray(cleanup.remaining) ? cleanup.remaining : [];
  const failures = remaining.filter(item => item.status === 'failed');
  return <TimelineItem title="Temporary resource cleanup" status={stageStatus} className="hbdr-task-log-entry">
    {cleanup.status === 'failed' && (
      <>
      <p role="alert">Automatic cleanup of temporary resources failed.</p>
      <button type="button" disabled={retrying} onClick={async () => {
        setRetrying(true);
        setSubmitted(false);
        setRetryError('');
        try {
          await retryTemporaryCleanup(task.id);
          setSubmitted(true);
        } catch (error) {
          setRetryError(error instanceof Error ? error.message : 'Unable to request cleanup retry.');
        } finally {
          setRetrying(false);
        }
      }}>{retrying ? 'Submitting…' : 'Retry cleanup'}</button>
      </>
    )}
    {retryError && <p role="alert">{retryError}</p>}
    {submitted && cleanup.status !== 'completed' && <p role="status">Retry requested. Waiting for the cluster to report the cleanup result.</p>}
    {failures.length > 0 && (
      <ul className="hbdr-task-detail-events" aria-label="Resources that could not be cleaned up">
        {failures.map(item => <li key={item.upload}>{item.detail || item.upload}</li>)}
      </ul>
    )}
  </TimelineItem>;
}

export function TaskFinalResult({ task, events }: { task: ApiTask; events: ApiTaskEvent[] }) {
  if (task.type === 'takeover' && task.status === 'succeeded') return null;
  if (isActiveTaskStatus(task.status)) return null;
  const failed = isFailedStatus(task.status);
  const warning = taskHasWarning(task);
  const lastEvent = latestVisibleTaskEvent(events);
  const failure = failed || warning ? taskFailureSummary(task, events) : null;
  const title = failed
    ? `[${failure?.code || normalizeErrorCode(task.errorCode)}] ${failure?.title || 'Task failed'}`
    : warning
      ? `Completed with warning · ${failure?.title || 'Review task details'}`
      : `${taskDetailLabel(task.type)} completed successfully`;
  const lastPresentation = lastEvent ? taskEventPresentation(lastEvent) : null;
  const message = failed || warning
    ? failure?.description || task.errorMessage || lastPresentation?.summary || 'The task did not complete successfully.'
    : task.type === 'protection-cleanup' && task.payload?.cleanupAgentCompleted
      ? 'Protection resources and historical records were cleared.'
      : lastPresentation?.summary || 'All task stages completed successfully.';
  return (
    <div className={`hbdr-task-final-result ${failed ? 'is-failed' : warning ? 'is-warning' : 'is-succeeded'}`}>
      <small>Final result</small>
      <strong>{title}</strong>
      <span>{message}</span>
      {backupRestorePointChanges(task).map(point => <span key={`${point.label}:${point.value}`}>{point.label}: {point.value}</span>)}
      {task.type === 'takeover' && failed && <TakeoverLifecyclePanel key={task.id} task={task} />}
    </div>
  );
}

export function syncPreparingMessage(events: ApiTaskEvent[] | undefined): string {
  const storageStarted = hasTaskEventReason(events, ['storage_preflight_started']);
  const storageDoneOrSkipped = hasTaskEventReason(events, ['storage_preflight_skipped', 'storage_preflight_succeeded', 'dispatched', 'accepted', 'dispatch_waiting_agent', 'dispatch_failed']);
  if (storageStarted && !storageDoneOrSkipped) {
    return 'Configuring storage...';
  }
  return 'Dispatching sync task...';
}

export function recoveryActionText(taskType: string): { label: string; dispatching: string; running: string; complete: string } {
  if (taskType === 'drill') {
    return {
      label: 'Drill',
      dispatching: 'Dispatching drill task...',
      running: 'Drilling...',
      complete: 'Drill complete',
    };
  }
  if (taskType === 'takeover') {
    return {
      label: 'Takeover',
      dispatching: 'Dispatching takeover task...',
      running: 'Restoring takeover environment...',
      complete: 'Restore complete · awaiting takeover confirmation',
    };
  }
  return {
    label: 'Restore',
    dispatching: 'Dispatching restore task...',
    running: 'Restoring...',
    complete: 'Restore complete',
  };
}

export function taskDetailLabel(taskType: string): string {
  const normalized = (taskType || '').toLowerCase();
  if (normalized === 'drill') return 'Drill';
  if (normalized === 'takeover') return 'Takeover';
  if (normalized === 'restore') return 'Restore';
  if (normalized === 'retention-cleanup') return 'Cleanup';
  if (normalized === 'plan-capacity') return 'Capacity collection';
  if (normalized === 'protection-cleanup') return 'DR Cleanup';
  if (normalized === 'task-abort') return 'Force Abort';
  if (normalized === 'storage-sync') return 'Storage Setup';
  if (normalized === 'backup-cancel') return 'Cancel Sync';
  if (normalized.includes('backup') || normalized.includes('sync')) return 'Sync';
  return 'Task';
}

export function taskDetailFullLabel(taskType: string): string {
  return String(taskType || '').toLowerCase() === 'retention-cleanup' ? 'Retention Cleanup' : taskDetailLabel(taskType);
}

export function taskOrigin(task: ApiTask): { label: 'Manual' | 'Scheduled' | 'System'; tone: 'manual' | 'scheduled' | 'system' } {
  const taskType = String(task.type || '').toLowerCase();
  const trigger = String(task.payload?.trigger || '').toLowerCase();
  if (trigger === 'scheduled' || task.payload?.scheduled === true || taskType === 'schedule-sync') {
    return { label: 'Scheduled', tone: 'scheduled' };
  }
  if (['retention-cleanup', 'protection-cleanup', 'storage-sync'].includes(taskType)) {
    return { label: 'System', tone: 'system' };
  }
  return { label: 'Manual', tone: 'manual' };
}

export function TaskOriginLabel({ task }: { task: ApiTask }) {
  const origin = taskOrigin(task);
  const Icon = origin.tone === 'scheduled' ? Calendar : origin.tone === 'system' ? Settings2 : User;
  return <i className={`hbdr-task-origin is-${origin.tone}`}><Icon size={12} />{origin.label}</i>;
}

export function recoveryPreparingMessage(events: ApiTaskEvent[] | undefined, taskType: string): string {
  const text = recoveryActionText(taskType);
  const storageStarted = hasTaskEventReason(events, ['storage_preflight_started']);
  const storageDoneOrSkipped = hasTaskEventReason(events, ['storage_preflight_skipped', 'storage_preflight_succeeded', 'dispatched', 'accepted', 'dispatch_waiting_agent', 'dispatch_failed']);
  if (storageStarted && !storageDoneOrSkipped) {
    return 'Configuring storage...';
  }
  return text.dispatching;
}

export function formatAge(seconds?: number): string {
  if (!seconds || seconds < 0) return '-';
  const minutes = Math.floor(seconds / 60);
  const hours = Math.floor(minutes / 60);
  const days = Math.floor(hours / 24);
  if (days > 0) return `${days}d`;
  if (hours > 0) return `${hours}h`;
  if (minutes > 0) return `${minutes}m`;
  return `${Math.floor(seconds)}s`;
}

export function compactList(values?: string[], empty = '-'): string {
  if (!values || values.length === 0) return empty;
  return values.join(', ');
}

export function kubectlColumnsForKind(kind?: string): string[] {
  switch ((kind || '').toLowerCase()) {
    case 'deployment':
      return ['NAME', 'READY', 'UP-TO-DATE', 'AVAILABLE', 'AGE', 'CONTAINERS', 'IMAGES', 'SELECTOR'];
    case 'statefulset':
      return ['NAME', 'READY', 'AGE'];
    case 'daemonset':
      return ['NAME', 'DESIRED', 'CURRENT', 'READY', 'UP-TO-DATE', 'AVAILABLE', 'NODE SELECTOR', 'AGE'];
    case 'job':
      return ['NAME', 'COMPLETIONS', 'DURATION', 'AGE'];
    case 'cronjob':
      return ['NAME', 'SCHEDULE', 'TIMEZONE', 'SUSPEND', 'ACTIVE', 'LAST SCHEDULE', 'AGE'];
    case 'service':
      return ['NAME', 'TYPE', 'CLUSTER-IP', 'EXTERNAL-IP', 'PORT(S)', 'AGE'];
    case 'ingress':
      return ['NAME', 'CLASS', 'HOSTS', 'ADDRESS', 'PORTS', 'AGE'];
    case 'networkpolicy':
      return ['NAME', 'POD-SELECTOR', 'AGE'];
    case 'persistentvolumeclaim':
      return ['NAME', 'STATUS', 'VOLUME', 'CAPACITY', 'ACCESS MODES', 'STORAGECLASS', 'VOLUMEATTRIBUTESCLASS', 'AGE'];
    case 'configmap':
      return ['NAME', 'DATA', 'AGE'];
    case 'secret':
      return ['NAME', 'TYPE', 'DATA', 'AGE'];
    case 'serviceaccount':
      return ['NAME', 'SECRETS', 'AGE'];
    case 'role':
      return ['NAME', 'AGE'];
    case 'rolebinding':
      return ['NAME', 'ROLE', 'AGE'];
    case 'horizontalpodautoscaler':
      return ['NAME', 'REFERENCE', 'TARGETS', 'MINPODS', 'MAXPODS', 'REPLICAS', 'AGE'];
    case 'poddisruptionbudget':
      return ['NAME', 'MIN AVAILABLE', 'MAX UNAVAILABLE', 'ALLOWED DISRUPTIONS', 'AGE'];
    case 'resourcequota':
    case 'limitrange':
      return ['NAME', 'AGE'];
    default:
      return ['KIND', 'NAME', 'NAMESPACE', 'API VERSION'];
  }
}

export function resourceColumnValue(resource: ResourceRef, item: ResourceKindSummary, column: string, namespace: string): string {
  if (column === 'KIND') return item.kind;
  if (column === 'NAME') return resource.name;
  if (column === 'NAMESPACE') return resource.namespace || namespace;
  if (column === 'API VERSION') return resource.apiVersion || '-';
  if (resource.fields?.[column]) return resource.fields[column];
  switch (column) {
    case 'READY':
      return resource.ready || (resource.desiredReplicas !== undefined ? `${resource.readyReplicas || 0}/${resource.desiredReplicas}` : '-');
    case 'UP-TO-DATE':
      return resource.updatedReplicas !== undefined ? String(resource.updatedReplicas) : '-';
    case 'AVAILABLE':
      return resource.availableReplicas !== undefined ? String(resource.availableReplicas) : '-';
    case 'AGE':
      return formatAge(resource.ageSeconds);
    case 'CONTAINERS':
      return compactList(resource.containers);
    case 'IMAGES':
      return compactList(resource.images);
    case 'SELECTOR':
      return resource.selector || '-';
    default:
      return '-';
  }
}

export function resourcePrimaryStatus(resource: ResourceRef, item: ResourceKindSummary, namespace: string): string {
  const columns = kubectlColumnsForKind(item.kind);
  const preferred = ['READY', 'STATUS', 'TYPE', 'COMPLETIONS', 'SUSPEND'];
  for (const column of preferred) {
    if (columns.includes(column)) {
      const value = resourceColumnValue(resource, item, column, namespace);
      if (value && value !== '-') return value;
    }
  }
  return resource.ready || '-';
}

export function resourceInventoryDetails(resource: ResourceRef, item: ResourceKindSummary, namespace: string): string[] {
  const columns = kubectlColumnsForKind(item.kind);
  const skip = new Set(['KIND', 'NAME', 'NAMESPACE', 'READY', 'STATUS', 'TYPE', 'COMPLETIONS', 'SUSPEND', 'AGE']);
  const details = columns
    .filter(column => !skip.has(column))
    .map(column => {
      const value = resourceColumnValue(resource, item, column, namespace);
      return value && value !== '-' ? `${column}: ${value}` : '';
    })
    .filter(Boolean);
  if (details.length > 0) return details.slice(0, 4);
  if (resource.apiVersion) return [`API: ${resource.apiVersion}`];
  return [];
}

export function resourceInventoryTitle(resource: ResourceRef, item: ResourceKindSummary, namespace: string): string {
  const lines = [
    `${item.kind}/${resource.name}`,
    `Namespace: ${resource.namespace || namespace}`,
    `Status: ${resourcePrimaryStatus(resource, item, namespace)}`,
    ...resourceInventoryDetails(resource, item, namespace),
    `Age: ${formatAge(resource.ageSeconds)}`,
  ];
  return lines.filter(Boolean).join('\n');
}

export function resourceInventoryDetailLimit(resource: ResourceRef, item: ResourceKindSummary, namespace: string): string[] {
  const details = resourceInventoryDetails(resource, item, namespace);
  const kind = (item.kind || '').toLowerCase();
  if (kind === 'persistentvolumeclaim') return details.slice(0, 4);
  if (kind === 'deployment' || kind === 'daemonset' || kind === 'statefulset') return details.slice(0, 3);
  return details.slice(0, 3);
}

export function resourceFactLabel(label: string): string {
  const normalized = label.trim().toUpperCase();
  const labels: Record<string, string> = {
    'UP-TO-DATE': 'Updated',
    AVAILABLE: 'Available',
    CONTAINERS: 'Containers',
    IMAGES: 'Images',
    DESIRED: 'Desired',
    CURRENT: 'Current',
    'CLUSTER-IP': 'Cluster IP',
    'EXTERNAL-IP': 'External IP',
    'PORT(S)': 'Ports',
    VOLUME: 'Volume',
    CAPACITY: 'Capacity',
    'ACCESS MODES': 'Access',
    STORAGECLASS: 'StorageClass',
    DATA: 'Data',
    SECRETS: 'Secrets',
    API: 'API',
    SELECTOR: 'Selector',
    'POD-SELECTOR': 'Pod Selector',
  };
  return labels[normalized] || label.toLowerCase().replace(/\b\w/g, char => char.toUpperCase());
}

export function resourceInventoryFacts(resource: ResourceRef, item: ResourceKindSummary, namespace: string): Array<{ label: string; value: string }> {
  return resourceInventoryDetailLimit(resource, item, namespace).map(detail => {
    const separator = detail.indexOf(':');
    if (separator === -1) return { label: 'Info', value: detail };
    return {
      label: resourceFactLabel(detail.slice(0, separator)),
      value: detail.slice(separator + 1).trim(),
    };
  });
}

export function resourceInventoryDetailText(resource: ResourceRef, item: ResourceKindSummary, namespace: string): string {
  const facts = resourceInventoryFacts(resource, item, namespace);
  const factValue = (label: string) => facts.find(fact => fact.label === label)?.value;
  const status = resourcePrimaryStatus(resource, item, namespace);
  const kind = (item.kind || '').toLowerCase();
  let parts: string[] = [];
  if (kind === 'deployment' || kind === 'daemonset' || kind === 'statefulset') {
    parts = [
      status !== '-' ? `Ready ${status}` : '',
      factValue('Available') ? `Available ${factValue('Available')}` : '',
      factValue('Containers') ? `Containers ${factValue('Containers')}` : '',
    ];
  } else if (kind === 'persistentvolumeclaim') {
    parts = [
      status !== '-' ? status : '',
      factValue('Capacity') || '',
      factValue('StorageClass') || '',
    ];
  } else if (kind === 'service') {
    parts = [
      status !== '-' ? status : '',
      factValue('Cluster IP') ? `IP ${factValue('Cluster IP')}` : '',
      factValue('Ports') || '',
    ];
  } else if (kind === 'configmap' || kind === 'secret' || kind === 'serviceaccount') {
    parts = facts.slice(0, 2).map(fact => `${fact.label} ${fact.value}`);
  } else {
    parts = [
      status !== '-' ? status : '',
      ...facts.slice(0, 2).map(fact => `${fact.label} ${fact.value}`),
    ];
  }
  parts = parts.filter(Boolean);
  return parts.length > 0 ? parts.join(' · ') : '-';
}

export function resourceGridTemplate(columns: string[]): string {
  return columns.map(column => {
    if (column === 'NAME') return 'minmax(160px, 1.2fr)';
    if (column === 'IMAGES') return 'minmax(280px, 2fr)';
    if (column === 'SELECTOR' || column === 'VOLUME') return 'minmax(220px, 1.6fr)';
    if (column === 'PORT(S)' || column === 'HOSTS') return 'minmax(150px, 1fr)';
    if (column === 'AGE' || column === 'DATA' || column === 'READY' || column === 'TYPE' || column === 'STATUS') return 'minmax(74px, max-content)';
    return 'minmax(118px, max-content)';
  }).join(' ');
}

export function mapApplicationStatus(status: string | undefined, isProtected: boolean): AppItem['status'] {
  if (isProtected) return 'Protected';
  const normalized = (status || '').trim().toLowerCase();
  if (normalized === 'active' || normalized === 'running') return 'Active';
  if (normalized === 'terminating') return 'Terminating';
  return 'Unknown';
}

export function normalizeNodeStatus(status: string | undefined): string {
  const normalized = (status || '').trim().toLowerCase();
  if (normalized === 'ready') return 'Ready';
  if (normalized === 'notready' || normalized === 'not-ready') return 'NotReady';
  return status || 'Unknown';
}

export type ApplicationStage = 'select' | 'config' | 'run';

export function stageOfApp(protectionStatus: string | undefined, isProtected: boolean): ApplicationStage {
  const ps = (protectionStatus || '').toLowerCase();
  if (ps === 'protected' || isProtected) return 'run';
  if (ps === 'pending_protection') return 'config';
  return 'select';
}

export function drStatusForPlan(status: string | undefined): { label: string; tone: 'ok' | 'progress' | 'warn' | 'muted'; title: string } {
  const normalized = (status || '').trim().toLowerCase();
  switch (normalized) {
	case 'ready':
    case 'active':
      return { label: 'Ready', tone: 'ok', title: 'Storage location and backup schedule are active' };
	case 'ready_with_warning':
    case 'active_with_warning':
      return { label: 'Ready', tone: 'warn', title: 'Source backup schedule is active. Target cluster storage needs attention; restore, drill, and takeover may be unavailable until BSL is reconfigured.' };
	case 'configuring':
    case 'activating_storage':
      return { label: 'Applying configuration', tone: 'progress', title: 'DR configuration is being applied. Storage and schedule setup continue automatically.' };
	case 'configuration_failed':
    case 'storage_failed':
	  return { label: 'Configuration failed', tone: 'warn', title: 'DR configuration failed while preparing storage. Open error details to review the cause and retry.' };
    case 'activating_schedule':
      return { label: 'Applying configuration', tone: 'progress', title: 'DR configuration is being applied. Storage is ready and schedule setup is continuing automatically.' };
    case 'schedule_failed':
	  return { label: 'Configuration failed', tone: 'warn', title: 'DR configuration failed while preparing the schedule. Open error details to review the cause and retry.' };
	case 'cleaning':
    case 'cleanup_running':
      return { label: 'Cleaning...', tone: 'progress', title: 'Protection resources are being cleaned. Restore points, task records, schedule, and backup data are being removed.' };
    case 'cleanup_failed':
      return { label: 'Cleanup failed', tone: 'warn', title: 'Protection resource cleanup failed. Check the latest cleanup task error and retry cleanup.' };
    case 'disabled':
      return { label: 'Disabled', tone: 'muted', title: 'Protection plan is disabled' };
    case 'pending_activation':
      return { label: 'Applying configuration', tone: 'progress', title: 'DR configuration has been saved and is being applied.' };
    case '':
      return { label: 'Not configured', tone: 'muted', title: 'No DR configuration is available.' };
    default:
      return { label: 'Applying configuration', tone: 'progress', title: status ? `DR configuration is being applied (${status}).` : 'DR configuration is being applied.' };
  }
}

export function storageFailurePresentation(task: ApiTask | undefined): { message: string; solution: string } | null {
  if (!task || task.status.toLowerCase() !== 'failed') return null;
  const raw = (task.errorMessage || task.errorCode || '').trim();
  if (raw.toLowerCase().includes('unable to locate objectstore plugin named velero.io/aws')) {
    return {
      message: 'AWS object storage plugin is missing; Velero cannot access S3/MinIO.',
      solution: 'Install velero-plugin-for-aws, confirm velero.io/aws is registered, then reconfigure the BSL.',
    };
  }
  const normalized = raw.toLowerCase();
  if (normalized.includes('requesttimetooskewed') || (normalized.includes('request time') && normalized.includes('server'))) {
    return {
      message: 'Cluster and object storage clocks are out of sync.',
      solution: 'Synchronize the cluster nodes and object-storage server with NTP, then retry DR configuration.',
    };
  }
  if (normalized.includes('backupstoragelocation') && normalized.includes('timed out')) {
    return {
      message: 'Backup storage validation timed out.',
      solution: 'Review the detailed Velero status, verify cluster and object-storage time synchronization, then retry DR configuration.',
    };
  }
  if (normalized.includes('authorizationqueryparameterserror') && normalized.includes('incorrect date format')) {
    return {
      message: 'Object storage authentication failed: the configured region is invalid.',
      solution: 'Set a valid S3 region, such as us-east-1, then retry.',
    };
  }
  const firstLine = raw.split('\n').map(line => line.trim()).find(Boolean);
  return {
    message: firstLine || 'BackupStorageLocation configuration failed.',
    solution: 'Correct the reported BSL, credentials, endpoint, bucket, plugin, or network problem, then reconfigure storage.',
  };
}

export function isProtectionPlanReady(status: string | undefined): boolean {
	return ['ready', 'ready_with_warning', 'active', 'active_with_warning'].includes((status || '').trim().toLowerCase());
}

export function canRetryDrActivation(status: string | undefined): boolean {
	return ['configuration_failed', 'pending_activation', 'storage_failed', 'schedule_failed'].includes((status || '').trim().toLowerCase());
}

export function isProtectionPlanCleaning(status: string | undefined): boolean {
	return ['cleaning', 'cleanup_running'].includes((status || '').trim().toLowerCase());
}

export const resourceCategoryMeta: Array<{ key: ResourceCategoryKey; label: string }> = [
  { key: 'workloads', label: 'Workloads' },
  { key: 'network', label: 'Network' },
  { key: 'storage', label: 'Storage' },
  { key: 'config', label: 'Config' },
  { key: 'access', label: 'Access' },
  { key: 'jobs', label: 'Jobs' },
  { key: 'scaling', label: 'Scaling' },
  { key: 'policy', label: 'Policy' },
  { key: 'other', label: 'Other' },
];

export const resourceCategoryKeys = new Set<ResourceCategoryKey>(resourceCategoryMeta.map(item => item.key));

export const resourceCategoryIconMap: Record<ResourceCategoryKey, React.ComponentType<{ size?: number; className?: string }>> = {
  workloads: Boxes,
  network: Network,
  storage: HardDrive,
  config: FileCog,
  access: KeyRound,
  jobs: Clock,
  scaling: Gauge,
  policy: ClipboardList,
  other: MoreVertical,
};

export function shortResourceKind(kind: string): string {
  const map: Record<string, string> = {
    Deployment: 'DEP',
    StatefulSet: 'STS',
    DaemonSet: 'DS',
    Job: 'JOB',
    CronJob: 'CJ',
    PersistentVolumeClaim: 'PVC',
    Service: 'SVC',
    Ingress: 'ING',
    NetworkPolicy: 'NP',
    ConfigMap: 'CM',
    Secret: 'SEC',
    ServiceAccount: 'SA',
    Role: 'ROLE',
    RoleBinding: 'RB',
    HorizontalPodAutoscaler: 'HPA',
    PodDisruptionBudget: 'PDB',
    ResourceQuota: 'RQ',
    LimitRange: 'LIMIT',
  };
  return map[kind] || kind.toUpperCase();
}

export function resourceCategoryForKind(kind: string): ResourceCategoryKey {
  const normalized = kind.toLowerCase();
  if (['pod', 'deployment', 'statefulset', 'daemonset', 'replicaset', 'replicationcontroller'].includes(normalized)) return 'workloads';
  if (['service', 'ingress', 'gateway', 'httproute', 'endpoints', 'endpointslice', 'networkpolicy'].includes(normalized)) return 'network';
  if (normalized === 'persistentvolumeclaim') return 'storage';
  if (['configmap', 'secret'].includes(normalized)) return 'config';
  if (['serviceaccount', 'role', 'rolebinding'].includes(normalized)) return 'access';
  if (['job', 'cronjob'].includes(normalized)) return 'jobs';
  if (['horizontalpodautoscaler', 'poddisruptionbudget'].includes(normalized)) return 'scaling';
  if (['resourcequota', 'limitrange'].includes(normalized)) return 'policy';
  return 'other';
}

export function mergeResourceItems(items: ResourceKindSummary[]): ResourceKindSummary[] {
  const byKind = new Map<string, ResourceKindSummary>();
  items.forEach(item => {
    if (!item.kind) return;
    const existing = byKind.get(item.kind);
    if (existing) {
      existing.count += item.count || 0;
      existing.resources = [...(existing.resources || []), ...(item.resources || [])];
    } else {
      byKind.set(item.kind, {
        ...item,
        shortName: item.shortName || shortResourceKind(item.kind),
        count: item.count || 0,
        resources: item.resources || [],
      });
    }
  });
  return Array.from(byKind.values()).sort((a, b) => a.kind.localeCompare(b.kind));
}
