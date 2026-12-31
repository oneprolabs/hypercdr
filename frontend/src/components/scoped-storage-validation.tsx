import { formatLocalDateTime } from '../lib/date-time';
import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { CheckCircle2, Eye, Loader2, Plus, RefreshCw, RotateCcw, Trash2 } from 'lucide-react';
import { apiGet, apiPost } from '../api/client';
import { abortTask } from '../api/tasks';
import { StorageValidationResultDetails, StorageValidationSteps, storageValidationStageLabels } from './storage-validation-result-details';
import { storageValidationTerminal, type SnapshotStorageTask, snapshotStorageRows } from './snapshot-storage-model';

export function useSnapshotStorageTasks(clusterId: string | undefined, enabled: boolean) {
  const path = clusterId ? `/api/v1/clusters/${encodeURIComponent(clusterId)}/storage-validation` : '';
  const [loaded, setLoaded] = useState<{ path: string; tasks: SnapshotStorageTask[] }>();
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const tasks = loaded?.path === path ? loaded.tasks : undefined;
  const active = tasks?.find(task => !storageValidationTerminal.has(task.status));
  const activeID = active?.id;
  const refresh = useCallback(async (signal?: AbortSignal) => {
    if (!path) return;
    const { tasks } = await apiGet<{ tasks: SnapshotStorageTask[] }>(path, signal);
    if (!signal?.aborted) setLoaded({ path, tasks: tasks.sort((a, b) => b.createdAt.localeCompare(a.createdAt)) });
  }, [path]);
  useEffect(() => {
    if (!enabled) {
      setLoaded(undefined);
      setError('');
      return;
    }
    const controller = new AbortController();
    const read = () => {
      void refresh(controller.signal).then(() => {
        if (!controller.signal.aborted) setError('');
      }, cause => {
        if (!controller.signal.aborted) setError(cause instanceof Error ? cause.message : String(cause));
      });
    };
    read();
    const timer = activeID ? window.setInterval(read, 2000) : undefined;
    return () => {
      controller.abort();
      if (timer !== undefined) window.clearInterval(timer);
    };
  }, [enabled, refresh, activeID]);

  const mutate = async (operation?: () => Promise<unknown>) => {
    setBusy(true);
    setError('');
    try {
      await operation?.();
      await refresh();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Storage check could not be updated.');
    } finally {
      setBusy(false);
    }
  };
  return { path, tasks, active, busy, error, mutate, retry: () => mutate() };
}

type Row = ReturnType<typeof snapshotStorageRows>[number];

function parseStorageParameters(raw: string): Record<string, string> | undefined {
  try {
    const values = JSON.parse(raw);
    if (values && !Array.isArray(values) && typeof values === 'object' &&
      Object.entries(values).every(([key, value]) => !!key && typeof value === 'string')) return values;
  } catch {
    return undefined;
  }
  return undefined;
}

function suggestBackupClassName(source: string, namesInUse: Set<string>) {
  const prefix = source.slice(0, 239).replace(/[.-]+$/, '');
  const start = Math.floor(Math.random() * 10000);
  for (let offset = 0; offset < 10000; offset++) {
    const suffix = String((start + offset) % 10000).padStart(4, '0');
    const name = `${prefix}-hypercdr-${suffix}`;
    if (!namesInUse.has(name)) return name;
  }
  return '';
}

