import { RecoveryTaskContext } from '../recovery/recovery-task-context';
import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { AnimatePresence, motion } from 'motion/react';
import { AlertCircle, ArrowDown, CheckCircle2, Clock, DatabaseBackup, History, Play, RefreshCw, ShieldCheck, X, Zap } from 'lucide-react';
import { HyperTable, type HyperTableColumn } from '../../components/table';
import ListToolbarControls from '../../components/list-toolbar-controls';
import { apiGet } from '../../api/client';
import { listApplications } from '../../api/applications';
import { getTask, listTaskEvents } from '../../api/tasks';
import { createTaskDetailLoader } from '../recovery/task-detail-loader';
import { preferTaskSnapshot } from '../recovery/progress-snapshot';
import { formatLocalDateTime, getUserTimeZone } from '../../lib/date-time';
import type { ApiCluster, ApiStorageRepo } from '../recovery/platform-types';
import { listItems, type ApiApplication, type ApiList, type ApiRestorePoint, type ApiTask, type ApiTaskEvent } from '../recovery/types';
import { isActiveTaskStatus, isFailedStatus, isSucceededStatus, taskAbortPending } from '../recovery/task-status';
import { takeoverPresentation } from '../recovery/takeover-lifecycle-model';
import {
  TaskErrorDetailBlock, TaskFinalResult, TaskProcessTimeline,
  eventRestoreResultErrors, formatPercent,
  taskFailureDetails, taskFailureSummary,
} from '../recovery/task-ui';
import {
  listToolbarQueryFields, matchesColumnFilterToken, parseColumnFilterToken, restorePointDisplayLabel,
} from '../applications/application-support';
import { restorePointListStatus, taskStatusLabel } from '../restore-points/restore-point-support';

function Info({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded bg-slate-50 p-3">
      <p className="text-[10px] font-black uppercase tracking-wider text-slate-400">{label}</p>
      <p className="mt-1 truncate text-xs font-bold text-slate-700">{value}</p>
    </div>
  );
}

const taskSummaryPath = "/api/v1/tasks?view=summary&limit=500";
const restorePointSummaryPath = "/api/v1/restore-points?view=summary&pageSize=500";
const taskTypes = new Set(["backup", "restore", "drill", "takeover", "failover", "failback", "task-abort", "protection-cleanup"]);
const loadTasks = (signal: AbortSignal) => apiGet<ApiList<ApiTask>>(taskSummaryPath, signal).then(listItems);
const loadPoints = (signal: AbortSignal) => apiGet<ApiList<ApiRestorePoint>>(restorePointSummaryPath, signal).then(listItems);
const loadApps = (signal: AbortSignal) => listApplications(true, "", signal).then(listItems);
const loadRepositories = (signal: AbortSignal) => apiGet<ApiList<ApiStorageRepo>>("/api/v1/storage-repositories", signal).then(listItems);

function useLedgerList<T>(load: (signal: AbortSignal) => Promise<T[]>, enabled = true) {
  const [items, setItems] = useState<T[]>();
  const [revision, setRevision] = useState(0);
  const [settledRevision, setSettledRevision] = useState(-1);
  const [failed, setFailed] = useState(false);
  const refresh = useCallback(() => setRevision(value => value + 1), []);
  const loading = enabled && settledRevision !== revision;

  useEffect(() => {
    if (!enabled) return;
    const request = new AbortController();
    void load(AbortSignal.any([request.signal, AbortSignal.timeout(15_000)])).then(result => {
      if (request.signal.aborted) return;
      setItems(result);
      setFailed(false);
      setSettledRevision(revision);
    }).catch(() => {
      if (request.signal.aborted) return;
      setFailed(true);
      setSettledRevision(revision);
    });
    return () => request.abort();
  }, [enabled, load, revision]);

  return { items, setItems, loading, failed: enabled && !loading && failed, refresh };
}

