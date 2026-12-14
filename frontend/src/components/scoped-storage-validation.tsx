import { formatLocalDateTime } from '../lib/date-time';
import { useCallback, useEffect, useRef, useState } from 'react';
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
  const [inlineCheck, setInlineCheck] = useState<{ key: string; id: string; saveError?: string }>();
  const savingCheck = useRef('');
  const [managedSelection, setManagedSelection] = useState('');
  const [selectedRowKey, setSelectedRowKey] = useState('');
  const [confirmClear, setConfirmClear] = useState('');
  const [clearing, setClearing] = useState(false);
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
  const currentStage = storage.active?.payload?.storageValidation?.currentStage;
  const hasPendingProof = (row: Row) => row.canSave && dismissedChecks[row.key] !== row.latest?.id;
  const selectClass = (row: Row) => {
    const choicesForRow = rowChoices(row);
    const current = (hasPendingProof(row) ? row.result : row.savedResult)?.snapshotClass;
    return choicesForRow.includes(choices[row.key]) ? choices[row.key] : current && choicesForRow.includes(current) ? current : choicesForRow.length === 1 ? choicesForRow[0] : '';
  };
  const temporarySelection = (row: Row) => {
    const draft = temporaryDrafts[row.key];
    const prior = hasPendingProof(row) ? row.latest?.payload?.selection : undefined;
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
  const finishEditing = (key: string) => {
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
  };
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
  const saveInlineCheck = useCallback(async (check: NonNullable<typeof inlineCheck>) => {
    savingCheck.current = check.id;
    try {
      await apiPost(storage.path, { saveTaskId: check.id });
    } catch (cause) {
      setInlineCheck({ ...check, saveError: cause instanceof Error ? cause.message : 'Unable to save configuration.' });
      return;
    }
    setInlineCheck(undefined);
    void storage.mutate();
    onSaved();
  }, [onSaved, storage]);
  const checkedTask = storage.tasks?.find(task => task.id === inlineCheck?.id);
  const checkPassed = checkedTask?.status === 'succeeded' && checkedTask.payload?.storageValidation?.results?.[0]?.status === 'passed';
  useEffect(() => {
    if (inlineCheck && checkPassed && savingCheck.current !== inlineCheck.id) void saveInlineCheck(inlineCheck);
  }, [checkPassed, inlineCheck, saveInlineCheck]);
  const runInlineCheck = (row: Row) => {
    const volume = row.volumes[0];
    const selection = { namespace: volume.namespace, pvc: volume.name, snapshotClass: selectClass(row), ...temporarySelection(row) };
    void storage.mutate(async () => {
      const { task } = await apiPost<{ task: SnapshotStorageTask }>(storage.path, { sourceOnly: true, storageClasses: [row.storageClass], selection });
      setInlineCheck({ key: row.key, id: task.id });
    });
  };
  const showTable = rows.length > 0 && (!ready || expanded || reconfiguring || checkingScope || showConfiguration);
  const actionRow = rows.find(row => row.key === selectedRowKey);
  const clearConfiguration = async () => {
    if (!actionRow?.savedTaskId || clearing || actionRow.savedTaskId !== confirmClear) return;
    setClearing(true);
    setClearError('');
    try {
      await apiPost(storage.path, { clearTaskId: actionRow.savedTaskId });
      dismissCheck(actionRow);
      finishEditing(actionRow.key);
      setInlineCheck(undefined);
      setConfirmClear('');
      await storage.retry();
      onSaved();
    } catch (cause) {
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
            {Object.keys(editorSource.existing).filter(name => Object.hasOwn(editorSource.backupDetails, name)).sort().map(name => <option key={name} value={name}>{name}{editorSource.backupDetails[name]?.owned ? ' (HyperCDR created)' : ''}</option>)}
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
  const selectedManagedClass = managedClasses.find(item => item.name === managedSelection);
  const logRow = activeInlineRow || rows.find(row => row.key === inlineCheck?.key) || actionRow;
  const logTask = logRow?.latest;
  const logResult = logRow?.result;
  const logScroll = useRef<HTMLDivElement>(null);
  const logStages = logResult?.stages || logTask?.payload?.storageValidation?.stages;
  const logCurrent = logTask?.payload?.storageValidation?.currentStage;
  const logStatus = logTask?.status;
  const logTaskId = logTask?.id;
  const logProgress = logStages?.length;
  const logDismissed = !!logRow && !!logTask && dismissedChecks[logRow.key] === logTask.id;
  const inlineBusy = !!inlineCheck && (!checkedTask || !storageValidationTerminal.has(checkedTask.status) || (checkPassed && !inlineCheck.saveError));
  const inlineControlsDisabled = disabled || inlineBusy || clearing;
  const isReferencedBySavedConfig = (name: string) => rows.some(row =>
    row.savedResult?.temporaryStorageClass === name || row.savedResult?.storageClass === name);
  const deleteBlockReason = !selectedManagedClass ? '' :
    isReferencedBySavedConfig(managedSelection)
      ? 'This class is used by a saved backup configuration.'
      : inlineControlsDisabled ? 'Wait for the current storage operation to finish.' : '';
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
          <div><h3>Create a HyperCDR backup StorageClass</h3><p>Only HyperCDR-created classes are shown. You can also use the business StorageClass.</p></div>
        </div>
        <div className="hbdr-prepare-storage-toolbar">
          <button className="hbdr-sv-refresh" type="button" disabled={inlineControlsDisabled || !rows.some(row => row.supportsExisting)} onClick={() => {
            const row = actionRow?.supportsExisting ? actionRow : rows.find(item => item.supportsExisting);
            if (!row) return;
            openManagement(row);
            openClassEditor(row, parseStorageParameters(row.parameters) || {}, row.storageClass);
          }}><Plus size={14} aria-hidden="true" />New</button>
          <span className="hbdr-prepare-delete-trigger" title={deleteBlockReason || undefined}
            tabIndex={deleteBlockReason ? 0 : undefined} aria-label={deleteBlockReason ? `Delete unavailable. ${deleteBlockReason}` : undefined}>
          <button className="hbdr-sv-refresh" type="button" disabled={!selectedManagedClass || !!deleteBlockReason}
            onClick={() => {
              if (!selectedManagedClass) return;
              openManagement(selectedManagedClass.row);
              setDeleteError('');
              setClassDetail({ rowKey: selectedManagedClass.row.key, name: selectedManagedClass.name });
              setConfirmDelete(true);
            }}>Delete</button>
          </span>
        </div>
        <div className="hbdr-snapshot-storage-table-scroll"><table className="hbdr-snapshot-storage-table">
          <thead><tr><th scope="col"><span className="sr-only">Select</span></th>{['StorageClass', 'CSI driver', 'Created from', 'Created at', 'Usage', 'Details'].map(label => <th key={label} scope="col">{label}</th>)}</tr></thead>
          <tbody>{managedClasses.length ? managedClasses.map(({ row, name, details }) => <tr key={name} className={managedSelection === name ? 'is-selected' : undefined}>
            <td className="hbdr-snapshot-row-select"><input type="checkbox" aria-label={`Select backup class ${name}`} checked={managedSelection === name} onChange={event => setManagedSelection(event.target.checked ? name : '')} /></td>
            <th scope="row">{name} (HyperCDR created)</th><td>{row.driver}</td><td>{row.storageClass}</td><td>{details.createdAt ? formatLocalDateTime(details.createdAt) : '—'}</td>
            <td>{isReferencedBySavedConfig(name) ? 'Used by backup configuration' : 'No known reference'}</td>
            <td><button className="hbdr-sv-refresh hbdr-snapshot-refresh-icon" type="button" aria-label={`View StorageClass details for ${name}`} onClick={() => {
              openManagement(row);
              setConfirmDelete(false);
              setDeleteError('');
              setClassDetail({ rowKey: row.key, name });
            }}><Eye size={14} aria-hidden="true" /></button></td>
          </tr>) : <tr><td colSpan={7}>No HyperCDR backup StorageClasses.</td></tr>}</tbody>
        </table></div>
      </section>
      <section className="hbdr-prepare-storage-step">
        <div className="hbdr-prepare-storage-step-heading">
          <span aria-hidden="true">2</span><h3>Configure and check CSI snapshot sync</h3>
        </div>
        <p className="hbdr-prepare-storage-sharing">Within a cluster, applications with the same business StorageClass and CSI driver share the latest saved snapshot settings.</p>
        <div className="hbdr-prepare-storage-toolbar">
          {activeInlineRow ? <button className="hbdr-sv-refresh" type="button" disabled={storage.busy || storage.active?.status === 'canceling'} onClick={() => {
            if (storage.active) void storage.mutate(() => abortTask(storage.active!.id));
          }}>Cancel check</button> : inlineCheck?.saveError ? <button className="hbdr-sv-refresh" type="button" disabled={disabled} onClick={() => void saveInlineCheck(inlineCheck)}>Retry save</button>
            : <button className="hbdr-sv-refresh" type="button" disabled={inlineControlsDisabled || !actionRow || !selectClass(actionRow)} onClick={() => { if (actionRow) runInlineCheck(actionRow); }}>Check and save</button>}
          <button className="hbdr-sv-refresh" type="button" disabled={inlineControlsDisabled || !actionRow?.savedTaskId}
            onClick={() => { setClearError(''); setConfirmClear(actionRow?.savedTaskId || ''); }}>Clear configuration</button>
        </div>
        {confirmClear && confirmClear === actionRow?.savedTaskId && <div className="hbdr-prepare-clear-confirm" role="group" aria-label="Confirm clear configuration">
          <p>Clear the saved CSI snapshot settings for <strong>{actionRow.storageClass}</strong> ({actionRow.driver})? The backup StorageClass will be kept.</p>
          {clearError && <p className="hbdr-prepare-storage-error" role="alert">{clearError}</p>}
          <div className="hbdr-prepare-storage-toolbar">
            <button className="hbdr-sv-refresh" type="button" disabled={inlineControlsDisabled} onClick={() => void clearConfiguration()}>{clearing ? 'Clearing…' : 'Confirm clear'}</button>
            <button className="hbdr-sv-refresh" type="button" disabled={clearing} onClick={() => setConfirmClear('')}>Cancel</button>
          </div>
        </div>}
        <div className="hbdr-snapshot-storage-table-scroll"><table className="hbdr-snapshot-storage-table">
          <thead><tr><th scope="col"><span className="sr-only">Select</span></th>{['Business StorageClass', 'CSI driver', 'Volumes', 'Snapshot class', 'Backup StorageClass', 'Status'].map(label => <th scope="col" key={label}>{label}</th>)}</tr></thead>
          <tbody>{rows.map(row => {
            const selection = temporarySelection(row);
            const backupName = selection.existingTemporaryClass || '';
            const selected = selectClass(row);
            const saving = inlineCheck?.key === row.key && inlineBusy;
            const draftChanged = !!row.savedResult && (selected !== row.savedResult.snapshotClass || backupName !== (row.savedExisting || '') || (!!row.savedParameters && !selection.temporaryParameters));
            const checkResult = row.latest?.payload?.storageValidation?.results?.[0];
            const checkFailed = row.latest?.status === 'failed' || checkResult?.status === 'failed';
            const error = inlineCheck?.key === row.key && inlineCheck.saveError ||
              row.latest?.errorMessage || checkResult?.error || checkResult?.cleanupError ||
              (checkFailed ? checkResult?.stages?.find(stage => stage.error)?.error || 'Snapshot check failed.' : '');
            return <tr key={row.key} className={selectedRowKey === row.key ? 'is-selected' : undefined}>
              <td className="hbdr-snapshot-row-select"><input type="checkbox" aria-label={`Select ${row.storageClass}, ${row.driver || 'driver unavailable'}`} checked={selectedRowKey === row.key} disabled={inlineBusy} onChange={event => { setConfirmClear(''); setSelectedRowKey(event.target.checked ? row.key : ''); }} /></td>
              <th scope="row">{row.storageClass || 'Unknown'}</th><td>{row.driver || 'Unavailable'}</td>
              <td title={row.volumes.map(volume => `${volume.namespace}/${volume.name}`).join(', ')}>{row.volumes.length} PVC{row.volumes.length === 1 ? '' : 's'}</td>
              <td><select aria-label={`Snapshot class for ${row.storageClass}`} value={selected} disabled={inlineControlsDisabled || !rowChoices(row).length} onChange={event => {
                dismissCheck(row);
                setInlineCheck(undefined);
                setChoices(previous => ({ ...previous, [row.key]: event.target.value }));
              }}><option value="" disabled>{rowChoices(row).length ? 'Select a snapshot class' : 'Unavailable'}</option>{rowChoices(row).map(name => <option key={name}>{name}</option>)}</select></td>
              <td><select aria-label={`Backup StorageClass for ${row.storageClass}`} value={selection.temporaryParameters ? '__saved_parameters__' : backupName} disabled={inlineControlsDisabled || !row.supportsExisting} onChange={event => {
                dismissCheck(row);
                setInlineCheck(undefined);
                setTemporaryDrafts(previous => ({ ...previous, [row.key]: { enabled: false, parameters: '', existing: event.target.value || undefined } }));
              }}><option value="">{row.storageClass} (business class)</option>
                {selection.temporaryParameters && <option value="__saved_parameters__" disabled>{row.savedResult?.temporaryStorageClass || 'Dedicated class'}</option>}
                {backupName && !Object.hasOwn(row.existing, backupName) && <option value={backupName}>{backupName}</option>}
                {Object.keys(row.existing).sort().map(name => <option key={name} value={name}>{name}{row.backupDetails[name]?.owned ? ' (HyperCDR created)' : ''}</option>)}
              </select></td>
              <td><span className="hbdr-snapshot-row-status">{saving || activeInlineRow?.key === row.key ? <><Loader2 size={13} className="animate-spin" aria-hidden="true" />{checkPassed ? 'Saving…' : 'Checking…'}</> : draftChanged ? 'Unsaved changes' : row.ready ? 'Configured' : row.changed ? 'Needs recheck' : 'Not configured'}</span>
                {draftChanged && <small className="hbdr-prepare-storage-active-class">In use: {row.savedResult?.temporaryStorageClass || row.storageClass}</small>}
                {error && dismissedChecks[row.key] !== row.latest?.id && <p className="hbdr-prepare-storage-error" role="alert">{error}</p>}
              </td>
            </tr>;
          })}</tbody>
        </table></div>
        <p className="hbdr-prepare-storage-hint">Need a different backup StorageClass? Create one in step 1, then select it here.</p>
        <section className="hbdr-prepare-check-log" aria-label="Snapshot check log">
          <h4>Snapshot check log</h4>
          <div ref={logScroll} tabIndex={0} className="hbdr-prepare-check-log-scroll">
            {logTask && !logDismissed ? <>
              <StorageValidationSteps showStartTime stages={logStages || []}
                currentStage={activeInlineRow ? logTask.payload?.storageValidation?.currentStage || 'prerequisites' : undefined} />
              {logTask.status === 'canceled' || logTask.status === 'cancelled' ? <p>Check canceled.</p> : null}
              {logTask.errorMessage && <p role="alert">{logTask.errorMessage}</p>}
              {logResult?.error && logResult.error !== logTask.errorMessage && <p role="alert">{logResult.error}</p>}
              {logResult?.cleanupError && <p role="alert">{logResult.cleanupError}</p>}
            </> : <p>{logRow ? 'No check run for this selection.' : 'Select a row to see check activity.'}</p>}
          </div>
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
                }}><option value="">{row.storageClass} (business class)</option>{currentTemporary.existingTemporaryClass && !Object.hasOwn(row.existing, currentTemporary.existingTemporaryClass) && <option value={currentTemporary.existingTemporaryClass}>{currentTemporary.existingTemporaryClass}</option>}{currentTemporary.temporaryParameters && <option value={copiedClassValue} disabled>{draft?.enabled ? 'Dedicated class pending check' : dedicated}</option>}{Object.keys(row.existing).sort().map(name => <option key={name} value={name}>{name}{row.backupDetails[name]?.owned ? ' (HyperCDR created)' : ''}</option>)}</select>
                  : canSave ? dedicated : draft?.enabled ? 'Dedicated class pending check' : draft?.existing || (draft ? row.storageClass : dedicated || 'Unavailable')}
                {editable && !row.supportsExisting && !!currentTemporary.temporaryParameters && <button className="hbdr-sv-refresh" type="button" disabled={disabled} onClick={() => setTemporaryDrafts(previous => ({ ...previous, [row.key]: { enabled: false, parameters: '' } }))}>Use business class</button>}
                <button className="hbdr-sv-refresh" type="button" disabled={disabled} onClick={() => setManagingClasses(true)}>Manage classes</button>
              </div></div>
              {row.savedResult && detailClass !== savedBackupClass && <p className="hbdr-snapshot-config-current">Currently used for backups: <strong>{savedBackupClass}</strong></p>}
            </div>
            <div className="hbdr-snapshot-config-check">
              <h4>Snapshot check log</h4>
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
