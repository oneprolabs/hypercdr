import { useCallback, useEffect, useRef, useState } from 'react';
import { motion } from 'motion/react';
import { apiGet, apiPost } from '../../api/client';
import { compareReleaseVersions } from './release-version';
import PageTitleBar from '../../components/page-title-bar';
import { AlertTriangle, ArrowRight, ArrowUpRight, CheckCircle2, ChevronDown, ChevronRight, History, Layers3, LoaderCircle, RefreshCw, Server, XCircle } from 'lucide-react';
import { ConfirmDialog } from '../../components/confirm-dialog';
import { ModalFrame } from '../../components/modal-frame';
import { HyperTable, type HyperTableColumn } from '../../components/table';
import { releaseManifestReady, upgradeFailureMessage, upgradeStageMessage } from './upgrade-state';
import { formatDateTime } from '../../lib/date-time';
import './upgrade-management-page.css';

type ApiList<T> = { items: T[] };
type ApiReleaseComponent = { version:string; image:string; imageDigest:string };
type ApiPlatformVersion = { version:string; gitCommit:string; buildTime:string; databaseSchemaVersion:string; deployMode:string };
type ApiPlatformRelease = { id:string; version:string; apiImage:string; apiImageDigest:string; frontendImage:string; frontendImageDigest:string; componentManifest:Record<string,ApiReleaseComponent>; databaseSchemaVersion:string; minimumAgentVersion?:string; rollbackSupported:boolean; releaseNotes?:string; status:'candidate'|'active'|'retired'; publishedBy?:string; publishedAt?:string; createdAt:string };
type ApiUpdateCatalog = ApiList<ApiPlatformRelease> & { manifestErrors?: Record<string,string>; warning?:string; checkedAt?:string; nextCheckAt?:string; cached?:boolean; checking?:boolean; installedRelease?:ApiPlatformRelease; releaseUrl?:string };
type ApiPlatformUpgrade = { id:string; releaseId:string; fromVersion:string; targetVersion:string; status:string; step:string; progress:number; errorMessage?:string; backupPath?:string; createdAt:string; completedAt?:string };
type ApiPlatformPrecheck = { passed:boolean; currentVersion:string; checks:Array<{id:string;label:string;passed:boolean;blocking?:boolean;detail?:unknown}> };
const listItems = <T,>(response:ApiList<T>) => response.items || [];
const shortDigest = (digest?:string) => (digest || '').replace(/^sha256:/, '').slice(0, 12);
const componentDisplayName = (name:string) => ({
  'platform-api': 'Platform API',
  'platform-frontend': 'Platform frontend',
  'cluster-registration-executor': 'Cluster registration executor',
  'comm-agent': 'Comm-agent',
  'oadp-comm-agent': 'OADP Comm-agent',
  'oadp-operator': 'OADP Operator',
  'oadp-velero': 'OADP Velero-agent',
  'oadp-openshift-plugin': 'OADP OpenShift Plugin',
  'oadp-aws-plugin': 'OADP AWS Plugin',
  'oadp-restore-helper': 'OADP Restore Helper',
  'oadp-bundle': 'OADP Bundle',
  'oadp-catalog': 'OADP Operator Catalog',
  'velero': 'Velero-agent',
  'velero-plugin-for-aws': 'Velero Plugin for AWS',
  'velero-plugin-for-microsoft-azure': 'Velero Plugin for Microsoft Azure',
  'velero-plugin-for-gcp': 'Velero Plugin for GCP',
}[name] || name);
const componentDisplayVersion = (version?:string) => {
  if (!version) return 'Not included';
  return version;
};