function StorageSetupTable({ label, columns, children }: {
  label: string;
  columns: readonly (readonly [string, number])[];
  children: ReactNode;
}) {
  const scroll = useRef<HTMLDivElement>(null);
  const [widths, setWidths] = useState<Record<number, number>>({});
  const [available, setAvailable] = useState(0);
  useEffect(() => {
    const element = scroll.current;
    if (!element) return;
    const update = () => setAvailable(element.clientWidth);
    update();
    const observer = new ResizeObserver(update);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  const minimum = columns.reduce((sum, [, width]) => sum + width, 0);
  const spare = Math.max(0, available - minimum);
  const baseWidth = (index: number) => columns[index][1] + (index === columns.length - 1 ? 0 : spare * columns[index][1] / (minimum - columns[columns.length - 1][1]));
  const widthAt = (index: number) => widths[index] ?? baseWidth(index);
  const resize = (index: number, width: number) => setWidths(previous => ({
    ...previous, [index]: Math.max(64, Math.min(640, width)),
  }));
  const tableWidth = Math.max(available, columns.reduce((sum, _, index) => sum + widthAt(index), 0));
  return <div ref={scroll} className="hbdr-snapshot-storage-table-scroll">
    <table aria-label={label} className="hbdr-snapshot-storage-table hbdr-prepare-resizable-table" style={{ width: tableWidth }}>
      <colgroup>{columns.map(([name], index) => <col key={name} style={{ width: widthAt(index) }} />)}</colgroup>
      <thead><tr>{columns.map(([name], index) => <th key={name} scope="col">
        <span className="hbdr-prepare-cell-text" title={name}>{name}</span>
        {index !== columns.length - 1 && <span className="hbdr-prepare-column-resize" role="separator"
          tabIndex={0} aria-label={`Resize ${name} column`} aria-orientation="vertical"
          aria-valuemin={64} aria-valuemax={640} aria-valuenow={Math.round(widthAt(index))}
          onPointerDown={event => {
            if (event.button !== 0) return;
            const start = event.clientX;
            const width = event.currentTarget.parentElement?.getBoundingClientRect().width ?? widthAt(index);
            event.currentTarget.focus();
            event.currentTarget.setPointerCapture(event.pointerId);
            event.currentTarget.dataset.origin = String(start);
            event.currentTarget.dataset.width = String(width);
          }}
          onPointerMove={event => {
            if (event.currentTarget.hasPointerCapture(event.pointerId)) {
              resize(index, Number(event.currentTarget.dataset.width) + event.clientX - Number(event.currentTarget.dataset.origin));
            }
          }}
          onKeyDown={event => {
            if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
            event.preventDefault();
            resize(index, widthAt(index) + (event.key === 'ArrowRight' ? 16 : -16));
          }}
          onDoubleClick={() => setWidths(previous => {
            const next = { ...previous };
            delete next[index];
            return next;
          })} />}
      </th>)}</tr></thead>
      <tbody>{children}</tbody>
    </table>
  </div>;
}

const managedStorageColumns = [['StorageClass', 150], ['CSI driver', 100], ['Created from', 95], ['Created at', 125], ['Usage', 102], ['Actions', 100]] as const;
const snapshotSetupColumns = [['Business StorageClass', 115], ['CSI driver', 95], ['Volumes', 59], ['Snapshot class', 129], ['Backup StorageClass', 141], ['Status', 101], ['Actions', 115]] as const;

function StorageCellText({ children }: { children: string }) {
  return <span className="hbdr-prepare-cell-text" tabIndex={0} title={children}>{children}</span>;
}

export function ScopedStorageValidation({ rows, storage, loading, inventoryError, conflict, recheck, onSaved, otherClasses = [], showConfiguration = false, managementOnly = false }: {
  rows: Row[];
  storage: ReturnType<typeof useSnapshotStorageTasks>;
  loading: boolean;
  inventoryError: string;
  conflict: string;
  recheck: () => void;
  onSaved: () => void;
  showConfiguration?: boolean;
  managementOnly?: boolean;
  otherClasses?: { name: string; provisioner: string }[];
}) {
  const [expanded, setExpanded] = useState(false);
  const [reconfiguring, setReconfiguring] = useState(false);
  const [editingSavedRows, setEditingSavedRows] = useState<Record<string, boolean>>({});
  const [managingClasses, setManagingClasses] = useState(false);
  const [configurationKey, setConfigurationKey] = useState('');
  const configurationDialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const dialog = configurationDialog.current;
    if (configurationKey && dialog && !dialog.open) dialog.showModal();
    if (!configurationKey && dialog?.open) dialog.close();
  }, [configurationKey]);
  const [inlineCheck, setInlineCheck] = useState<{ key: string; id: string; saved?: boolean; saveError?: string }>();
  const [savingCheck, setSavingCheck] = useState(false);
  const [submittingApply, setSubmittingApply] = useState('');
  const saveInFlight = useRef(false);
  const [selectedRowKey, setSelectedRowKey] = useState('');
  const [confirmClear, setConfirmClear] = useState('');
  const [clearing, setClearing] = useState(false);
  const [checkingReset, setCheckingReset] = useState(false);
  const [clearError, setClearError] = useState('');
  const [classDetail, setClassDetail] = useState<{ rowKey: string; name: string }>();
  const detailRow = rows.find(row => row.key === classDetail?.rowKey);
  const detailName = classDetail?.name || '';
  const detailBusiness = parseStorageParameters(detailRow?.parameters || '{}') || {};
  const liveDetails = detailRow && Object.hasOwn(detailRow.backupDetails, detailName) ? detailRow.backupDetails[detailName] : undefined;
  const sameStorageClass = detailName === detailRow?.storageClass;
  const detailParameters = sameStorageClass ? detailBusiness : liveDetails ? liveDetails.parameters || {} : undefined;
  const [newClassName, setNewClassName] = useState('');
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [deletion, setDeletion] = useState<{ name: string; key: string; taskId?: string }>();
  const [deleteError, setDeleteError] = useState('');
  const deletionTask = storage.tasks?.find(task => task.id === deletion?.taskId);
  const [creation, setCreation] = useState<{
    name: string; key: string; taskId?: string; sourceName: string; triedNames: Set<string>;
    storageClass: string; selection: { namespace: string; pvc: string; temporaryParameters: Record<string, string>; templateStorageClass?: string };
  }>();
  const [editorCopySource, setEditorCopySource] = useState('');
  const [editorKey, setEditorKey] = useState('');

  const [dismissedChecks, setDismissedChecks] = useState<Record<string, string>>({});
  const [choices, setChoices] = useState<Record<string, string>>({});
  const isEditing = (row: Row) => !row.savedResult || !!editingSavedRows[row.key];
  const activeID = storage.active?.id;
  const checkingScope = !!activeID && rows.some(row => row.latest?.id === activeID);
  useEffect(() => {
    if (checkingScope) setExpanded(true);
  }, [checkingScope]);
  const [temporaryDrafts, setTemporaryDrafts] = useState<Record<string, { enabled: boolean; parameters: string; existing?: string }>>({});
  const [temporaryError, setTemporaryError] = useState('');
  const editorSource = rows.find(row => row.key === editorKey);
  const businessParameters = parseStorageParameters(editorSource?.parameters || '{}') || {};
  const sourceParameters = editorCopySource === editorSource?.storageClass
    ? businessParameters
    : editorSource?.backupDetails[editorCopySource]?.parameters || {};
  const [parameterRows, setParameterRows] = useState<{ name: string; value: string }[]>([]);
  const cancelEditor = () => {
    setTemporaryError('');
    setEditorKey('');
    if (showConfiguration) setConfigurationKey('');
  };

  const knownClassNames = new Set([
    ...otherClasses.map(item => item.name),
    ...rows.flatMap(row => [row.storageClass, ...Object.keys(row.existing)]),
  ]);
  const openClassEditor = (row: Row, parameters: Record<string, string>, sourceName: string) => {
    setEditorCopySource(sourceName);
    setParameterRows(Object.entries(parameters).map(([name, value]) => ({ name, value })));
    setNewClassName(suggestBackupClassName(sourceName, knownClassNames));
    setEditorKey(row.key);
    setTemporaryError('');
  };

  const displayedParameters = [
    ...Object.keys(sourceParameters).map(name => ({ name, index: parameterRows.findIndex(item => item.name === name) })),
    ...parameterRows.flatMap((item, index) => Object.hasOwn(sourceParameters, item.name) ? [] : [{ name: item.name, index }]),
  ];
  const requestCreation = useCallback(async (request: NonNullable<typeof creation>) => {
    setNewClassName(request.name);
    setCreation(request);
    try {
      const { task } = await apiPost<{ task: SnapshotStorageTask }>(storage.path, {
        sourceOnly: true,
        storageClasses: [request.storageClass],
        selection: { ...request.selection, newTemporaryClass: request.name },
      });
      setCreation({ ...request, taskId: task.id });
    } catch (cause) {
      setCreation(undefined);
      setTemporaryError(cause instanceof Error ? cause.message : 'The backup StorageClass could not be created.');
    }
  }, [storage.path]);

  const creationTask = storage.tasks?.find(task => task.id === creation?.taskId);
  useEffect(() => {
    if (!creation || !creationTask || !storageValidationTerminal.has(creationTask.status)) return;
    const result = creationTask.payload?.storageValidation?.results?.[0];
    const ownershipError = `temporary storage class ${creation.name} has a different owner`;
    const configurationError = `temporary storage class ${creation.name} does not match the requested configuration`;
    if (creationTask.status === 'failed' &&
      [ownershipError, configurationError].includes(creationTask.errorMessage || '')) {
      const triedNames = new Set([...creation.triedNames, creation.name]);
      const name = suggestBackupClassName(creation.sourceName, triedNames);
      if (name) {
        void requestCreation({ ...creation, name, triedNames, taskId: undefined }).then(() => storage.retry());
      } else {
        setCreation(undefined);
        setTemporaryError('No available names for this StorageClass template.');
      }
      return;
    }
    setCreation(undefined);
    if (creationTask.status !== 'succeeded' || result?.status !== 'created' || result.temporaryStorageClass !== creation.name) {
      setTemporaryError(creationTask.errorMessage || 'The backup StorageClass could not be created.');
      return;
    }
    if (!showConfiguration) {
      setTemporaryDrafts(previous => ({ ...previous, [creation.key]: { enabled: false, parameters: '', existing: creation.name } }));
    }
    setEditorKey('');
    setClassDetail(undefined);
    setManagingClasses(false);
    if (showConfiguration) setConfigurationKey('');
    recheck();
  }, [creation, creationTask, recheck, requestCreation, showConfiguration, storage]);
  useEffect(() => {
    if (!deletion || !deletionTask || !storageValidationTerminal.has(deletionTask.status)) return;
    setDeletion(undefined);
    if (deletionTask.status !== 'succeeded' || deletionTask.payload?.storageValidation?.results?.[0]?.status !== 'deleted') {
      setDeleteError(deletionTask.errorMessage || 'The backup StorageClass could not be deleted.');
      return;
    }
    setTemporaryDrafts(previous => Object.fromEntries(Object.entries(previous).filter(([, draft]) => draft.existing !== deletion.name)));
    setClassDetail(undefined);
    setConfirmDelete(false);
    if (showConfiguration) setConfigurationKey('');
    recheck();
  }, [deletion, deletionTask, recheck, showConfiguration]);

  const deleteClass = async (row: Row, name: string) => {
    const volume = row.volumes[0];
    setDeleteError('');
    setDeletion({ name, key: row.key });
    try {
      const { task } = await apiPost<{ task: SnapshotStorageTask }>(storage.path, {
        sourceOnly: true,
        storageClasses: [row.storageClass],
        selection: { namespace: volume.namespace, pvc: volume.name, deleteStorageClass: name },
      });
      setDeletion({ name, key: row.key, taskId: task.id });
      await storage.retry();
    } catch (cause) {
      setDeletion(undefined);
      const message = cause instanceof Error ? cause.message : 'The backup StorageClass could not be deleted.';
      const activeTask = /^backup StorageClass is in use: ([\w-]+) task ([\da-f-]+)$/i.exec(message);
      setDeleteError(activeTask
        ? `A ${activeTask[1]} task is running on this cluster. Wait for it to finish, then try deleting again. Task ID: ${activeTask[2]}.`
        : message);
    }
  };
  const refreshedProofs = useRef(new Set<string>());
  const newTemporaryProof = rows.find(row => row.latest?.status === 'succeeded' && row.result?.status === 'passed'
    && row.result.temporaryFingerprint && !row.canSave && !row.latest.payload?.snapshotStorageSavedAt && !refreshedProofs.current.has(row.latest.id))?.latest?.id;
  useEffect(() => {
    if (!newTemporaryProof || refreshedProofs.current.has(newTemporaryProof)) return;
    refreshedProofs.current.add(newTemporaryProof);
    recheck();
  }, [newTemporaryProof, recheck]);
  const pending = rows.filter(row => !row.ready);
  const changed = pending.filter(row => row.changed).length;

  const countLabel = (count: number) => `${count} storage configuration${count === 1 ? '' : 's'}`;
  const ready = rows.length > 0 && pending.length === 0 && !conflict;
  const rowChoices = (row: Row) => Object.keys(row.candidates).sort();
  const unavailableSnapshotNamespaces = [...new Set(rows.filter(row => rowChoices(row).length === 0).flatMap(row => row.volumes.map(volume => volume.namespace)))];
  const backupClassChoices = (row: Row) => Object.keys(row.existing)
    .filter(name => row.backupDetails[name]?.owned)
    .sort();
  const currentStage = storage.active?.payload?.storageValidation?.currentStage;
  const hasPendingProof = (row: Row) => row.canSave && dismissedChecks[row.key] !== row.latest?.id;
  const selectClass = (row: Row) => {
    const choicesForRow = rowChoices(row);
    const current = (!showConfiguration && hasPendingProof(row) ? row.result : row.savedResult)?.snapshotClass;
    return choicesForRow.includes(choices[row.key]) ? choices[row.key] : current && choicesForRow.includes(current) ? current : choicesForRow.length === 1 ? choicesForRow[0] : '';
  };
  const temporarySelection = (row: Row) => {
    const draft = temporaryDrafts[row.key];
    const prior = !showConfiguration && hasPendingProof(row) ? row.latest?.payload?.selection : undefined;
    return {
      temporaryParameters: draft ? (draft.enabled ? parseStorageParameters(draft.parameters) : undefined) : prior ? prior.temporaryParameters : row.savedParameters,
      existingTemporaryClass: draft ? draft.existing : prior ? prior.existingTemporaryClass : row.savedExisting,
    };
  };
  const canSaveSelection = (row: Row) => {
    const prior = row.latest?.payload?.selection;
    if ((!isEditing(row) && configurationKey !== row.key) || !hasPendingProof(row) || !row.result || selectClass(row) !== row.result.snapshotClass) return false;
    const next = temporarySelection(row);
    const signature = (values?: Record<string, string>) => values && JSON.stringify(Object.entries(values).sort(([a], [b]) => a.localeCompare(b)));
    return next.existingTemporaryClass === prior?.existingTemporaryClass &&
      signature(next.temporaryParameters) === signature(prior?.temporaryParameters);
  };
  const unchecked = pending.length - changed;
  const beginEditing = (row: Row) => {
    setChoices(previous => ({ ...previous, [row.key]: row.savedResult?.snapshotClass || '' }));
    setTemporaryDrafts(previous => ({
      ...previous,
      [row.key]: {
        enabled: !!row.savedParameters,
        parameters: JSON.stringify(row.savedParameters || {}),
        existing: row.savedExisting,
      },
    }));
    setEditingSavedRows(previous => ({ ...previous, [row.key]: true }));
  };
  const finishEditing = useCallback((key: string) => {
    setEditingSavedRows(previous => ({ ...previous, [key]: false }));
    setChoices(previous => {
      const next = { ...previous };
      delete next[key];
      return next;
    });
    setTemporaryDrafts(previous => {
      const next = { ...previous };
      delete next[key];
      return next;
    });
  }, []);
  const dismissCheck = (row: Row) => {
    const taskId = row.latest?.id;
    if (taskId) setDismissedChecks(previous => ({ ...previous, [row.key]: taskId }));
  };
  const cancelChanges = (row: Row) => {
    dismissCheck(row);
    finishEditing(row.key);
  };
  const start = (row: Row) => {
    const volume = row.volumes[0];
    const { temporaryParameters, existingTemporaryClass } = temporarySelection(row);
    setTemporaryError('');
    return storage.mutate(() => apiPost(storage.path, {
      sourceOnly: true, storageClasses: [row.storageClass],
      selection: { namespace: volume.namespace, pvc: volume.name, snapshotClass: selectClass(row), temporaryParameters, existingTemporaryClass },
    }));
  };
  const checkedTask = storage.tasks?.find(task => task.id === inlineCheck?.id);
  const checkedRow = rows.find(row => row.key === inlineCheck?.key);
  const checkPassed = !inlineCheck?.saved && !!checkedRow?.canSave && checkedRow.latest?.id === checkedTask?.id &&
    checkedTask?.status === 'succeeded';
  const saveInlineCheck = useCallback(async () => {
    if (!inlineCheck || !checkPassed || saveInFlight.current) return;
    saveInFlight.current = true;
    setSavingCheck(true);
    try {
      await apiPost(storage.path, { saveTaskId: inlineCheck.id });
      setInlineCheck({ ...inlineCheck, saved: true, saveError: undefined });
      await storage.retry();
      finishEditing(inlineCheck.key);
      onSaved();
    } catch (cause) {
      setInlineCheck({ ...inlineCheck, saveError: cause instanceof Error ? cause.message : 'Unable to save configuration.' });
    } finally {
      saveInFlight.current = false;
      setSavingCheck(false);
    }
  }, [checkPassed, finishEditing, inlineCheck, onSaved, storage]);
  useEffect(() => {
    if (checkPassed && !inlineCheck?.saveError) void saveInlineCheck();
  }, [checkPassed, inlineCheck?.saveError, saveInlineCheck]);
  const runInlineCheck = (row: Row) => {
    const volume = row.volumes[0];
    const selection = { namespace: volume.namespace, pvc: volume.name, snapshotClass: selectClass(row), ...temporarySelection(row) };
    setSubmittingApply(row.key);
    void storage.mutate(async () => {
      const { task } = await apiPost<{ task: SnapshotStorageTask }>(storage.path, { sourceOnly: true, storageClasses: [row.storageClass], selection });
      setInlineCheck({ key: row.key, id: task.id });
    }).finally(() => setSubmittingApply(''));
  };
  const showTable = rows.length > 0 && (!ready || expanded || reconfiguring || checkingScope || showConfiguration);
  const actionRow = rows.find(row => row.key === selectedRowKey);
  const clearRow = rows.find(row => !!confirmClear && row.savedTaskId === confirmClear);
  const checkReset = async (row: Row) => {
    if (!row.savedTaskId || checkingReset) return;
    setConfirmClear('');
    setClearError('');
    setCheckingReset(true);
    try {
      const result = await apiGet<{ status: string }>(`${storage.path}?resetTaskId=${encodeURIComponent(row.savedTaskId)}`);
      if (result.status !== 'can_reset') throw new Error('Unable to verify whether this configuration can be reset.');
      setConfirmClear(row.savedTaskId);
    } catch (cause) {
      setClearError(cause instanceof Error ? cause.message : 'Unable to verify whether this configuration can be reset.');
    } finally {
      setCheckingReset(false);
    }
  };
  const clearConfiguration = async () => {
    if (!clearRow?.savedTaskId || clearing) return;
    setClearing(true);
    setClearError('');
    try {
      await apiPost(storage.path, { clearTaskId: clearRow.savedTaskId });
      dismissCheck(clearRow);
      finishEditing(clearRow.key);
      setInlineCheck(undefined);
      setConfirmClear('');
      await storage.retry();
      onSaved();
    } catch (cause) {
      setConfirmClear('');
      setClearError(cause instanceof Error ? cause.message : 'Unable to clear configuration.');
    } finally {
      setClearing(false);
    }
  };
  const configuredRow = managementOnly ? actionRow : rows.find(row => row.key === configurationKey);
  const returnToParent = () => {
    if (!configurationKey) return false;
    if (creation || deletion || storage.busy || (storage.active && configuredRow?.latest?.id === storage.active.id)) return true;
    if (editorSource) {
      cancelEditor();
    } else if (detailRow) {
      setClassDetail(undefined);
      if (showConfiguration) setConfigurationKey('');
    } else if (managingClasses) {
      setManagingClasses(false);
    } else {
      if (configuredRow) cancelChanges(configuredRow);
      setConfigurationKey('');
    }
    return true;
  };
  const disabled = loading || !!inventoryError || storage.busy || !!storage.active;
  const retryable = (row: Row) => !!row.latest && dismissedChecks[row.key] !== row.latest.id &&
    (['failed', 'canceled', 'cancelled'].includes(row.latest.status) || row.result?.status === 'failed');
  const save = (row: Row) => {
    const task = row.latest;
    if (!task || !canSaveSelection(row)) return;
    void storage.mutate(async () => {
      await apiPost(storage.path, { saveTaskId: task.id });
      finishEditing(row.key);
      setConfigurationKey('');
      onSaved();
    });
  };
    const managementView = configuredRow && <section className="hbdr-snapshot-configuration" aria-label="Backup StorageClasses">
      <h3>Backup StorageClasses</h3>
      <p>{configuredRow.driver}</p>
      <div className="hbdr-snapshot-table-toolbar">
        {!managementOnly && <button className="hbdr-sv-refresh" type="button" onClick={() => setManagingClasses(false)}>Back to configuration</button>}
        <button className="hbdr-sv-refresh" type="button" disabled={disabled || !configuredRow.supportsExisting} onClick={() => openClassEditor(configuredRow, parseStorageParameters(configuredRow.parameters) || {}, configuredRow.storageClass)}><Plus size={14} aria-hidden="true" />New StorageClass</button>
      </div>
      <div className="hbdr-snapshot-storage-table-scroll"><table className="hbdr-snapshot-storage-table">
        <thead><tr><th scope="col">StorageClass</th><th scope="col">Source</th><th scope="col">Details</th></tr></thead>
        <tbody>{[configuredRow.storageClass, ...Object.keys(configuredRow.existing).sort()].map(name => <tr key={name}>
          <th scope="row">{name}</th>
          <td>{name === configuredRow.storageClass ? 'Business class' : configuredRow.backupDetails[name]?.owned ? 'HyperCDR managed' : 'External'}</td>
          <td><button className="hbdr-sv-refresh hbdr-snapshot-refresh-icon" type="button" aria-label={`View StorageClass details for ${name}`} onClick={() => {
            setDeleteError('');
            setConfirmDelete(false);
            setClassDetail({ rowKey: configuredRow.key, name });
          }}><Eye size={14} aria-hidden="true" /></button></td>
        </tr>)}</tbody>
      </table></div>
    </section>;
  const classView = (detailRow || editorSource) && <section className="hbdr-snapshot-config-class-view" aria-labelledby="hbdr-snapshot-editor-title">
      {detailRow && !editorSource && <>
        <header className="hbdr-snapshot-editor-header">
          <h3 id="hbdr-snapshot-editor-title">Backup StorageClass details</h3>
          <p className="hbdr-snapshot-editor-intro">{detailRow.driver}{liveDetails?.owned && <> · <span className="hbdr-snapshot-managed-label">HyperCDR managed</span></>}</p>
        </header>
        <div className="hbdr-snapshot-editor-body">
          {confirmDelete && <p role="status">Delete <strong>{detailName}</strong> from the cluster?</p>}
          {deleteError && <p role="alert">{deleteError}</p>}
          {liveDetails?.owned && rows.some(row => row.savedResult?.temporaryStorageClass === detailName || row.savedResult?.storageClass === detailName) && <p>This class is referenced by a saved backup configuration.</p>}
          <dl className="hbdr-snapshot-class-summary">
            <dt>Business StorageClass</dt><dd><code>{detailRow.storageClass}</code></dd>
            <dt>Backup StorageClass</dt><dd>{sameStorageClass ? 'Same as business' : <code>{detailName}</code>}</dd>
          </dl>
          {detailParameters ? <div className="hbdr-snapshot-parameter-scroll"><table className="hbdr-snapshot-parameter-table">
            <thead><tr><th scope="col">Parameter</th>{!sameStorageClass && <th scope="col">Business value</th>}<th scope="col">{sameStorageClass ? 'Value' : 'Backup value'}</th></tr></thead>
            <tbody>{[...new Set([...Object.keys(detailBusiness), ...Object.keys(detailParameters)])].sort().map(name => {
              const changed = !sameStorageClass && detailBusiness[name] !== detailParameters[name];
              return <tr key={name} className={changed ? 'hbdr-snapshot-parameter-changed' : undefined}>
                <th scope="row"><code>{name}</code></th>
                {!sameStorageClass && <td>{detailBusiness[name] ?? '—'}</td>}
                <td>{detailParameters[name] ?? '—'}{changed && <span className="sr-only"> (differs from business value)</span>}</td>
              </tr>;
            })}</tbody>
          </table></div> : <p>StorageClass parameters are unavailable. Refresh storage or upgrade the cluster Agent.</p>}
        </div>
        <footer className="hbdr-snapshot-editor-footer">
          <div className="hbdr-snapshot-storage-actions">
            <button className="hbdr-sv-refresh" type="button" disabled={!!deletion} onClick={() => {
              if (confirmDelete) setConfirmDelete(false);
              else { setClassDetail(undefined); if (showConfiguration) setConfigurationKey(''); }
            }}>{confirmDelete ? 'Cancel' : 'Close'}</button>
            {liveDetails?.owned && <button className="hbdr-sv-refresh" type="button" disabled={!!deletion || storage.busy || !!storage.active || rows.some(row => row.savedResult?.temporaryStorageClass === detailName || row.savedResult?.storageClass === detailName)} onClick={() => {
              if (confirmDelete) void deleteClass(detailRow, detailName);
              else setConfirmDelete(true);
            }}>{deletion ? 'Deleting…' : confirmDelete ? 'Confirm delete' : 'Delete StorageClass'}</button>}
          </div>
        </footer>
      </>}
      {editorSource && <form onSubmit={event => {
        event.preventDefault();
        if (creation || !editorSource) return;
        const names = parameterRows.map(item => item.name.trim());
        if (names.some(name => !name) || new Set(names).size !== names.length) {
          setTemporaryError('Enter a unique name for each parameter.');
          return;
        }
        const name = newClassName && !knownClassNames.has(newClassName) ? newClassName : suggestBackupClassName(editorCopySource, knownClassNames);
        if (!name) {
          setTemporaryError('No available names for this StorageClass template.');
          return;
        }
        const temporaryParameters = Object.fromEntries(parameterRows.map((item, index) => [names[index], item.value]));
        const volume = editorSource.volumes[0];
        setTemporaryError('');
        void requestCreation({
          name, key: editorSource.key, storageClass: editorSource.storageClass, sourceName: editorCopySource,
          triedNames: knownClassNames,
          selection: { namespace: volume.namespace, pvc: volume.name, templateStorageClass: editorCopySource !== editorSource.storageClass ? editorCopySource : undefined, temporaryParameters },
        }).then(() => storage.retry());
      }}>
        <header className="hbdr-snapshot-editor-header">
          <h3 id="hbdr-snapshot-editor-title">Create backup StorageClass</h3>

        </header>
        <div className="hbdr-snapshot-editor-body">
        <label className="hbdr-snapshot-storage-parameters"><span>Copy from</span>
          <select value={editorCopySource} disabled={!!creation} onChange={event => {
            const name = event.target.value;
            const parameters = name === editorSource.storageClass ? businessParameters : editorSource.backupDetails[name]?.parameters || {};
            setEditorCopySource(name);
            setNewClassName(suggestBackupClassName(name, knownClassNames));
            setParameterRows(Object.entries(parameters).map(([name, value]) => ({ name, value })));
            setTemporaryError('');
          }}>
            <option value={editorSource.storageClass}>{editorSource.storageClass} (business class)</option>
            {backupClassChoices(editorSource).map(name => <option key={name} value={name}>{name} (HyperCDR created)</option>)}
          </select>
        </label>
        <label className="hbdr-snapshot-storage-parameters"><span>StorageClass name</span>
          <input readOnly value={newClassName} />
        </label>
        <div className="hbdr-snapshot-parameter-scroll">
          <table className="hbdr-snapshot-parameter-table">
            <colgroup><col /><col /><col /><col className="hbdr-snapshot-parameter-action" /></colgroup>
            <thead><tr><th scope="col">Parameter</th><th scope="col">Source value</th><th scope="col">Backup value</th><th scope="col"><span className="sr-only">Action</span></th></tr></thead>
            <tbody>{displayedParameters.map(({ name, index }) => {
              const fromSource = Object.hasOwn(sourceParameters, name);
              const original = fromSource ? sourceParameters[name] : undefined;
              const item = parameterRows[index];
              const actionLabel = item ? `Remove ${name || `parameter ${index + 1}`}` : `Restore ${name}`;
              return <tr key={fromSource ? `source:${name}` : `new:${index}`}>
                <td>{fromSource ? <code>{name}</code> : <input aria-label={`Parameter ${index + 1} name`} value={name} onChange={event => {
                  const newName = event.target.value;
                  setParameterRows(rows => rows.map((row, i) => i === index ? { ...row, name: newName } : row));
                }} />}</td>
                <td><code>{original === undefined ? '—' : original === '' ? '(empty)' : original}</code></td>
                <td>{item ? <input aria-label={`Backup value for ${name || `parameter ${index + 1}`}`} value={item.value} onChange={event => {
                  const value = event.target.value;
                  setParameterRows(rows => rows.map((row, i) => i === index ? { ...row, value } : row));
                }} /> : <span className="hbdr-snapshot-parameter-removed">Removed</span>}</td>
                <td><button type="button" className="hbdr-sv-refresh hbdr-snapshot-parameter-icon" aria-label={actionLabel} title={actionLabel} onClick={() => {
                  setParameterRows(rows => item ? rows.filter((_, i) => i !== index) : [...rows, { name, value: original ?? '' }]);
                }}>{item ? <Trash2 size={14} aria-hidden="true" /> : <RotateCcw size={14} aria-hidden="true" />}</button></td>
              </tr>;
            })}</tbody>
          </table>
        </div>
        <button type="button" className="hbdr-sv-refresh" onClick={() => setParameterRows(rows => [...rows, { name: '', value: '' }])}>Add parameter</button>
        {temporaryError && <p role="alert">{temporaryError}</p>}
        </div>
        <footer className="hbdr-snapshot-editor-footer">
          <small>Run the snapshot check after creating the class.</small>
          <div className="hbdr-snapshot-storage-actions">
            <button className="hbdr-sv-refresh" type="button" disabled={!!creation} onClick={cancelEditor}>Cancel</button>
            <button className="hbdr-sv-refresh hbdr-snapshot-editor-apply" type="submit" disabled={!!creation || !!storage.active}>{creation ? 'Creating…' : showConfiguration ? 'Create' : 'Create and select'}</button>
          </div>
        </footer>
      </form>}
  </section>;
  const managedClasses = [...new Map(rows.flatMap(row => Object.entries(row.backupDetails)
    .filter(([, details]) => details.owned).map(([name, details]) => [name, { row, name, details }] as const))).values()];
  const activeInlineRow = rows.find(row => row.latest?.id === storage.active?.id && !!storage.active);
  const logRow = activeInlineRow || checkedRow;
  const logTask = activeInlineRow ? storage.active : checkedTask;
  const logResult = logTask?.payload?.storageValidation?.results?.[0];
  const logScroll = useRef<HTMLDivElement>(null);
  const logStages = logResult?.stages || logTask?.payload?.storageValidation?.stages;
  const logCurrent = logTask?.payload?.storageValidation?.currentStage;
  const logStatus = logTask?.status;
  const logTaskId = logTask?.id;
  const logProgress = logStages?.length;
  const logDismissed = !!logRow && !!logTask && dismissedChecks[logRow.key] === logTask.id;
  const inlineBusy = savingCheck || (!!inlineCheck && (!checkedTask || !storageValidationTerminal.has(checkedTask.status)));
  const inlineControlsDisabled = disabled || inlineBusy || clearing || checkingReset || (checkPassed && !inlineCheck?.saveError);
  const isReferencedBySavedConfig = (name: string) => rows.some(row =>
    row.savedResult?.temporaryStorageClass === name || row.savedResult?.storageClass === name);
  useEffect(() => {
    const log = logScroll.current;
    if (log) log.scrollTop = log.scrollHeight;
  }, [logTaskId, logProgress, logCurrent, logStatus, logDismissed]);
  const openManagement = (row: Row) => {
    setConfigurationKey(row.key);
    setManagingClasses(true);
  };
  return <section className="hbdr-snapshot-storage hbdr-storage-validation" aria-label="Snapshot backup check">
    {!managementOnly && !showConfiguration && <div className="hbdr-sv-detail-heading">
      <div><strong>Snapshot backup check</strong><p role="status">
        {loading ? 'Checking source storage…' : inventoryError || storage.error ? ''
          : !rows.length ? 'No data volumes to check in this scope.'
            : ready ? 'Snapshot backup is ready · Saved snapshot configuration will be used.'
              : [changed ? `${countLabel(changed)} changed` : '', unchecked ? `${countLabel(unchecked)} ${unchecked === 1 ? 'needs' : 'need'} checking` : '', rows.length - pending.length ? `${rows.length - pending.length} ready` : ''].filter(Boolean).join(' · ')}
      </p></div>
      <div className="hbdr-snapshot-storage-actions">
      {ready && !showConfiguration ? <>
        <button className="hbdr-sv-refresh" type="button" aria-expanded={expanded || reconfiguring} onClick={() => { setExpanded(!(expanded || reconfiguring)); setReconfiguring(false); }}>{expanded || reconfiguring ? 'Hide details' : 'View details'}</button>
        {!reconfiguring && <button className="hbdr-sv-refresh" type="button" onClick={() => setReconfiguring(true)}>Reconfigure</button>}
      </> : (inventoryError || storage.error || !!rows.length) && <button className="hbdr-sv-refresh hbdr-snapshot-refresh-icon" type="button" aria-label="Refresh storage" title="Refresh storage" disabled={storage.busy || loading} onClick={() => { recheck(); void storage.retry(); }}><RefreshCw size={14} aria-hidden="true" /></button>}
      </div>
    </div>}
    {(inventoryError || storage.error || conflict) && <p role="alert">{inventoryError || storage.error || conflict}</p>}
    {!configuredRow && rows.some(row => !!row.driver && !row.supportsExisting && !!Object.keys(row.candidates).length) && <p>Upgrade the cluster Agent to select an existing backup StorageClass.</p>}
    {managementOnly && !classView && rows.length > 0 && <label className="hbdr-snapshot-storage-parameters">Business StorageClass and CSI driver
      <select value={actionRow?.key || ''} onChange={event => setSelectedRowKey(event.target.value)}>
        <option value="">Select storage</option>
        {rows.map(row => <option key={row.key} value={row.key}>{row.storageClass} · {row.driver || 'Unavailable'}</option>)}
      </select>
    </label>}
    {showTable && !managementOnly && !showConfiguration && <>
      <div className="hbdr-snapshot-table-toolbar" role="group" aria-label="Storage configuration actions">
        <button className="hbdr-sv-refresh" type="button" disabled={!actionRow || loading || !!inventoryError || storage.busy} onClick={() => {
          if (!actionRow) return;
          if (actionRow.savedResult && actionRow.latest?.id !== storage.active?.id) beginEditing(actionRow);
          setConfigurationKey(actionRow.key);
        }}>Configure</button>
      </div>
      <div className="hbdr-snapshot-storage-table-scroll">
        <table className="hbdr-snapshot-storage-table">
          <thead><tr><th scope="col"><span className="sr-only">Select</span></th>{['Business StorageClass', 'CSI driver', 'Volumes', 'Snapshot class', 'Backup StorageClass', 'Status'].map(label => <th scope="col" key={label}>{label}</th>)}</tr></thead>
          <tbody>{rows.map(row => <tr key={row.key} className={selectedRowKey === row.key ? 'is-selected' : undefined}>
            <td className="hbdr-snapshot-row-select"><input type="checkbox" aria-label={`Select ${row.storageClass}, ${row.driver || 'driver unavailable'}`} checked={selectedRowKey === row.key} onChange={event => setSelectedRowKey(event.target.checked ? row.key : '')} /></td>
            <th scope="row">{row.storageClass || 'Unknown'}</th><td>{row.driver || 'Unavailable'}</td><td>{row.volumes.length}</td>
            <td>{row.savedResult?.snapshotClass || '—'}</td>
            <td>{row.savedResult ? row.savedResult.temporaryStorageClass || row.storageClass : '—'}</td>
            <td>{row.ready ? 'Configured' : row.changed ? 'Needs recheck' : 'Not configured'}</td>
          </tr>)}</tbody>
        </table>
      </div>
    </>}
    {showConfiguration && <div className="hbdr-prepare-storage-steps">
      <section className="hbdr-prepare-storage-step">
        <div className="hbdr-prepare-storage-step-heading">
          <span aria-hidden="true">1</span>
          <h3>Create a HyperCDR backup StorageClass</h3>
          <button className="hbdr-sv-refresh" type="button" title={!rows.some(row => row.supportsExisting) ? 'No business StorageClass is available for creating a backup class. Check Agent inventory and permissions.' : inlineControlsDisabled ? 'Wait for the current storage operation to finish.' : undefined} disabled={inlineControlsDisabled || !rows.some(row => row.supportsExisting)} onClick={() => {
            const row = rows.find(item => item.supportsExisting && item.requiresBackupStorageClass && backupClassChoices(item).length === 0)
              || (actionRow?.supportsExisting ? actionRow : rows.find(item => item.supportsExisting));
            if (!row) return;
            openManagement(row);
            openClassEditor(row, parseStorageParameters(row.parameters) || {}, row.storageClass);
          }}><Plus size={14} aria-hidden="true" />New</button>
        </div>
        <p className="hbdr-prepare-step-description">Only HyperCDR-created classes are shown. A business StorageClass with Delete reclaim policy can also be used.</p>
        <StorageSetupTable label="HyperCDR backup StorageClasses" columns={managedStorageColumns}>
          {managedClasses.length ? managedClasses.map(({ row, name, details }) => {
            const blockReason = isReferencedBySavedConfig(name) ? 'This class is used by a saved backup configuration.'
              : inlineControlsDisabled ? 'Wait for the current storage operation to finish.' : '';
            return <tr key={name}>
            <th scope="row"><StorageCellText>{`${name} (HyperCDR created)`}</StorageCellText></th>
            <td><StorageCellText>{row.driver}</StorageCellText></td><td><StorageCellText>{row.storageClass}</StorageCellText></td>
            <td><StorageCellText>{details.createdAt ? formatLocalDateTime(details.createdAt) : '—'}</StorageCellText></td>
            <td><StorageCellText>{isReferencedBySavedConfig(name) ? 'In use' : 'No reference'}</StorageCellText></td>
            <td><div className="hbdr-prepare-row-actions"><button className="hbdr-prepare-text-action" type="button" aria-label={`View StorageClass details for ${name}`} onClick={() => {
              openManagement(row);
              setConfirmDelete(false);
              setDeleteError('');
              setClassDetail({ rowKey: row.key, name });
            }}>View</button>
              <span className="hbdr-prepare-delete-trigger" title={blockReason || 'Delete StorageClass'}
                tabIndex={blockReason ? 0 : undefined} aria-label={blockReason || undefined}>
                <button className="hbdr-prepare-text-action" type="button" aria-label={`Delete StorageClass ${name}`}
                  disabled={!!blockReason} onClick={() => {
                    openManagement(row);
                    setDeleteError('');
                    setClassDetail({ rowKey: row.key, name });
                    setConfirmDelete(true);
                  }}>Delete</button>
              </span></div></td>
          </tr>}) : <tr><td colSpan={6}>No HyperCDR backup StorageClasses.</td></tr>}
        </StorageSetupTable>
      </section>
      <section className="hbdr-prepare-storage-step">
        <div className="hbdr-prepare-storage-step-heading">
          <span aria-hidden="true">2</span><h3>Configure and check CSI snapshot sync</h3>
        </div>
        {rows.some(row => row.requiresBackupStorageClass) && <p className="hbdr-prepare-storage-sharing">
          Business StorageClasses with Retain need a separate backup class so temporary volumes are deleted after use.
          If no backup class is listed, click <strong>New</strong> above to create one. Select the snapshot class and backup class,
          then click <strong>Apply</strong>. Existing application volumes keep their reclaim policy.
        </p>}
        <p className="hbdr-prepare-storage-sharing">Within a cluster, applications with the same business StorageClass and CSI driver share the latest saved snapshot settings.</p>
        <StorageSetupTable label="CSI snapshot configuration" columns={snapshotSetupColumns}>
          {rows.map(row => {
            const selection = temporarySelection(row);
            const backupName = selection.existingTemporaryClass || '';
            const selected = selectClass(row);
            const snapshotChoices = rowChoices(row);
            const backupChoices = backupClassChoices(row);
            const needsBackupClass = row.requiresBackupStorageClass && !selection.temporaryParameters && !backupChoices.includes(backupName);
            const checking = activeInlineRow?.key === row.key;
            const applying = submittingApply === row.key || checking || (inlineCheck?.key === row.key &&
              (inlineBusy || (checkPassed && !inlineCheck.saveError)));
            const draftChanged = !!row.savedResult && (selected !== row.savedResult.snapshotClass || backupName !== (row.savedExisting || '') || (!!row.savedParameters && !selection.temporaryParameters));
            return <tr key={row.key}>
              <th scope="row"><StorageCellText>{row.storageClass || 'Unknown'}</StorageCellText></th><td><StorageCellText>{row.driver || 'Unavailable'}</StorageCellText></td>
              <td title={row.volumes.map(volume => `${volume.namespace}/${volume.name}`).join(', ')}>{row.volumes.length} PVC{row.volumes.length === 1 ? '' : 's'}</td>
              <td>{snapshotChoices.length === 0 ? <span className="hbdr-prepare-snapshot-unavailable">Unavailable</span> : <select title={selected || undefined} aria-label={`Snapshot class for ${row.storageClass}`} value={selected} disabled={inlineControlsDisabled} onChange={event => {
                setClearError('');
                setConfirmClear('');
                dismissCheck(row);
                setInlineCheck(undefined);
                setChoices(previous => ({ ...previous, [row.key]: event.target.value }));
              }}><option value="" disabled>Select a snapshot class</option>{snapshotChoices.map(name => <option key={name}>{name}</option>)}</select>}</td>
              <td><select title={selection.temporaryParameters ? row.savedResult?.temporaryStorageClass || 'Dedicated class' : backupName || (row.requiresBackupStorageClass ? 'Select a backup StorageClass' : `${row.storageClass} (business class)`)} aria-label={`Backup StorageClass for ${row.storageClass}`} value={selection.temporaryParameters ? '__saved_parameters__' : backupName} disabled={inlineControlsDisabled || !row.supportsExisting || (row.requiresBackupStorageClass && backupChoices.length === 0)} onChange={event => {
                setClearError('');
                setConfirmClear('');
                dismissCheck(row);
                setInlineCheck(undefined);
                setTemporaryDrafts(previous => ({ ...previous, [row.key]: { enabled: false, parameters: '', existing: event.target.value || undefined } }));
              }}><option value="" disabled={row.requiresBackupStorageClass}>{row.requiresBackupStorageClass ? 'Select a backup class' : `${row.storageClass} (business class)`}</option>
                {selection.temporaryParameters && <option value="__saved_parameters__" disabled>{row.savedResult?.temporaryStorageClass || 'Dedicated class'}</option>}
                {backupName && !backupClassChoices(row).includes(backupName) && <option value={backupName} disabled>{backupName} (Previous selection)</option>}
                {backupClassChoices(row).map(name => <option key={name} value={name}>{name} (HyperCDR created)</option>)}
              </select></td>
              <td><span className="hbdr-prepare-config-status" aria-live="polite"
                data-state={applying ? 'applying' : draftChanged || row.changed ? 'pending' : row.ready ? 'ready' : 'empty'}
                title={draftChanged ? 'The saved configuration remains in use until the changes are applied.' : undefined}>
                {applying ? 'Applying…' : needsBackupClass ? 'Backup class required' : draftChanged ? 'Unsaved changes' : row.ready ? 'Configured' : row.changed ? 'Needs recheck' : 'Not configured'}
              </span></td>
              <td><div className="hbdr-prepare-row-actions">
                {checking ? <button className="hbdr-prepare-text-action" type="button" disabled={storage.busy || storage.active?.status === 'canceling'}
                  onClick={() => { if (storage.active) void storage.mutate(() => abortTask(storage.active!.id)); }}>
                  <Loader2 size={13} className="animate-spin" aria-hidden="true" />{storage.active?.status === 'canceling' ? 'Canceling…' : 'Cancel apply'}
                </button> : <button className="hbdr-prepare-text-action" type="button" disabled={inlineControlsDisabled || !selected || needsBackupClass || (row.ready && !draftChanged)}
                  aria-label={`Apply ${row.storageClass}, ${row.driver}`} onClick={() => { setConfirmClear(''); setClearError(''); runInlineCheck(row); }}>Apply</button>}
                {row.savedTaskId && !checking && <button className="hbdr-prepare-text-action" type="button" disabled={inlineControlsDisabled}
                  aria-label={`Reset configuration for ${row.storageClass}`} title="Clear saved configuration"
                  onClick={() => void checkReset(row)}>Reset</button>}
              </div></td>
            </tr>;
          })}
        </StorageSetupTable>
        {unavailableSnapshotNamespaces.length > 0 && <aside className="hbdr-prepare-snapshot-guidance" role="status">
          <strong>Some volumes have no usable snapshot class.</strong>
          <p>{unavailableSnapshotNamespaces.join(', ')}</p>
          <p>Configure a compatible snapshot class, or choose <strong>Skip CSI snapshot setup for now</strong> and use <strong>File-level backup</strong> in DR setup.</p>
        </aside>}
        {checkingReset && <p role="status">Checking plan usage…</p>}
        {clearing && <p role="status">Resetting configuration…</p>}
        {clearError && <div className="hbdr-prepare-clear-confirm">
          <p className="hbdr-prepare-reset-error" role="alert">{clearError}</p>
        </div>}
        {clearRow && !clearing && <div className="hbdr-prepare-clear-confirm" role="group" aria-label="Confirm clear configuration">
          <p>Reset the shared CSI settings for <strong>{clearRow.storageClass}</strong>? The backup StorageClass will be kept.</p>
          <div className="hbdr-prepare-storage-toolbar">
            <button className="hbdr-sv-refresh" type="button" disabled={inlineControlsDisabled} onClick={() => void clearConfiguration()}>Confirm reset</button>
            <button className="hbdr-sv-refresh" type="button" disabled={clearing} onClick={() => setConfirmClear('')}>Cancel</button>
          </div>
        </div>}
        <section className="hbdr-prepare-check-log" aria-label="Snapshot check log">
          <h4>Snapshot check log{logRow && <span> · {logRow.storageClass} ({logRow.driver})</span>}</h4>
          <div ref={logScroll} tabIndex={0} className="hbdr-prepare-check-log-scroll">
            {logTask && !logDismissed ? <>
              <StorageValidationSteps showStartTime stages={logStages || []}
                currentStage={activeInlineRow ? logTask.payload?.storageValidation?.currentStage || 'prerequisites' : undefined} />
              {logTask.status === 'canceled' || logTask.status === 'cancelled' ? <p>Check canceled.</p> : null}
              {logTask.errorMessage && <p role="alert">{logTask.errorMessage}</p>}
              {logTask.status === 'failed' && !logTask.errorMessage && !logResult?.error && !logResult?.cleanupError &&
                <p role="alert">{logStages?.find(stage => stage.error)?.error || 'Snapshot check failed.'}</p>}
              {logTask.status === 'succeeded' && logResult?.status === 'passed' && !inlineCheck?.saved && !logTask.payload?.snapshotStorageSavedAt && !checkPassed &&
                <p role="alert">Storage changed during the check. Apply the settings again to rerun the check.</p>}
              {logResult?.error && logResult.error !== logTask.errorMessage && <p role="alert">{logResult.error}</p>}
              {logResult?.cleanupError && <p role="alert">{logResult.cleanupError}</p>}
            </> : <p>{logRow ? 'No check run for this selection.' : 'Select Apply on a row to see its activity.'}</p>}
          </div>
          {checkedTask?.payload?.snapshotStorageSavedAt && <p role="status">Configuration applied.</p>}
          {savingCheck && <p role="status">Check passed. Saving configuration…</p>}
          {inlineCheck?.saveError && <div className="hbdr-prepare-check-confirm">
            <div><strong>Check passed, but saving failed</strong>
              <p className="hbdr-prepare-storage-error" role="alert">{inlineCheck.saveError}</p>
            </div>
            {checkPassed && <button className="hbdr-sv-refresh" type="button" disabled={savingCheck || disabled}
              onClick={() => void saveInlineCheck()}>Retry save</button>}
          </div>}
        </section>
      </section>
    </div>}
    {managementOnly && (classView || managementView)}
    {!managementOnly && <dialog ref={configurationDialog} className="hbdr-snapshot-storage-editor hbdr-snapshot-config-dialog" aria-label="Configure storage" onCancel={event => {
      event.preventDefault();
      returnToParent();
    }}>
      <button className="hbdr-sv-refresh hbdr-snapshot-config-close" type="button" aria-label="Close storage configuration"
        disabled={storage.busy || !!creation || !!deletion || (!!storage.active && configuredRow?.latest?.id === storage.active.id)}
        onClick={returnToParent}>Close</button>
    {configuredRow && !managementOnly && !managingClasses && [configuredRow].map(row => {
          const running = storage.active?.id === row.latest?.id && !!storage.active;
          const selected = selectClass(row);
          const candidates = rowChoices(row);
          const draft = temporaryDrafts[row.key];
          const editable = true;
          const canSave = canSaveSelection(row);
          const dedicated = (editable && hasPendingProof(row) ? row.result : row.savedResult)?.temporaryStorageClass || row.storageClass;
          const details = row.ready && !row.canSave ? row.savedResult : row.result;
          const currentTemporary = temporarySelection(row);
          const savedBackupClass = row.savedResult?.temporaryStorageClass || row.storageClass;
          const detailClass = editable ? currentTemporary.existingTemporaryClass || (currentTemporary.temporaryParameters ? dedicated : row.storageClass) : dedicated;
          const copiedClassValue = "__copied_class__";
          const checkDismissed = !!row.latest && dismissedChecks[row.key] === row.latest.id;
          const failed = !checkDismissed && (row.latest?.status === 'failed' || row.result?.status === 'failed');
          const canceled = !checkDismissed && (row.latest?.status === 'canceled' || row.latest?.status === 'cancelled');
          return <section key={row.key} className="hbdr-snapshot-configuration hbdr-snapshot-config-single" aria-label="Configure storage">
            <header className="hbdr-snapshot-config-header">
              <h3>Configure storage</h3>
              <dl>
                <div><dt>Business StorageClass</dt><dd>{row.storageClass || 'Unknown'}</dd></div>
                <div><dt>CSI driver</dt><dd>{row.driver || 'Unavailable'}</dd></div>
                <div><dt>Volumes ({row.volumes.length})</dt><dd>{row.volumes.map(volume => `${volume.namespace}/${volume.name}`).join(', ')}</dd></div>
                <div><dt>Configuration status</dt><dd>{row.ready ? 'Configured' : row.changed ? 'Needs recheck' : 'Not configured'}</dd></div>
              </dl>
            </header>
            <div className="hbdr-snapshot-config-fields">
              <label className="hbdr-snapshot-config-field"><span>Snapshot class</span>
                <select aria-label={`Snapshot class for ${row.storageClass}`} value={selected} disabled={disabled || !candidates.length} onChange={event => {
                  dismissCheck(row);
                  setChoices(previous => ({ ...previous, [row.key]: event.target.value }));
                }}>
                  {!selected && <option value="" disabled>{candidates.length ? 'Select a snapshot class' : 'No compatible snapshot class'}</option>}
                  {candidates.map(name => <option key={name}>{name}</option>)}
                </select>
              </label>
              <div className="hbdr-snapshot-config-field"><span>Backup StorageClass</span><div className="hbdr-snapshot-config-backup">
                {editable && row.supportsExisting ? <select aria-label={`Backup StorageClass for ${row.storageClass}`} value={currentTemporary.temporaryParameters ? copiedClassValue : currentTemporary.existingTemporaryClass || ''} disabled={disabled} onChange={event => {
                  if (event.target.value === copiedClassValue) return;
                  dismissCheck(row);
                  const existing = event.target.value || undefined;
                  setTemporaryDrafts(previous => ({ ...previous, [row.key]: { enabled: false, parameters: '', existing } }));
                }}><option value="">{row.storageClass} (business class)</option>{currentTemporary.existingTemporaryClass && !backupClassChoices(row).includes(currentTemporary.existingTemporaryClass) && <option value={currentTemporary.existingTemporaryClass} disabled>{currentTemporary.existingTemporaryClass} (Previous selection)</option>}{currentTemporary.temporaryParameters && <option value={copiedClassValue} disabled>{draft?.enabled ? 'Dedicated class pending check' : dedicated}</option>}{backupClassChoices(row).map(name => <option key={name} value={name}>{name} (HyperCDR created)</option>)}</select>
                  : canSave ? dedicated : draft?.enabled ? 'Dedicated class pending check' : draft?.existing || (draft ? row.storageClass : dedicated || 'Unavailable')}
                {editable && !row.supportsExisting && !!currentTemporary.temporaryParameters && <button className="hbdr-sv-refresh" type="button" disabled={disabled} onClick={() => setTemporaryDrafts(previous => ({ ...previous, [row.key]: { enabled: false, parameters: '' } }))}>Use business class</button>}
                <button className="hbdr-sv-refresh" type="button" disabled={disabled} onClick={() => setManagingClasses(true)}>Manage classes</button>
              </div></div>
              {row.savedResult && detailClass !== savedBackupClass && <p className="hbdr-snapshot-config-current">Currently used for backups: <strong>{savedBackupClass}</strong></p>}
            </div>
            <div className="hbdr-snapshot-config-check">
              <h4>Snapshot check log{logRow && <span> · {logRow.storageClass} ({logRow.driver})</span>}</h4>
            <p role="status" className="hbdr-snapshot-row-status">{running ? <><Loader2 size={13} className="animate-spin" aria-hidden="true" />{(currentStage && storageValidationStageLabels[currentStage]) || 'Checking…'}</>
              : canSave ? 'Passed · Save required' : failed ? 'Check failed' : canceled ? 'Check canceled' : 'Needs check'}</p>
            <div className="hbdr-sv-detail hbdr-snapshot-config-result">
              {running && <StorageValidationSteps stages={storage.active?.payload?.storageValidation?.stages || []} currentStage={currentStage || 'prerequisites'} />}
              {!checkDismissed && row.latest?.errorMessage && <p role="alert">{row.latest.errorMessage}</p>}
              {!candidates.length && <p>{row.volumes.find(volume => volume.reason)?.reason || 'No eligible snapshot class for this driver.'}</p>}
              {!running && !checkDismissed && details && (failed || canSave || row.ready) && <StorageValidationResultDetails result={details} />}
            </div>
            </div>
            <footer className="hbdr-snapshot-storage-actions">
              <button className="hbdr-sv-refresh" type="button" disabled={running || storage.busy} onClick={returnToParent}>Cancel changes</button>
              <button className="hbdr-sv-refresh" type="button"
                disabled={running ? storage.busy || storage.active?.status === 'canceling' : disabled || !selected}
                onClick={() => {
                  if (running && storage.active) void storage.mutate(() => abortTask(storage.active!.id));
                  else void start(row);
                }}>{running ? 'Cancel check' : canSave || retryable(row) ? 'Check again' : 'Check'}</button>
              <button className="hbdr-sv-refresh hbdr-snapshot-editor-apply" type="button" disabled={disabled || !canSave} onClick={() => save(row)}>Save and use</button>
            </footer>
          </section>;
    })}
      {managingClasses && (classView || managementView)}
    </dialog>}

    {!managementOnly && !showConfiguration && !!otherClasses.length && (!ready || expanded || reconfiguring) && <details className="hbdr-snapshot-storage-other">
      <summary>Other StorageClasses ({otherClasses.length}) · No configuration required</summary>
      <div className="hbdr-snapshot-storage-table-scroll"><table className="hbdr-snapshot-storage-table">
        <thead><tr><th scope="col">StorageClass</th><th scope="col">Provisioner</th></tr></thead>
        <tbody>{otherClasses.map(item => <tr key={item.name}><th scope="row">{item.name}</th><td>{item.provisioner}</td></tr>)}</tbody>
      </table></div>
    </details>}
  </section>;
}
