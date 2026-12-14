import { CheckCircle2, CircleAlert, Loader2 } from 'lucide-react';
import { formatLocalDateTime } from '../lib/date-time';
import type { SnapshotStorageResult } from './snapshot-storage-model';

export const storageValidationStageLabels: Record<string, string> = {
  prerequisites: 'Check configuration', 'create-isolated-namespace': 'Create test workspace',
  'provision-source': 'Create test volume', 'verify-test-volume-driver': 'Verify test volume CSI driver',
  'verify-restored-volume-driver': 'Verify restored volume CSI driver', 'write-test-data': 'Write test data',
  'create-snapshot': 'Create CSI snapshot', 'restore-temporary-volume': 'Create volume from snapshot',
  'verify-restored-data': 'Verify restored data', cleanup: 'Clean up test resources',
};

export function StorageValidationSteps({ stages, currentStage, showStartTime = false }: { stages: SnapshotStorageResult['stages']; currentStage?: string; showStartTime?: boolean }) {
  return <section className="hbdr-sv-steps" aria-label="Snapshot check steps">
    <ol>
      {stages.map(stage => <li key={stage.name} className={stage.error ? 'is-failed' : 'is-complete'}>
        {stage.error ? <CircleAlert size={14} aria-hidden="true" /> : <CheckCircle2 size={14} aria-hidden="true" />}
        <span>{showStartTime && stage.startedAt && <time className="hbdr-sv-step-start" dateTime={stage.startedAt}>{formatLocalDateTime(stage.startedAt)} </time>}{storageValidationStageLabels[stage.name] || stage.name}<span className="sr-only"> {stage.error ? 'Failed' : 'Completed'}</span></span>
        <time>{(stage.durationMillis / 1000).toFixed(1)}s</time>
        {stage.error && <small>{stage.error}</small>}
      </li>)}
      {currentStage && !stages.some(stage => stage.name === currentStage) && <li className="is-current" aria-current="step">
        <Loader2 size={14} className="animate-spin" aria-hidden="true" />
        <span>{storageValidationStageLabels[currentStage] || currentStage}</span>
        <span className="sr-only">In progress</span>
      </li>}
    </ol>
  </section>;
}

export function StorageValidationResultDetails({ result }: { result: Pick<SnapshotStorageResult, 'snapshotClass' | 'completedAt' | 'stages' | 'cleanupError' | 'error'> }) {
  return <>
    <dl><div><dt>Snapshot class</dt><dd>{result.snapshotClass || '—'}</dd></div><div><dt>Checked</dt><dd>{formatLocalDateTime(result.completedAt)}</dd></div></dl>
    {result.error && <p role="alert">{result.error}</p>}
    {result.cleanupError && <p role="alert">Cleanup failed: {result.cleanupError}</p>}
    <StorageValidationSteps stages={result.stages} />
    <p className="hbdr-sv-secondary">This check verifies snapshot creation and test-data restore. Upload to object storage and recovery on another cluster have separate results.</p>
  </>;
}