export default function UpgradeManagementPage({ isAdmin, toast }: { isAdmin: boolean; toast: (message: string) => void; refreshPlatformData: () => Promise<unknown> }) {
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState('');
  const [platformVersion, setPlatformVersion] = useState<ApiPlatformVersion | null>(null);
  const [platformReleases, setPlatformReleases] = useState<ApiPlatformRelease[]>([]);
  const [platformUpgrades, setPlatformUpgrades] = useState<ApiPlatformUpgrade[]>([]);
  const [confirmUpgrade, setConfirmUpgrade] = useState(false);
  const [selectedUpgrade, setSelectedUpgrade] = useState<ApiPlatformUpgrade | null>(null);
  const [catalogError, setCatalogError] = useState('');
  const [manifestErrors, setManifestErrors] = useState<Record<string, string>>({});
  const [upgradeError, setUpgradeError] = useState('');
  const [catalogWarning, setCatalogWarning] = useState('');
  const [checkedAt, setCheckedAt] = useState('');
  const [installedRelease, setInstalledRelease] = useState<ApiPlatformRelease | null>(null);
  const [backgroundChecking, setBackgroundChecking] = useState(false);
  const catalogInFlight = useRef(false);


  const loadCatalog = useCallback(async (force = false, silent = false) => {
    if (catalogInFlight.current) return;
    catalogInFlight.current = true;
    if (!silent) setLoading(true);
    try {
      const response = await apiGet<ApiUpdateCatalog>(`/api/v1/platform/available-releases${force ? '?refresh=true' : ''}`, AbortSignal.timeout(45_000));
      setCatalogError('');
      setPlatformReleases(listItems(response));
      setManifestErrors(response.manifestErrors || {});
      setCatalogWarning(response.warning || '');
      setCheckedAt(response.checkedAt || '');
      setInstalledRelease(response.installedRelease || null);
      setBackgroundChecking(Boolean(response.checking));
    } catch (error) {
      setBackgroundChecking(false);
      setCatalogError(error instanceof Error && error.name !== 'TimeoutError' ? error.message : 'Update check timed out. Check update source connectivity and retry.');
    } finally {
      catalogInFlight.current = false;
      if (!silent) setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (!backgroundChecking) return;
    let inFlight = false;
    const timer = window.setInterval(() => {
      if (inFlight || document.hidden) return;
      inFlight = true;
      void loadCatalog(false, true).finally(() => { inFlight = false; });
    }, 2000);
    return () => window.clearInterval(timer);
  }, [backgroundChecking, loadCatalog]);

  const load = useCallback(async () => {
    // Local version/history must remain usable even when GitHub is slow or offline.
    await Promise.allSettled([
      apiGet<ApiPlatformVersion>('/api/v1/platform/version').then(setPlatformVersion).catch(error => toast(error.message)),
      apiGet<ApiList<ApiPlatformUpgrade>>('/api/v1/platform/upgrades').then(response => setPlatformUpgrades(listItems(response))).catch(error => toast(error.message)),
      loadCatalog(),
    ]);
  }, [toast, loadCatalog]);

  useEffect(() => { void load(); }, [load]);

  const upgrading = platformUpgrades.some(job => !['succeeded', 'failed', 'cancelled', 'rolled_back'].includes(job.status));
  useEffect(() => {
    let cancelled = false;
    let inFlight = false;
    const pollUpgradeState = async () => {
      if (inFlight || document.hidden) return;
      inFlight = true;
      try {
        const [runtime, upgrades] = await Promise.all([
          apiGet<ApiPlatformVersion>('/api/v1/platform/version'),
          apiGet<ApiList<ApiPlatformUpgrade>>('/api/v1/platform/upgrades'),
        ]);
        if (cancelled) return;
        setPlatformVersion(runtime);
        setPlatformUpgrades(listItems(upgrades));
      } catch {
        // Preserve the last known state while the API is replaced during upgrade.
      } finally {
        inFlight = false;
      }
    };
    const timer = window.setInterval(pollUpgradeState, upgrading ? 2000 : 10000);
    return () => { cancelled = true; window.clearInterval(timer); };
  }, [upgrading]);

  const startPlatformUpgrade = async (release: ApiPlatformRelease) => {
    setUpgradeError('');
    setBusy(`upgrade-${release.id}`);
    try {
      // Import the verified static catalog manifest
      // into the local upgrade transaction before running the precheck; the
      // platform never treats a GitHub tag as a database release ID.
      const registered = await apiPost<ApiPlatformRelease>('/api/v1/platform/releases', release);
      const precheck = await apiGet<ApiPlatformPrecheck>(`/api/v1/platform/upgrades/precheck?releaseId=${encodeURIComponent(registered.id)}`);
      const blocked = precheck.checks.filter(check => !check.passed && check.blocking !== false);
      if (blocked.length > 0) {
        const message = blocked.map(check => {
          if (check.id === 'tasks') return `Upgrade blocked: ${String(check.detail ?? 0)} active DR task(s). Stop them or wait for completion, then retry.`;
          if (check.id === 'release') return 'Upgrade blocked: the target release is not registered.';
          if (check.id === 'mode') return 'Upgrade blocked: in-place upgrade requires formal deployment mode.';
          if (check.id === 'version') return 'Upgrade blocked: select a version different from the running version.';
          return `Upgrade blocked: ${check.label}.`;
        }).join(' ');
        toast(message);
        setUpgradeError(message);
        return;
      }
      await apiPost('/api/v1/platform/upgrades', { releaseId: registered.id });
      toast(`Upgrading the platform to ${release.version}. Management services may be briefly unavailable.`);
      await load();
    } catch (error) {
      const message = upgradeFailureMessage(error);
      setUpgradeError(message);
      toast(message);
    } finally {
      setBusy('');
    }
  };

  const currentPlatformVersion = platformVersion?.version || '';
  const latestPlatformRelease = [...platformReleases].sort((left, right) => compareReleaseVersions(right.version, left.version))[0];
  const platformUpdateAvailable = Boolean(latestPlatformRelease && currentPlatformVersion && compareReleaseVersions(latestPlatformRelease.version, currentPlatformVersion) > 0);
  const activePlatformUpgrade = platformUpgrades.find(job => !['succeeded', 'failed', 'cancelled', 'rolled_back'].includes(job.status));
  const currentRelease = installedRelease?.version === currentPlatformVersion ? installedRelease : platformReleases.find(item => item.version === currentPlatformVersion);
  const currentManifest = currentRelease?.componentManifest || {};
  const manifestError = (latestPlatformRelease ? manifestErrors[latestPlatformRelease.version] : '') || catalogError;
  const upgradeReady = !loading && !catalogError && releaseManifestReady(latestPlatformRelease?.componentManifest) && !manifestErrors[latestPlatformRelease?.version || ''];
  const catalogIssue = catalogError || catalogWarning;
  const checkingCatalog = loading || backgroundChecking;
  const currentComponents = Object.entries(currentManifest).sort(([a], [b]) => {
    const order = ['platform-api', 'platform-frontend', 'comm-agent', 'cluster-agent', 'velero'];
    return (order.includes(a) ? order.indexOf(a) : 99) - (order.includes(b) ? order.indexOf(b) : 99) || componentDisplayName(a).localeCompare(componentDisplayName(b));
  });
  const renderComponents = (components: [string, ApiReleaseComponent][]) => <table className="hbdr-upgrade-component-table"><thead><tr><th>Component</th><th>Version</th></tr></thead><tbody>{components.map(([name, component]) => <tr key={name}><td>{componentDisplayName(name)}</td><td>{componentDisplayVersion(component.version)}</td></tr>)}</tbody></table>;
  const selectedJob = selectedUpgrade ? platformUpgrades.find(job => job.id === selectedUpgrade.id) || selectedUpgrade : null;
  const jobLabel = (job: ApiPlatformUpgrade) => ({ succeeded: 'Succeeded', failed: 'Failed', cancelled: 'Cancelled', rolled_back: 'Rolled back', queued: 'Queued' }[job.status] || 'In progress');
  const jobTone = (job: ApiPlatformUpgrade) => job.status === 'succeeded' ? 'current' : job.status === 'failed' ? 'error' : ['cancelled', 'rolled_back'].includes(job.status) ? 'warning' : 'progress';
  const historyColumns: HyperTableColumn<ApiPlatformUpgrade>[] = [
    { id: 'version', header: 'Version', size: 260, cell: ({ row }) => <span className="hbdr-upgrade-transition"><span>{row.original.fromVersion}</span><ArrowRight size={12} /><strong>{row.original.targetVersion}</strong></span>, meta: { kind: 'primary' } },
    { accessorKey: 'createdAt', header: 'Started', size: 170, cell: ({ row }) => formatDateTime(row.original.createdAt), meta: { kind: 'code' } },
    { id: 'result', header: 'Result', size: 155, cell: ({ row }) => <span className={`hbdr-upgrade-badge is-${jobTone(row.original)}`}>{jobLabel(row.original)}</span>, meta: { kind: 'status' } },
    { id: 'details', header: '', size: 80, cell: ({ row }) => <button type="button" className="hbdr-upgrade-link" onClick={() => setSelectedUpgrade(row.original)} aria-label={`View upgrade to ${row.original.targetVersion}`}>Details<ChevronRight size={13} /></button>, meta: { align: 'right' } },
  ];

  return (
    <motion.div key="upgrades" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} className="upgrade-management-page hbdr-upgrade-page">
      <PageTitleBar>
        <div><h3>Platform Version</h3><p>View the installed platform version and components.</p></div>
      </PageTitleBar>

      <section className="hbdr-section-card hbdr-upgrade-overview" aria-label="Platform version overview">
        <div className="hbdr-upgrade-overview-top">
          <div className="hbdr-upgrade-product"><span className="hbdr-upgrade-product-icon"><Server size={21} strokeWidth={1.6} /></span><div><h4>HyperCDR Platform</h4><div className="hbdr-upgrade-installed"><strong>{currentPlatformVersion || 'Loading…'}</strong><span>Current version</span></div></div></div>
          <div className="hbdr-upgrade-version-actions">
            <span className={`hbdr-upgrade-latest-tag${catalogIssue ? ' is-warning' : ''}`} aria-label="Update status">{catalogIssue ? <AlertTriangle size={13} /> : latestPlatformRelease?.version === currentPlatformVersion ? <CheckCircle2 size={13} /> : <ArrowUpRight size={13} />}{checkingCatalog ? 'Checking…' : catalogIssue ? 'Check failed' : latestPlatformRelease?.version === currentPlatformVersion ? 'Up to date' : latestPlatformRelease?.version || (loading ? 'Checking…' : 'Unavailable')}</span>
            {catalogIssue && latestPlatformRelease && <span className="hbdr-upgrade-known-version">{latestPlatformRelease.version}</span>}
            {platformUpdateAvailable && isAdmin && !activePlatformUpgrade && <button type="button" className="hbdr-upgrade-link" disabled={!upgradeReady || !!busy} onClick={() => setConfirmUpgrade(true)}>{busy ? 'Starting…' : 'Upgrade'}<ArrowUpRight size={13} /></button>}
            <button type="button" className="hbdr-upgrade-link" aria-busy={checkingCatalog} disabled={checkingCatalog} onClick={() => void loadCatalog(true)}>{checkingCatalog ? <LoaderCircle size={13} className="animate-spin" /> : <RefreshCw size={13} />}{checkingCatalog ? 'Checking…' : 'Check for updates'}</button>
          </div>
        </div>
        {catalogIssue && !checkingCatalog && <div className="hbdr-upgrade-notice is-warning" role="status"><AlertTriangle size={16} /><div><strong>Version check unavailable</strong><p>{checkedAt ? 'Showing the last verified release. Please retry shortly; running services are unaffected.' : 'Please retry shortly; running services are unaffected.'}</p><details><summary>Error details</summary><p>{catalogIssue}</p></details></div><button type="button" className="hbdr-upgrade-link" disabled={loading} onClick={() => void loadCatalog(true)}>Retry<RefreshCw size={12} /></button></div>}
        {platformUpdateAvailable && manifestError && !catalogIssue && <div className="hbdr-upgrade-notice is-warning" role="status"><AlertTriangle size={16} /><div><strong>Release details are not ready</strong><p>{manifestError}</p></div><button type="button" className="hbdr-upgrade-link" disabled={loading} onClick={() => void loadCatalog(true)}>Retry<RefreshCw size={12} /></button></div>}
      </section>

      {upgradeError && <div className="hbdr-upgrade-notice is-error hbdr-section-card" role="alert"><XCircle size={17} /><div><strong>Upgrade could not start</strong><p>{upgradeError}</p></div>{latestPlatformRelease && upgradeReady && !activePlatformUpgrade && <button type="button" className="hbdr-upgrade-link" disabled={!!busy} onClick={() => void startPlatformUpgrade(latestPlatformRelease)}>Retry upgrade</button>}</div>}

      {activePlatformUpgrade && <section className="hbdr-section-card hbdr-upgrade-progress" aria-label="Upgrade progress" aria-live="polite">
        <div className="hbdr-upgrade-section-head"><div><LoaderCircle size={16} className="animate-spin" /><h4>Upgrading the platform</h4></div><span className="hbdr-upgrade-transition">{activePlatformUpgrade.fromVersion}<ArrowRight size={13} /><strong>{activePlatformUpgrade.targetVersion}</strong></span></div>
        <div className="hbdr-upgrade-progress-body"><div className="hbdr-upgrade-stage"><strong>{upgradeStageMessage(activePlatformUpgrade.step)}</strong><span>{activePlatformUpgrade.progress}%</span></div><div className="hbdr-upgrade-track" role="progressbar" aria-label="Platform upgrade" aria-valuenow={activePlatformUpgrade.progress} aria-valuemin={0} aria-valuemax={100}><span style={{ width: `${Math.max(0, Math.min(100, activePlatformUpgrade.progress))}%` }} /></div><p>{currentPlatformVersion === activePlatformUpgrade.targetVersion ? 'The new version is serving traffic. Verification and cleanup are still in progress.' : 'You can leave this page and return to follow the upgrade.'}</p></div>
      </section>}

      <section className="hbdr-section-card hbdr-upgrade-components" aria-label="Current version components">
        <div className="hbdr-upgrade-section-head"><div><Layers3 size={16} /><h4>Current version components</h4></div><span className="hbdr-upgrade-component-release">Bundled with {currentPlatformVersion || 'the current version'}</span></div>
        {!currentRelease ? <div className="hbdr-upgrade-empty">The current version's component manifest is unavailable.</div> : <>
          {renderComponents(currentComponents.filter(([name]) => !name.startsWith('oadp-')))}
          {currentComponents.some(([name]) => name.startsWith('oadp-')) && <details className="hbdr-upgrade-openshift"><summary><ChevronDown size={13} />OpenShift components <span className="hbdr-upgrade-count">{currentComponents.filter(([name]) => name.startsWith('oadp-')).length}</span></summary>{renderComponents(currentComponents.filter(([name]) => name.startsWith('oadp-')))}</details>}
        </>}
        <p className="hbdr-upgrade-component-help">Installed agent and Velero versions for each cluster are available in cluster details.</p>
      </section>

      <section className="hbdr-section-card hbdr-upgrade-history">
        <div className="hbdr-upgrade-section-head"><div><History size={16} /><h4>Upgrade history</h4><span className="hbdr-upgrade-count">{platformUpgrades.length}</span></div></div>
        <HyperTable columns={historyColumns} data={platformUpgrades} getRowId={job => job.id} density="compact" emptyMessage="No platform upgrades yet." initialPageSize={5} pageSizeOptions={[5, 10, 20]} />
      </section>



      <ConfirmDialog open={confirmUpgrade} title="Upgrade HyperCDR Platform?" description="Management services may briefly reconnect during the upgrade. Active DR tasks must finish before upgrading." value={`${currentPlatformVersion} → ${latestPlatformRelease?.version || ''}`} confirmLabel="Start upgrade" busy={!!busy} onClose={() => { if (!busy) setConfirmUpgrade(false); }} onConfirm={() => { if (latestPlatformRelease) { setConfirmUpgrade(false); void startPlatformUpgrade(latestPlatformRelease); } }} />
      {selectedJob && <ModalFrame title="Upgrade details" subtitle={`${selectedJob.fromVersion} → ${selectedJob.targetVersion}`} icon={<History size={17} />} onClose={() => setSelectedUpgrade(null)}><div className="hbdr-upgrade-detail"><span className={`hbdr-upgrade-badge is-${jobTone(selectedJob)}`}>{jobLabel(selectedJob)}</span><dl><dt>Stage</dt><dd>{upgradeStageMessage(selectedJob.step)}</dd><dt>Started</dt><dd>{formatDateTime(selectedJob.createdAt)}</dd><dt>Completed</dt><dd>{formatDateTime(selectedJob.completedAt)}</dd><dt>Task ID</dt><dd><code>{selectedJob.id}</code></dd></dl>{selectedJob.errorMessage && <div className="hbdr-upgrade-notice is-error" role="alert"><AlertTriangle size={16} /><div><strong>Upgrade failed</strong><p>{selectedJob.errorMessage}</p></div></div>}{selectedJob.backupPath && <p>Backup: <code>{selectedJob.backupPath}</code></p>}</div></ModalFrame>}
    </motion.div>
  );
}