export default function BackupRecoveryTaskPage({
  clusters,
  clusterLoadError,
  refreshClusters,
  focusedTaskIds,
  onClearTaskFocus,
}: {
  clusters: ApiCluster[];
  clusterLoadError: string;
  refreshClusters: () => void;
  focusedTaskIds: string[];
  onClearTaskFocus: () => void;
}) {
  type Row = {
    id: string;
    operation: string;
    taskType: string;
    namespace: string;
    cluster: string;
    repository: string;
    status: string;
    progress: number;
    restorePointState: 'available' | 'cleared' | 'not_created' | 'failed' | 'pending' | 'unresolved';
    restorePointLabel: string;
    restorePointName: string;
    createdAt: string;
    completedAt: string;
    task: ApiTask;
    point?: ApiRestorePoint;
  };

  const ledger = useLedgerList(loadTasks);
  const points = useLedgerList(loadPoints);
  const repositories = useLedgerList(loadRepositories);
  const { items: summaryTasks, setItems: setSummaryTasks } = ledger;
  const { items: restorePoints, refresh: refreshPoints } = points;
  const missingFocusKey = JSON.stringify(focusedTaskIds.filter(id => !summaryTasks?.some(task => task.id === id)));
  const [focus, setFocus] = useState<{ key: string; tasks: ApiTask[]; failed: boolean }>();
  const [focusRetry, setFocusRetry] = useState(0);

  useEffect(() => {
    if (ledger.loading || missingFocusKey === "[]") return;
    const request = new AbortController();
    const signal = AbortSignal.any([request.signal, AbortSignal.timeout(15_000)]);
    const ids: string[] = JSON.parse(missingFocusKey);
    void Promise.allSettled(ids.map(id => apiGet<ApiTask>(`/api/v1/tasks/${encodeURIComponent(id)}`, signal))).then(results => {
      if (request.signal.aborted) return;
      setFocus({
        key: missingFocusKey,
        tasks: results.flatMap(result => result.status === "fulfilled" ? [result.value] : []),
        failed: results.some(result => result.status === "rejected"),
      });
    });
    return () => request.abort();
  }, [ledger.loading, missingFocusKey, focusRetry]);

  const currentFocus = focus?.key === missingFocusKey ? focus : undefined;
  const tasks = useMemo(() => [...(summaryTasks || []), ...(currentFocus?.tasks || [])], [summaryTasks, currentFocus]);
  const updateTasks = useCallback((update: (items: ApiTask[]) => ApiTask[]) => {
    setSummaryTasks(items => items && update(items));
    setFocus(value => value && { ...value, tasks: update(value.tasks) });
  }, [setSummaryTasks]);
  const [query, setQuery] = useState('');
  const [queryField, setQueryField] = useState('namespace');
  const [activeFilters, setActiveFilters] = useState<string[]>([]);
  const [visibleColumns, setVisibleColumns] = useState<string[]>(['namespace', 'repository', 'restorePoint', 'createdAt', 'completedAt']);
  const [selectedTaskId, setSelectedTaskId] = useState<string | null>(null);
  const [taskDetailLoader] = useState(() => createTaskDetailLoader(getTask, listTaskEvents));
  const [selectedTaskIds, setSelectedTaskIds] = useState<string[]>([]);
  const [selectedTaskEvents, setSelectedTaskEvents] = useState<ApiTaskEvent[]>([]);
  const [timeWindow, setTimeWindow] = useState<'24h' | '7d' | '30d' | 'all'>('7d');

  const taskPoint = useMemo(() => {
    const pointsById = new Map<string, ApiRestorePoint>();
    const pointsByBackupTaskId = new Map<string, ApiRestorePoint>();
    const pointsByName = new Map<string, ApiRestorePoint>();
    for (const point of restorePoints || []) {
      pointsById.set(point.id, point);
      const taskId = String(point.metadata?.backupTaskId || (point as ApiRestorePoint & { backupTaskId?: string }).backupTaskId || "");
      if (taskId) pointsByBackupTaskId.set(taskId, point);
      if (point.veleroBackupName && !pointsByName.has(point.veleroBackupName)) pointsByName.set(point.veleroBackupName, point);
    }
    return (task: ApiTask): ApiRestorePoint | undefined => {
      const pointByTask = pointsByBackupTaskId.get(task.id);
      if (pointByTask) return pointByTask;
      const ids = [task.restorePointId, task.payload?.restorePointId, task.payload?.archivedRestorePointId, task.payload?.pointId];
      for (const id of ids) {
        const point = id && pointsById.get(String(id));
        if (point) return point;
      }
      return pointsByName.get(String(task.payload?.veleroBackupName || task.payload?.backupName || ""));
    };
  }, [restorePoints]);

  const needsApplications = useMemo(() => Boolean(restorePoints || points.failed) && tasks.some(task =>
    taskTypes.has(task.type) && task.appId && !task.payload?.sourceNamespace &&
    !(task.payload?.cleanupMode === "drill" && Array.isArray(task.payload.drillNamespaces)) &&
    !taskPoint(task)?.sourceNamespace,
  ), [tasks, taskPoint, restorePoints, points.failed]);
  const applications = useLedgerList(loadApps, needsApplications);
  const clustersById = useMemo(() => new Map(clusters.map(cluster => [cluster.id, cluster])), [clusters]);
  const appsById = useMemo(() => new Map(applications.items?.map(app => [app.id, app])), [applications.items]);
  const storageById = useMemo(() => new Map(repositories.items?.map(repo => [repo.id, repo])), [repositories.items]);

  const namespaceForTask = (task: ApiTask, point?: ApiRestorePoint) => {
    if (task.payload?.cleanupMode === 'drill' && Array.isArray(task.payload.drillNamespaces)) return task.payload.drillNamespaces.join(', ');
    const app = task.appId ? appsById.get(task.appId) : undefined;
    return String(task.payload?.sourceNamespace || point?.sourceNamespace || app?.namespace || '-');
  };

  const repositoryForTask = (task: ApiTask, point?: ApiRestorePoint) => {
    const repoId = point?.storageRepoId || String(task.payload?.storageRepoId || task.payload?.repositoryId || '');
    const veleroStorage = point?.metadata?.velero && typeof point.metadata.velero === 'object' ? String((point.metadata.velero as Record<string, any>).storageLocation || '') : '';
    return (repoId && storageById.get(repoId)?.name)
      || point?.backupStorageName
      || String(point?.metadata?.backupStorageName || '')
      || String(task.payload?.storageRepo || task.payload?.backupStorageName || task.payload?.storageLocation || task.payload?.repository || task.payload?.name || '')
      || veleroStorage
      || (repoId && !repositories.items ? repositories.failed ? 'Unavailable' : 'Loading…' : 'Unknown');
  };

  const restorePointStateForTask = (task: ApiTask, point?: ApiRestorePoint): Row['restorePointState'] => {
    if (['task-abort', 'protection-cleanup'].includes(task.type)) return 'not_created';
    if (point) return restorePointListStatus(point) === 'available' ? 'available' : 'cleared';
    if (isFailedStatus(task.status)) return 'failed';
    if (isActiveTaskStatus(task.status)) return 'pending';
    if (!restorePoints) return 'unresolved';
    if (isSucceededStatus(task.status) && task.type === 'backup') return 'cleared';
    if (isSucceededStatus(task.status) && ['restore', 'drill', 'takeover', 'failover', 'failback'].includes(task.type)) return task.restorePointId || task.payload?.restorePointId ? 'cleared' : 'not_created';
    return 'not_created';
  };

  const operationLabel = (type: string) => {
    if (type === 'task-abort') return 'Force Abort';
    if (type === 'protection-cleanup') return 'Cleanup';
    if (type === 'backup') return 'Backup';
    if (type === 'drill') return 'DR Drill';
    if (type === 'takeover' || type === 'failover') return 'Takeover';
    if (type === 'failback') return 'Failback';
    return 'Restore';
  };

  const timeZone = getUserTimeZone();
  const rows = useMemo<Row[]>(() => tasks
    .filter(task => taskTypes.has(task.type))
    .map(task => {
      const point = taskPoint(task);
      const pointState = restorePointStateForTask(task, point);
      const cluster = clustersById.get(task.clusterId);
      return {
        id: task.id,
        operation: operationLabel(task.type),
        taskType: task.type,
        namespace: namespaceForTask(task, point),
        cluster: cluster?.name || task.clusterId || '-',
        repository: repositoryForTask(task, point),
        status: task.status || 'unknown',
        progress: Number(task.progress || 0),
        restorePointState: pointState,
        restorePointLabel: point
          ? restorePointDisplayLabel(point)
          : pointState === 'cleared' ? 'Cleared' : pointState === 'failed' ? 'Not created' : pointState === 'pending' ? 'Pending' : pointState === 'unresolved' ? points.failed ? 'Unavailable' : 'Loading…' : '-',
        restorePointName: point?.veleroBackupName || String(task.payload?.veleroBackupName || task.payload?.backupName || '') || '-',
        createdAt: formatLocalDateTime(task.createdAt),
        completedAt: formatLocalDateTime(task.completedAt),
        task,
        point,
      };
    })
    .sort((a, b) => (b.task.createdAt || '').localeCompare(a.task.createdAt || '')), [tasks, clustersById, appsById, storageById, taskPoint, restorePoints, points.failed, repositories.items, repositories.failed, timeZone]);
  const activeLedgerTaskIds = rows.filter(row => isActiveTaskStatus(row.status)).map(row => row.id);
  const activeLedgerTaskKey = activeLedgerTaskIds.sort().join('|');

  useEffect(() => {
    if (!activeLedgerTaskKey || ledger.loading) return;
    const request = new AbortController();
    let polling = false;
    const ids = new Set(activeLedgerTaskKey.split("|"));
    const poll = async () => {
      if (polling || document.visibilityState === "hidden") return;
      polling = true;
      const signal = AbortSignal.any([request.signal, AbortSignal.timeout(15_000)]);
      try {
        const result = await apiGet<ApiList<ApiTask>>(
          `/api/v1/tasks?view=summary&types=${[...taskTypes].join(",")}&statuses=queued,dispatched,accepted,running,syncing,finalizing,canceling&limit=100`, signal,
        );
        const latest = new Map(listItems(result).map(task => [task.id, task]));
        if (request.signal.aborted) return;
        updateTasks(items => items.map(task => {
          const next = latest.get(task.id);
          return next && ids.has(task.id)
            ? preferTaskSnapshot(task, { ...task, ...next, payload: { ...task.payload, ...next.payload } })
            : task;
        }));
        // Active-only summaries omit rows that reached a terminal state.
        await Promise.allSettled([...ids].filter(id => !latest.has(id)).map(async id => {
          const detail = await apiGet<ApiTask>(`/api/v1/tasks/${encodeURIComponent(id)}`, signal);
          if (!request.signal.aborted) updateTasks(items => items.map(task => task.id === id ? preferTaskSnapshot(task, detail) : task));
        }));
      } catch {
        // Keep the current list stable if a status poll fails.
      } finally {
        polling = false;
      }
    };
    const timer = window.setInterval(poll, 3000);
    return () => {
      request.abort();
      window.clearInterval(timer);
    };
  }, [activeLedgerTaskKey, ledger.loading, updateTasks]);

  useEffect(() => {
    if (!activeLedgerTaskKey || points.loading) return;
    const timer = window.setTimeout(() => {
      if (document.visibilityState !== "hidden") refreshPoints();
    }, 3000);
    const resume = () => {
      if (document.visibilityState === "visible") refreshPoints();
    };
    document.addEventListener("visibilitychange", resume);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", resume);
    };
  }, [activeLedgerTaskKey, points.loading, refreshPoints]);

  const timeWindowOptions = [
    { value: '24h', label: 'Last 24 hours' },
    { value: '7d', label: 'Last 7 days' },
    { value: '30d', label: 'Last 30 days' },
    { value: 'all', label: 'All history' },
  ] as const;

  const timeWindowLabel = timeWindowOptions.find(option => option.value === timeWindow)?.label || 'Last 7 days';
  const rowsInTimeWindow = useMemo(() => rows.filter(row => {
    if (focusedTaskIds.length) return focusedTaskIds.includes(row.id);
    if (timeWindow === 'all') return true;
    if (isActiveTaskStatus(row.status) && !row.task.createdAt) return true;
    const created = row.task.createdAt ? new Date(row.task.createdAt).getTime() : 0;
    if (!created || Number.isNaN(created)) return false;
    const spanMs = timeWindow === '24h' ? 24 * 60 * 60 * 1000 : timeWindow === '7d' ? 7 * 24 * 60 * 60 * 1000 : 30 * 24 * 60 * 60 * 1000;
    return created >= Date.now() - spanMs;
  }), [rows, focusedTaskIds, timeWindow]);

  const normalizedQuery = query.trim().toLowerCase();
  const filteredRows = useMemo(() => rowsInTimeWindow.filter(row => {
    const q = normalizedQuery;
    const searchableValues: Record<string, string> = {
      operation: row.operation,
      namespace: row.namespace,
      cluster: row.cluster,
      repository: ['Loading…', 'Unavailable'].includes(row.repository) ? '' : row.repository,
      restorePoint: row.restorePointState === 'unresolved' ? '' : row.restorePointLabel,
      restorePointName: row.restorePointName,
      createdAt: row.createdAt,
      completedAt: row.completedAt,
      status: row.status,
    };
    const matchesQuery = !q || (searchableValues[queryField] || Object.values(searchableValues).join(' ')).toLowerCase().includes(q);
    const matchesFilters = activeFilters.every(filter => {
      if (parseColumnFilterToken(filter)) return matchesColumnFilterToken(filter, field => searchableValues[field] || '');
      if (filter === 'backup') return row.taskType === 'backup';
      if (filter === 'recovery') return ['restore', 'drill', 'takeover', 'failover', 'failback'].includes(row.taskType);
      if (filter === 'running') return isActiveTaskStatus(row.status);
      if (filter === 'succeeded') return isSucceededStatus(row.status);
      if (filter === 'failed') return isFailedStatus(row.status);
      if (filter === 'cleared') return row.restorePointState === 'cleared';
      return true;
    });
    return matchesQuery && matchesFilters;
  }), [rowsInTimeWindow, normalizedQuery, queryField, activeFilters]);

  const selectedRow = selectedTaskId ? rows.find(row => row.id === selectedTaskId) || null : null;
  useEffect(() => {
    if (!selectedTaskId) {
      setSelectedTaskEvents([]);
      return;
    }
    let cancelled = false;
    const cachedEvents = taskDetailLoader.events.peek(selectedTaskId);
    setSelectedTaskEvents(cachedEvents ? listItems(cachedEvents) : []);
    const refresh = () => {
      void taskDetailLoader.task(selectedTaskId)
        .then(task => { if (!cancelled) updateTasks(items => items.map(item => item.id === task.id ? preferTaskSnapshot(item, task) : item)); })
        .catch(() => undefined);
      void taskDetailLoader.events(selectedTaskId)
        .then(result => { if (!cancelled) setSelectedTaskEvents(listItems(result)); })
        .catch(() => undefined);
    };
    refresh();
    const timer = window.setInterval(refresh, 2000);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [selectedTaskId, taskDetailLoader, updateTasks]);

  const summary = {
    total: rowsInTimeWindow.length,
    backup: rowsInTimeWindow.filter(row => row.taskType === 'backup').length,
    recovery: rowsInTimeWindow.filter(row => ['restore', 'drill', 'takeover', 'failover', 'failback'].includes(row.taskType)).length,
    running: rowsInTimeWindow.filter(row => isActiveTaskStatus(row.status)).length,
    succeeded: rowsInTimeWindow.filter(row => isSucceededStatus(row.status)).length,
    failed: rowsInTimeWindow.filter(row => isFailedStatus(row.status)).length,
  };
  const taskToolbarColumns = [
    { value: 'namespace', label: 'Namespace' },
    { value: 'cluster', label: 'Cluster' },
    { value: 'repository', label: 'Repository' },
    { value: 'restorePoint', label: 'Restore Point' },
    { value: 'createdAt', label: 'Started' },
    { value: 'completedAt', label: 'Completed' },
  ];
  const taskQueryFields = listToolbarQueryFields([
    { value: 'operation', label: 'Task Type' },
    { value: 'status', label: 'Task Status' },
  ], taskToolbarColumns, visibleColumns);

  const renderTaskStatus = (row: Row) => {
	const takeover = takeoverPresentation(row.task);
	if (takeover) {
      const Icon = takeover.state === 'awaiting_confirmation' ? Clock : ShieldCheck;
      return <span className={`hbdr-task-ledger-status is-${takeover.tone}`} title={takeover.detail}><Icon size={14} aria-hidden="true" />{takeover.label}</span>;
    }
    const tone = isSucceededStatus(row.status) ? 'ok' : isFailedStatus(row.status) ? 'fail' : isActiveTaskStatus(row.status) ? 'running' : 'muted';
    const StatusIcon = tone === 'ok' ? CheckCircle2 : tone === 'fail' ? AlertCircle : tone === 'running' ? RefreshCw : Clock;
    const title = isFailedStatus(row.status)
      ? (row.task.errorMessage || row.task.errorCode || 'Task failed')
      : taskStatusLabel(row.status);
    return <span className={`hbdr-task-ledger-status is-${tone}`} title={title}><StatusIcon size={14} aria-hidden="true" />{taskStatusLabel(row.status)}</span>;
  };

  const renderPointState = (row: Row) => {
    const label = row.restorePointState === 'available' ? 'Available'
      : row.restorePointState === 'cleared' ? 'Cleared'
        : row.restorePointState === 'failed' ? 'Not created'
          : row.restorePointState === 'pending' ? 'Pending'
            : row.restorePointLabel;
    const primary = row.point ? row.restorePointLabel : label;
    const secondary = row.point ? label : row.restorePointLabel;
    return <span className={`hbdr-task-ledger-point is-${row.restorePointState}`}><strong>{primary}</strong>{secondary && secondary !== primary && <em>{secondary}</em>}</span>;
  };

  const renderTaskType = (row: Row) => {
    const Icon = row.taskType === 'backup' ? DatabaseBackup
      : row.taskType === 'drill' ? Play
        : row.taskType === 'takeover' || row.taskType === 'failover' ? Zap
          : row.taskType === 'failback' ? ArrowDown
            : RefreshCw;
    return (
      <span className={`hbdr-task-ledger-op is-${row.taskType}`}>
        <i aria-hidden="true"><Icon size={16} strokeWidth={1.8} /></i>
        <strong>{row.operation}</strong>
      </span>
    );
  };

  const progressLabel = (row: Row) => isActiveTaskStatus(row.status) ? `${formatPercent(row.progress || 0)}%` : isSucceededStatus(row.status) ? '100.00%' : row.progress ? `${formatPercent(row.progress)}%` : '-';
  const taskDurationLabel = (row: Row) => {
    const start = row.task.createdAt ? new Date(row.task.createdAt).getTime() : 0;
    const end = row.task.completedAt ? new Date(row.task.completedAt).getTime() : Date.now();
    if (!start || Number.isNaN(start) || Number.isNaN(end) || end < start) return '-';
    const seconds = Math.max(1, Math.round((end - start) / 1000));
    if (seconds < 60) return `${seconds}s`;
    const minutes = Math.round(seconds / 60);
    if (minutes < 60) return `${minutes}m`;
    const hours = Math.floor(minutes / 60);
    return `${hours}h ${minutes % 60}m`;
  };

  const columns = useMemo<HyperTableColumn<Row>[]>(() => [
    { id: 'select', header: () => <input type="checkbox" aria-label="Select all filtered tasks" checked={filteredRows.length > 0 && filteredRows.every(row => selectedTaskIds.includes(row.id))} onChange={event => setSelectedTaskIds(event.target.checked ? filteredRows.map(row => row.id) : [])} onClick={event => event.stopPropagation()} />, size: 42, minSize: 42, maxSize: 54, enableSorting: false, enableResizing: false, cell: info => <input type="checkbox" aria-label={`Select ${info.row.original.operation} task`} checked={selectedTaskIds.includes(info.row.original.id)} onClick={event => event.stopPropagation()} onChange={() => setSelectedTaskIds(ids => ids.includes(info.row.original.id) ? ids.filter(id => id !== info.row.original.id) : [...ids, info.row.original.id])} />, meta: { align: 'center' } },
    { id: 'operation', header: 'Task Type', accessorFn: row => row.operation, size: 145, minSize: 125, cell: info => <span onMouseEnter={() => taskDetailLoader.prefetch(info.row.original.id)} onFocus={() => taskDetailLoader.prefetch(info.row.original.id)}>{renderTaskType(info.row.original)}</span>, meta: { title: row => row.id } },
    ...(visibleColumns.includes('namespace') ? [{ id: 'namespace', header: 'Namespace', accessorFn: (row: Row) => row.namespace, size: 190, minSize: 150, maxSize: 320, cell: (info: any) => <span>{info.row.original.namespace}</span>, meta: { kind: 'primary', title: (row: Row) => row.namespace } }] : []),
    ...(visibleColumns.includes('cluster') ? [{ id: 'cluster', header: 'Cluster', accessorFn: (row: Row) => row.cluster, size: 160, minSize: 130, maxSize: 260, cell: (info: any) => <span>{info.row.original.cluster}</span>, meta: { kind: 'secondary', title: (row: Row) => row.cluster } }] : []),
    ...(visibleColumns.includes('repository') ? [{ id: 'repository', header: 'Repository', accessorFn: (row: Row) => row.repository, size: 180, minSize: 140, maxSize: 280, cell: (info: any) => <span className="hbdr-management-single-line">{info.row.original.repository}</span>, meta: { kind: 'secondary', title: (row: Row) => row.repository } }] : []),
    { id: 'status', header: 'Task Status', accessorFn: row => taskStatusLabel(row.status), size: 130, minSize: 110, cell: info => renderTaskStatus(info.row.original), meta: { title: row => isFailedStatus(row.status) ? (row.task.errorMessage || row.task.errorCode || 'Task failed') : taskStatusLabel(row.status) } },
    ...(visibleColumns.includes('restorePoint') ? [{ id: 'restorePoint', header: 'Restore Point', accessorFn: (row: Row) => row.restorePointLabel, size: 220, minSize: 170, maxSize: 360, cell: (info: any) => renderPointState(info.row.original), meta: { title: (row: Row) => row.point ? `${row.restorePointLabel} / ${row.restorePointName}` : row.restorePointLabel } }] : []),
    ...(visibleColumns.includes('createdAt') ? [{ id: 'createdAt', header: 'Started', accessorFn: (row: Row) => row.createdAt, size: 170, minSize: 140, maxSize: 230, cell: (info: any) => <span>{info.row.original.createdAt || '-'}</span>, meta: { kind: 'secondary', title: (row: Row) => row.createdAt } }] : []),
    ...(visibleColumns.includes('completedAt') ? [{ id: 'completedAt', header: 'Completed', accessorFn: (row: Row) => row.completedAt, size: 170, minSize: 140, maxSize: 230, cell: (info: any) => <span>{info.row.original.completedAt || '-'}</span>, meta: { kind: 'secondary', title: (row: Row) => row.completedAt } }] : []),
  ], [visibleColumns, selectedTaskIds, filteredRows]);

  const filterUses = (field: string) => (Boolean(normalizedQuery) && queryField === field) ||
    activeFilters.some(filter => parseColumnFilterToken(filter)?.field === field);
  const waitingForFilterData = rowsInTimeWindow.length > 0 && (
    (!restorePoints && (activeFilters.includes("cleared") || filterUses("restorePoint"))) ||
    (!repositories.items && filterUses("repository")) ||
    (needsApplications && !applications.items && filterUses("namespace"))
  );
  const canShowEmpty = summaryTasks && !ledger.failed && !currentFocus?.failed &&
    (missingFocusKey === "[]" || currentFocus) && !waitingForFilterData;

  return (
    <>
      <div className="hbdr-task-ledger-range">
        {focusedTaskIds.length > 0 && <div className="text-xs text-slate-500">Showing tasks from this operation <button type="button" className="ml-3 underline" onClick={onClearTaskFocus}>Show all tasks</button></div>}
        <div className="hbdr-task-ledger-range-options">
          {timeWindowOptions.map(option => (
            <button key={option.value} type="button" className={timeWindow === option.value ? 'is-active' : ''} onClick={() => setTimeWindow(option.value)}>
              {option.label}
            </button>
          ))}
        </div>
      </div>
      <div className="hbdr-task-ledger-summary">
        <section><strong>{summaryTasks || currentFocus?.tasks.length ? summary.total : '—'}</strong><span>Total</span></section>
        <section><strong>{summaryTasks || currentFocus?.tasks.length ? summary.backup : '—'}</strong><span>Backups</span></section>
        <section><strong>{summaryTasks || currentFocus?.tasks.length ? summary.recovery : '—'}</strong><span>Recovery</span></section>
        <section><strong>{summaryTasks || currentFocus?.tasks.length ? summary.running : '—'}</strong><span>Running</span></section>
        <section><strong>{summaryTasks || currentFocus?.tasks.length ? summary.succeeded : '—'}</strong><span>Succeeded</span></section>
        <section><strong>{summaryTasks || currentFocus?.tasks.length ? summary.failed : '—'}</strong><span>Failed</span></section>
      </div>
      <div className="hbdr-dr-table-card hbdr-task-ledger-table hbdr-task-ledger-table-clean">
        <div className="hbdr-dr-table-head">
          <div className="hbdr-dr-toolbar">
            <ListToolbarControls
              query={query}
              setQuery={setQuery}
              queryField={queryField}
              setQueryField={setQueryField}
              queryFields={taskQueryFields}
              tags={[]}
              activeTags={[]}
              setActiveTags={() => {}}
              filters={[
                { value: 'backup', label: 'Backup', count: rowsInTimeWindow.filter(row => row.taskType === 'backup').length },
                { value: 'recovery', label: 'Recovery', count: rowsInTimeWindow.filter(row => ['restore', 'drill', 'takeover', 'failover', 'failback'].includes(row.taskType)).length },
                { value: 'running', label: 'Running', count: rowsInTimeWindow.filter(row => isActiveTaskStatus(row.status)).length },
                { value: 'succeeded', label: 'Succeeded', count: rowsInTimeWindow.filter(row => isSucceededStatus(row.status)).length },
                { value: 'failed', label: 'Failed', count: rowsInTimeWindow.filter(row => isFailedStatus(row.status)).length },
                { value: 'cleared', label: 'Restore Point Cleared', count: restorePoints ? rowsInTimeWindow.filter(row => row.restorePointState === 'cleared').length : undefined },
              ]}
              activeFilters={activeFilters}
              setActiveFilters={setActiveFilters}
              columns={taskToolbarColumns}
              visibleColumns={visibleColumns}
              setVisibleColumns={setVisibleColumns}
              onRefresh={() => {
                ledger.refresh();
                refreshClusters();
                refreshPoints();
                repositories.refresh();
                if (needsApplications) applications.refresh();
              }}
            />
          </div>
        </div>
        {ledger.failed && <div className="px-4 py-3" role="alert">Backup and recovery tasks could not be loaded. <button type="button" className="hbdr-dr-more" onClick={ledger.refresh}>Retry</button></div>}
        {currentFocus?.failed && <div className="px-4 py-3" role="alert">Some tasks from this operation could not be loaded. <button type="button" className="hbdr-dr-more" onClick={() => setFocusRetry(value => value + 1)}>Retry</button></div>}
        {clusterLoadError && <div className="px-4 py-3" role="alert">{clusterLoadError} <button type="button" className="hbdr-dr-more" onClick={refreshClusters}>Retry</button></div>}
        {points.failed && <div className="px-4 py-3" role="alert">Restore points could not be loaded. <button type="button" className="hbdr-dr-more" onClick={refreshPoints}>Retry</button></div>}
        {repositories.failed && <div className="px-4 py-3" role="alert">Storage repositories could not be loaded. <button type="button" className="hbdr-dr-more" onClick={repositories.refresh}>Retry</button></div>}
        {applications.failed && <div className="px-4 py-3" role="alert">Application namespaces could not be loaded. <button type="button" className="hbdr-dr-more" onClick={applications.refresh}>Retry</button></div>}
        {((ledger.loading && !summaryTasks) || (missingFocusKey !== "[]" && !currentFocus)) && <div className="px-4 py-3" role="status">Loading backup and recovery tasks…</div>}
        {points.loading && !restorePoints && tasks.length > 0 && <div className="px-4 py-3" role="status">Loading restore point relationships…</div>}
        {(filteredRows.length > 0 || canShowEmpty) && <HyperTable
          variant="page"
          density="comfortable"
          columns={columns}
          data={filteredRows}
          getRowId={row => row.id}
          onRowClick={row => setSelectedTaskId(row.id)}
          getRowClassName={row => selectedTaskId === row.id || selectedTaskIds.includes(row.id) ? 'hbdr-dr-row-selected' : ''}
          selectedCount={selectedTaskIds.length}
          resetPageOnDataChange={false}
          emptyMessage={query || activeFilters.length ? 'No tasks match the current search.' : `No backup or recovery tasks in ${timeWindowLabel.toLowerCase()}.`}
          className="hbdr-dr-main-table"
        />}
      </div>
      <AnimatePresence>
        {selectedRow && (
          <div className="fixed inset-0 z-[230] flex justify-end">
            <motion.div
              initial={{ opacity: 0 }}
              animate={{ opacity: 1 }}
              exit={{ opacity: 0 }}
              className="hbdr-filter-drawer-backdrop"
              onClick={() => setSelectedTaskId(null)}
            />
            <motion.aside
              initial={{ opacity: 0, x: 32 }}
              animate={{ opacity: 1, x: 0 }}
              exit={{ opacity: 0, x: 32 }}
              transition={{ duration: 0.18, ease: 'easeOut' }}
              className="hbdr-filter-drawer hbdr-task-detail-drawer"
              role="dialog"
              aria-modal="true"
              aria-labelledby="backup-task-detail-title"
            >
              <div className="hbdr-filter-drawer-head">
                <div>
                  <p className="text-[10px] font-black uppercase tracking-[0.16em] text-blue-600">Backup &amp; Recovery</p>
                  <h3 id="backup-task-detail-title" className="mt-1 flex items-center gap-2 text-lg font-black text-slate-950">
                    <History size={18} /> {selectedRow.task.type === 'takeover' ? 'Takeover Details' : selectedRow.task.type === 'drill' ? 'Drill Details' : 'Task Details'}
                  </h3>
                  <p className="mt-1 text-xs font-semibold text-slate-500">{selectedRow.operation} / {selectedRow.namespace}</p>
                </div>
                <button type="button" onClick={() => setSelectedTaskId(null)} aria-label="Close task details"><X size={18} /></button>
              </div>
              <div className="hbdr-filter-drawer-body">
                <div className="hbdr-task-detail">
              <div className="hbdr-task-detail-hero">
                <div>
                  <span>{selectedRow.operation}</span>
                  <strong>{selectedRow.namespace}</strong>
                  <em>{selectedRow.id}</em>
                </div>
                <div className="hbdr-task-detail-state">
                  {renderTaskStatus(selectedRow)}
                  {renderPointState(selectedRow)}
                </div>
              </div>

              <RecoveryTaskContext task={selectedRow.task} point={selectedRow.point} clusters={clusters} events={selectedTaskEvents} />
			  {selectedRow.task.type === 'takeover' && <><TaskProcessTimeline task={selectedRow.task} events={selectedTaskEvents} onTaskChange={latest => updateTasks(previous => previous.map(task => task.id === latest.id ? preferTaskSnapshot(task, latest) : task))} /><TaskFinalResult task={selectedRow.task} events={selectedTaskEvents} /></>}
              <div className="hbdr-task-detail-grid">
                <Info label="Cluster" value={selectedRow.cluster} />
                <Info label="Repository" value={selectedRow.repository} />
                <Info label="Progress" value={progressLabel(selectedRow)} />
                {!['backup', 'drill', 'restore', 'takeover', 'failover', 'failback'].includes(selectedRow.task.type) && <>
                  <Info label="Duration" value={taskDurationLabel(selectedRow)} />
                  <Info label="Started" value={selectedRow.createdAt || '-'} />
                  <Info label="Completed" value={selectedRow.completedAt || '-'} />
                </>}
              </div>

              {selectedRow.task.type === 'backup' && selectedRow.task.payload?.temporaryCleanup && (
                <TaskProcessTimeline task={selectedRow.task} events={selectedTaskEvents} />
              )}

              {!taskAbortPending(selectedRow.task) && (selectedRow.task.errorCode || selectedRow.task.errorMessage || taskFailureDetails(selectedRow.task, selectedTaskEvents).length > 0) && (
                <TaskErrorDetailBlock
                  failure={taskFailureSummary(selectedRow.task, selectedTaskEvents)}
                  details={taskFailureDetails(selectedRow.task, selectedTaskEvents)}
                />
              )}

              <div className="hbdr-task-detail-section">
                <div className="hbdr-task-detail-section-title">
                  <strong>Restore point relationship</strong>
                  <span>{selectedRow.restorePointState === 'available' ? 'Usable recovery artifact' : selectedRow.restorePointState === 'cleared' ? 'Task record retained after artifact cleanup' : selectedRow.restorePointState === 'pending' ? 'Waiting for task completion' : selectedRow.restorePointState === 'unresolved' ? selectedRow.restorePointLabel : 'No recovery artifact was created'}</span>
                </div>
                <div className="hbdr-task-detail-list">
                  <span>Restore point</span><strong>{selectedRow.point || selectedRow.restorePointState === 'unresolved' ? selectedRow.restorePointLabel : selectedRow.restorePointState}</strong>
                  <span>Velero backup</span><strong>{selectedRow.restorePointName}</strong>
                  <span>Point type</span><strong>{selectedRow.point?.pointType || '-'}</strong>
                  <span>Point completed</span><strong>{formatLocalDateTime(selectedRow.point?.completedAt) || '-'}</strong>
                </div>
              </div>

              <div className="hbdr-task-detail-section">
                <div className="hbdr-task-detail-section-title">
                  <strong>Task events</strong>
                  <span>{selectedTaskEvents.length} records</span>
                </div>
                <div className="hbdr-task-detail-events">
                  {selectedTaskEvents.length > 0 ? selectedTaskEvents.map(event => {
                    const errors = eventRestoreResultErrors(event);
                    return (
                      <section key={event.id}>
                        <div>
                          <strong className={event.level === 'error' ? 'is-error' : ''}>{(event.reason || event.level || 'event').replace(/_/g, ' ')}</strong>
                          <span>{formatLocalDateTime(event.createdAt) || '-'}</span>
                        </div>
                        <p>{event.message}</p>
                        {errors.length > 0 && (
                          <ul>
                            {errors.map((error, index) => <li key={`${index}-${error}`}>{error}</li>)}
                          </ul>
                        )}
                      </section>
                    );
                  }) : (
                    <p className="hbdr-task-detail-empty">No task events recorded.</p>
                  )}
                </div>
              </div>

              <details className="hbdr-task-detail-raw">
                <summary>Technical payload</summary>
                <pre>{JSON.stringify(selectedRow.task.payload || {}, null, 2)}</pre>
              </details>
                </div>
              </div>
              <div className="hbdr-filter-drawer-actions">
                <button type="button" onClick={() => setSelectedTaskId(null)}>Close</button>
              </div>
            </motion.aside>
          </div>
        )}
      </AnimatePresence>
    </>
  );
}
