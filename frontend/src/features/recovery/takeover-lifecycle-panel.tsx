import { useEffect, useRef, useState } from 'react';
import { AlertTriangle, CheckCircle2, ShieldCheck, Trash2 } from 'lucide-react';
import { confirmTakeover, confirmTakeoverStep, getTakeoverLifecycle, retireTakeover, type TakeoverLifecycle, type TakeoverStepId } from '../../api/tasks';
import { handoverProgress, handoverSteps } from './takeover-handover-model';
import { TimelineItem } from './timeline-item';
import { useBusinessPermission } from '../../auth/business-access';
import { formatLocalDateTime } from '../../lib/date-time';
import { drillNamespaces } from '../applications/drill-cleanup-model';
import type { ApiTask } from './types';
import './takeover-lifecycle-panel.css';

const labels: Record<TakeoverLifecycle['state'], string> = {
  restoring: 'Restoring', restore_failed: 'Restore failed', awaiting_confirmation: 'Awaiting business handover', taken_over: 'Taken over', retiring: 'Retiring environment', retirement_failed: 'Retirement failed', retired: 'Environment retired',
};

export function TakeoverLifecyclePanel({ task, timeline = false, onTaskChange }: { task: ApiTask; timeline?: boolean; onTaskChange?: (task: ApiTask) => void }) {
  const canManage = useBusinessPermission('recovery.execute');
  const [lifecycle, setLifecycle] = useState<TakeoverLifecycle | null>(null);
  const parent = useRef({ task, onTaskChange });
  parent.current = { task, onTaskChange };
  useEffect(() => {
    if (!lifecycle) return;
    const { task: current, onTaskChange: notify } = parent.current;
    notify?.({ ...current, payload: { ...current.payload, takeoverLifecycle: { state: lifecycle.state, confirmed: lifecycle.confirmed, confirmedAt: lifecycle.confirmation?.confirmedAt, confirmedBy: lifecycle.confirmation?.confirmedBy, cleanupTaskId: lifecycle.cleanupTask?.id } } });
  }, [lifecycle]);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const [action, setAction] = useState<'retire' | null>(null);
  const [stepAcknowledged, setStepAcknowledged] = useState(false);
  const [checks, setChecks] = useState<boolean[]>([false, false, false]);
  const [names, setNames] = useState('');
  const targetNamespaces = drillNamespaces(task);
  const proofs = task.payload?.namespaceOwnership;
  const namespaces = targetNamespaces.filter(namespace => Array.isArray(proofs) && proofs.filter(proof => proof.namespace === namespace && proof.created === true && proof.uid && proof.taskId === task.id && proof.type === 'takeover').length === 1);
  const retainedNamespaces = targetNamespaces.filter(namespace => !namespaces.includes(namespace));
  const owned = namespaces.length > 0;

  useEffect(() => {
    let stopped = false;
    const load = async () => {
      try {
        const result = await getTakeoverLifecycle(task.id);
        if (stopped) return;
        setLifecycle(result);
        setError('');
      } catch {
        if (!stopped) setError('Unable to load takeover status. Reopen details to retry.');
      }
    };
    void load();
    return () => { stopped = true; };
  }, [task.id, task.status]);

  const submit = async (step?: TakeoverStepId, complete = false) => {
    setBusy(true);
    setError('');
    try {
      if (step) {
        await confirmTakeoverStep(task.id, step);
        setLifecycle(await getTakeoverLifecycle(task.id));
        setStepAcknowledged(false);
      } else if (complete) {
        await confirmTakeover(task.id);
        setLifecycle(await getTakeoverLifecycle(task.id));
      } else {
        const response = await retireTakeover(task.id, namespaces);
        setLifecycle(previous => previous ? { ...previous, state: 'retiring', cleanupTask: response.task } : previous);
      }
      setAction(null);
    } catch (failure) { setError(failure instanceof Error ? failure.message : 'Operation failed. Refresh and retry.'); }
    finally { setBusy(false); }
  };
  useEffect(() => {
    if (lifecycle?.state !== 'retiring') return;
    let stopped = false;
    const timer = setInterval(() => {
      void getTakeoverLifecycle(task.id).then(result => { if (!stopped) setLifecycle(result); }).catch(() => { if (!stopped) setError('Unable to refresh retirement progress. Resources may still be deleting.'); });
    }, 3000);
    return () => { stopped = true; clearInterval(timer); };
  }, [lifecycle?.state, task.id]);
  const unavailable = !lifecycle || ['retiring', 'retired'].includes(lifecycle.state);
  const namesMatch = [...new Set(names.split(/\s+/).filter(Boolean))].sort().join('\n') === namespaces.join('\n');
  const instructions = ['Business workloads have been moved away or are no longer needed.', 'External traffic no longer targets this environment.', 'I understand namespace and PVC deletion can permanently remove data.'];
  const progress = handoverProgress(lifecycle);

  const content = <section className="hbdr-takeover-lifecycle" aria-label="Business handover">
    <header>{!timeline && <><ShieldCheck size={15} /><strong>Business handover</strong></>}<span className={`hbdr-takeover-state is-${lifecycle?.state || 'loading'}`}>{lifecycle ? labels[lifecycle.state] : 'Loading status…'}</span></header>
    <p>{lifecycle?.state === 'retired' ? 'The environment has been retired. Recovery points and task history are retained.' : lifecycle?.confirmed ? 'Business handover was explicitly confirmed. The recovered environment is retained until separately retired.' : task.status === 'succeeded' ? 'Recovery is complete. Operations must finish the manual handover; takeover is not complete until explicitly confirmed.' : 'Recovery did not complete. Resolve the restore failure before business handover.'}</p>
    {task.status === 'succeeded' && lifecycle?.state === 'awaiting_confirmation' && !lifecycle.confirmed && <ol className="hbdr-handover-steps">
      {handoverSteps.map((step, index) => {
        const evidence = progress.completed[index];
        const active = lifecycle.state === 'awaiting_confirmation' && progress.next === index;
        return <li key={step.id} className={evidence ? 'is-completed' : active ? 'is-current' : ''}>
          <span className="hbdr-handover-number">{evidence ? <CheckCircle2 size={14} /> : index + 1}</span>
          <div><strong>{step.title}</strong><p>{step.description}</p>
            {evidence ? <small>Confirmed by {evidence.confirmedLogin || 'Unavailable account'} · {formatLocalDateTime(evidence.confirmedAt)}</small> : active && canManage ? <>
              <label><input type="checkbox" checked={stepAcknowledged} disabled={busy} onChange={event => setStepAcknowledged(event.target.checked)} />{step.acknowledgement}</label>
              <button type="button" disabled={busy || !stepAcknowledged} onClick={() => void submit(step.id)}>{busy ? 'Saving…' : 'Confirm completed'}</button>
            </> : <small>{active ? 'Waiting for an authorized operator.' : 'Waiting for the previous step.'}</small>}
          </div>
        </li>;
      })}
    </ol>}
    {lifecycle?.confirmed && (lifecycle.steps || []).map(step => <p key={step.step} className="hbdr-takeover-confirmed"><CheckCircle2 size={13} />{handoverSteps.find(item => item.id === step.step)?.title} · {step.confirmedLogin || 'Unavailable account'} · {formatLocalDateTime(step.confirmedAt)}</p>)}
    {lifecycle?.confirmed && <p className="hbdr-takeover-confirmed"><CheckCircle2 size={13} />Confirmed by {lifecycle.confirmation.confirmedLogin || 'Unavailable account'} · {formatLocalDateTime(lifecycle.confirmation.confirmedAt)}</p>}
    {lifecycle?.state === 'retirement_failed' && <p role="alert"><AlertTriangle size={13} />{lifecycle.cleanupTask?.errorMessage || 'Cleanup did not finish. Review the error and retry retirement.'}</p>}
    {error && <p role="alert">{error}</p>}
    <div className="hbdr-takeover-actions">
      {canManage && lifecycle?.state === 'awaiting_confirmation' && <button type="button" className="is-primary" disabled={busy || !progress.canComplete} onClick={() => void submit(undefined, true)}>{busy ? 'Saving…' : 'Complete takeover'}</button>}
      {!timeline && canManage && !unavailable && <button type="button" className="is-danger" disabled={busy || !owned} title={!owned ? 'Namespace creation ownership is missing; manual inspection is required.' : undefined} onClick={() => { setAction('retire'); setChecks([false, false, false]); setNames(''); }}><Trash2 size={13} />{lifecycle?.state === 'retirement_failed' ? 'Retry retirement' : 'Retire environment'}</button>}
    </div>
    {!timeline && !owned && !unavailable && <p>Automatic retirement is unavailable for pre-existing or legacy namespaces without creation evidence. Inspect and remove them manually.</p>}
    {!timeline && owned && retainedNamespaces.length > 0 && <p>Not deleted: <code>{retainedNamespaces.join(', ')}</code>. These namespaces have no verified creation ownership; inspect them manually if needed.</p>}
    {action && <div className="hbdr-takeover-confirmation">
      <strong>Retire takeover environment</strong>
      {action === 'retire' && <><p>This deletes these namespaces and their resources, including PVCs: <code>{namespaces.join(', ')}</code>. Physical data deletion depends on the storage reclaim policy. Recovery points and task history are retained.</p><label>Type every namespace name, separated by spaces<input value={names} onChange={event => setNames(event.target.value)} disabled={busy} autoComplete="off" /></label></>}
      {instructions.map((instruction, index) => <label key={instruction}><input type="checkbox" checked={checks[index]} disabled={busy} onChange={event => setChecks(previous => previous.map((value, position) => position === index ? event.target.checked : value))} />{instruction}</label>)}
      <div className="hbdr-takeover-actions"><button type="button" disabled={busy} onClick={() => setAction(null)}>Cancel</button><button type="button" className="is-danger" disabled={busy || !checks.every(Boolean) || !namesMatch} onClick={() => void submit()}>{busy ? 'Submitting…' : 'Delete takeover environment'}</button></div>
    </div>}
  </section>;
  return timeline ? <>
    <TimelineItem status={lifecycle?.confirmed ? 'completed' : lifecycle?.state === 'retired' ? 'warning' : 'waiting'} title={lifecycle?.state === 'retired' && !lifecycle.confirmed ? 'Business handover · not completed (environment retired)' : 'Business handover'} className="hbdr-task-stage-group">{content}</TimelineItem>
    {lifecycle?.confirmed && <TimelineItem status="completed" title="Final result" className="hbdr-task-stage-group">
      <div className="hbdr-task-final-result is-succeeded">
        <strong>Takeover completed successfully</strong>
        <span>Application recovery and business handover are complete.</span>
        <span>{formatLocalDateTime(lifecycle.confirmation.confirmedAt)}</span>
      </div>
    </TimelineItem>}
  </> : content;
}
