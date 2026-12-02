import { useEffect, useState } from 'react';
import { apiGet } from '../api/client';

type Result = { sourceOnly?: boolean; storageClass: string; status: string; completedAt: string; fingerprint?: string };
type Task = { createdAt: string; payload?: { storageValidation?: { classes?: { name: string; fingerprint?: string }[]; results?: Result[] } } };

export function StorageValidationSummary({ clusterId, storageClasses }: { clusterId?: string; storageClasses: string[] }) {
  const [tasks, setTasks] = useState<Task[] | null>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    if (!clusterId) return;
    let canceled = false;
    setTasks(null); setFailed(false);
    void apiGet<{ tasks: Task[] }>(`/api/v1/clusters/${encodeURIComponent(clusterId)}/storage-validation`).then(response => {
      if (!canceled) setTasks(response.tasks.sort((left, right) => right.createdAt.localeCompare(left.createdAt)));
    }).catch(() => { if (!canceled) setFailed(true); });
    return () => { canceled = true; };
  }, [clusterId]);
  const names = [...new Set(storageClasses.filter(Boolean))].sort();
  if (!clusterId || !names.length) return null;
  const inventory = tasks?.find(task => task.payload?.storageValidation?.classes?.length)?.payload?.storageValidation?.classes || [];
  const counts = { passed: 0, failed: 0, unverified: 0, expired: 0 };
  for (const name of names) {
    const result = tasks?.flatMap(task => task.payload?.storageValidation?.results || []).find(item => !item.sourceOnly && item.storageClass === name);
    const current = inventory.find(item => item.name === name);
    if (!result) counts.unverified++;
    else if (!current?.fingerprint || current.fingerprint !== result.fingerprint || Date.now() - Date.parse(result.completedAt) > 86400000) counts.expired++;
    else if (result.status === 'passed') counts.passed++;
    else counts.failed++;
  }
  return <details className="hbdr-csi-volume-details"><summary>Storage validation · {failed ? 'Results unavailable' : !tasks ? 'Loading…' : `${counts.passed} passed · ${counts.failed} failed · ${counts.unverified} unverified${counts.expired ? ` · ${counts.expired} need revalidation` : ''}`}</summary><p className="text-xs text-slate-500">{names.join(', ')}. Run or retry isolated tests from Clusters → More → Storage validation. Unverified or past failures do not prevent choosing CSI when current prerequisites are met.</p></details>;
}
