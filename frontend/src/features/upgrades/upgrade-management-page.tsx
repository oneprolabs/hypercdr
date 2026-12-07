import { useCallback, useEffect, useState } from 'react';
import { motion } from 'motion/react';
import { apiGet, apiPost } from '../../api/client';
import { compareReleaseVersions } from './release-version';
import PageTitleBar from '../../components/page-title-bar';
import { RefreshCw } from 'lucide-react';
import { releaseManifestReady, releaseManifestMessage, upgradeFailureMessage } from './upgrade-state';

type ApiList<T> = { items: T[] };
type ApiReleaseComponent = { version:string; image:string; imageDigest:string };
type ApiPlatformVersion = { version:string; gitCommit:string; buildTime:string; databaseSchemaVersion:string; deployMode:string };
type ApiPlatformRelease = { id:string; version:string; apiImage:string; apiImageDigest:string; frontendImage:string; frontendImageDigest:string; componentManifest:Record<string,ApiReleaseComponent>; databaseSchemaVersion:string; minimumAgentVersion?:string; rollbackSupported:boolean; releaseNotes?:string; status:'candidate'|'active'|'retired'; publishedBy?:string; publishedAt?:string; createdAt:string };
type ApiPlatformUpgrade = { id:string; releaseId:string; fromVersion:string; targetVersion:string; status:string; step:string; progress:number; errorMessage?:string; backupPath?:string; createdAt:string; completedAt?:string };
type ApiPlatformPrecheck = { passed:boolean; currentVersion:string; checks:Array<{id:string;label:string;passed:boolean;blocking?:boolean;detail?:unknown}> };
const listItems = <T,>(response:ApiList<T>) => response.items || [];
const shortDigest = (digest?:string) => (digest || '').replace(/^sha256:/, '').slice(0, 12);
const componentDisplayName = (name:string) => ({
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
const componentDisplayVersion = (name:string, version?:string) => {
  if (!version) return 'Not included';
  return name === 'velero' ? version.replace(/-hcdr\.\d+$/, '') : version;
};

export default function UpgradeManagementPage({ isAdmin, toast, refreshPlatformData }: { isAdmin: boolean; toast: (message: string) => void; refreshPlatformData: () => Promise<unknown> }) {
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState('');
  const [platformVersion, setPlatformVersion] = useState<ApiPlatformVersion | null>(null);
  const [platformReleases, setPlatformReleases] = useState<ApiPlatformRelease[]>([]);
  const [platformUpgrades, setPlatformUpgrades] = useState<ApiPlatformUpgrade[]>([]);
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [catalogError, setCatalogError] = useState('');
  const [manifestErrors, setManifestErrors] = useState<Record<string, string>>({});
  const [upgradeError, setUpgradeError] = useState('');

  const loadCatalog = useCallback(async (force = false) => {
    setLoading(true);
    setCatalogError('');
    try {
      const response = await apiGet<ApiList<ApiPlatformRelease> & { manifestErrors?: Record<string, string> }>(`/api/v1/platform/available-releases${force ? '?refresh=true' : ''}`, AbortSignal.timeout(30_000));
      setPlatformReleases(listItems(response));
      setManifestErrors(response.manifestErrors || {});
    } catch (error) {
      setCatalogError(error instanceof Error && error.name !== 'TimeoutError' ? error.message : 'Release detection timed out. Check GitHub connectivity and retry.');
    } finally {
      setLoading(false);
    }
  }, []);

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
      // GitHub is the release catalog. Import the selected immutable manifest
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
  const latestPlatformRelease = platformReleases
    .filter(item => !currentPlatformVersion || compareReleaseVersions(item.version, currentPlatformVersion) > 0)
    .sort((left, right) => compareReleaseVersions(right.version, left.version))[0]
    || platformReleases.find(item => item.version === currentPlatformVersion);
  const platformUpdateAvailable = Boolean(latestPlatformRelease && currentPlatformVersion && compareReleaseVersions(latestPlatformRelease.version, currentPlatformVersion) > 0);
  const activePlatformUpgrade = platformUpgrades.find(job => !['succeeded', 'failed', 'cancelled', 'rolled_back'].includes(job.status));
  const currentRelease = platformReleases.find(item => item.status === 'active') || platformReleases.find(item => item.version === currentPlatformVersion);
  const displayedManifest = (platformUpdateAvailable ? latestPlatformRelease : currentRelease)?.componentManifest || {};
  const displayedRelease = platformUpdateAvailable ? latestPlatformRelease : currentRelease;
  const manifestReady = releaseManifestReady(displayedManifest);
  const manifestError = (displayedRelease ? manifestErrors[displayedRelease.version] : '') || catalogError;
  const upgradeReady = !loading && !catalogError && releaseManifestReady(latestPlatformRelease?.componentManifest) && !manifestErrors[latestPlatformRelease?.version || ''];
  const clusterComponents = [
    'comm-agent', 'velero', 'velero-plugin-for-aws', 'velero-plugin-for-microsoft-azure', 'velero-plugin-for-gcp',
    'oadp-comm-agent', 'oadp-operator', 'oadp-velero', 'oadp-openshift-plugin', 'oadp-aws-plugin',
    'oadp-restore-helper', 'oadp-bundle', 'oadp-catalog',
  ];

  return (
    <motion.div key="upgrades" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} className="upgrade-management-page space-y-5">
      <PageTitleBar><div><h3>Platform Upgrade</h3><p>Check versions, start upgrades, and follow their progress.</p></div><button type="button" className="hbdr-dr-action-secondary" disabled={loading} onClick={() => void load()}><RefreshCw size={14} />{loading ? 'Refreshing…' : 'Refresh'}</button></PageTitleBar>
      {catalogError && <p role="status" className="text-sm text-slate-500">Available releases could not be loaded. {catalogError} Local version and upgrade history remain available. <button type="button" className="hbdr-dr-action-secondary" disabled={loading} onClick={() => void loadCatalog(true)}>Retry release catalog</button></p>}
      {upgradeError && <div role="alert" className="rounded-lg border border-rose-200 bg-rose-50 px-5 py-4 text-xs text-rose-800"><strong>Upgrade could not start</strong><p className="mt-1 break-words">{upgradeError}</p>{latestPlatformRelease && upgradeReady && !activePlatformUpgrade && <button type="button" className="hbdr-dr-action-secondary mt-3" disabled={!!busy} onClick={() => void startPlatformUpgrade(latestPlatformRelease)}>Retry upgrade</button>}</div>}
      <section className="hbdr-section-card overflow-hidden">
        <div className="hbdr-section-toolbar"><div><h3>Platform</h3><p>HyperCDR management platform</p></div>{isAdmin && <button type="button" className="hbdr-dr-action-secondary" aria-expanded={advancedOpen} onClick={() => setAdvancedOpen(value => !value)}>{advancedOpen ? 'Hide Release Management' : 'Release Management'}</button>}</div>
        <div className="grid items-center gap-3 px-5 py-4 md:grid-cols-[minmax(180px,1.2fr)_minmax(150px,1fr)_minmax(150px,1fr)_120px]">
          <strong className="text-sm text-slate-900">HyperCDR Platform</strong>
          <div><span className="block text-[10px] font-bold uppercase tracking-wider text-slate-400">Current version</span><span className="mt-1 block text-sm font-semibold text-slate-700">{platformVersion?.version || 'Unknown'}</span></div>
          <div><span className="block text-[10px] font-bold uppercase tracking-wider text-slate-400">Latest version</span><span className="mt-1 block text-sm font-bold text-slate-900">{loading ? 'Checking…' : catalogError ? 'Unavailable' : latestPlatformRelease?.version || 'Not available'}</span></div>
          {activePlatformUpgrade
            ? <span className="justify-self-start rounded-full bg-blue-50 px-3 py-1.5 text-[10px] font-black text-blue-700 md:justify-self-end">Upgrading...</span>
            : isAdmin && latestPlatformRelease && platformUpdateAvailable
              ? <button type="button" disabled={!upgradeReady || !!busy} onClick={()=>void startPlatformUpgrade(latestPlatformRelease)} className="justify-self-start rounded bg-blue-600 px-4 py-2 text-xs font-bold text-white shadow-sm hover:bg-blue-700 disabled:opacity-50 md:justify-self-end">{busy===`upgrade-${latestPlatformRelease.id}` ? 'Starting...' : 'Upgrade'}</button>
              : <span className={`justify-self-start rounded-full px-3 py-1.5 text-[10px] font-black md:justify-self-end ${loading || catalogError || !latestPlatformRelease ? 'bg-slate-50 text-slate-500' : 'bg-emerald-50 text-emerald-700'}`}>{loading ? 'Checking…' : catalogError ? 'Check unavailable' : !latestPlatformRelease ? 'No release available' : 'Up to date'}</span>}
        </div>
        {activePlatformUpgrade && <div className="border-t border-slate-100 px-5 py-4"><div className="flex items-center justify-between text-xs"><strong>{activePlatformUpgrade.fromVersion} → {activePlatformUpgrade.targetVersion}</strong><span className="text-slate-500">{activePlatformUpgrade.progress}%</span></div><div className="mt-2 h-2 overflow-hidden rounded-full bg-slate-100"><div className="h-full rounded-full bg-blue-600 transition-all" style={{width:`${activePlatformUpgrade.progress}%`}} /></div><p className="mt-2 text-xs text-slate-500">{activePlatformUpgrade.step}</p></div>}
        {advancedOpen && <div className="border-t border-slate-100 px-5 py-4"><div className="mb-3"><h4 className="text-xs font-black text-slate-800">Registered HyperCDR releases</h4><p className="mt-1 text-xs text-slate-500">Release packages are registered by the build pipeline with a complete immutable component manifest.</p></div><div className="space-y-2">{platformReleases.map(release=><div key={release.id} className="rounded-lg border border-slate-100 bg-white px-3 py-3"><div className="flex items-center justify-between"><strong className="text-xs text-slate-800">HyperCDR {release.version}</strong><span className={`rounded-full px-2 py-0.5 text-[9px] font-black uppercase ${release.status === 'active' ? 'bg-emerald-50 text-emerald-700' : release.status === 'candidate' ? 'bg-blue-50 text-blue-700' : 'bg-slate-100 text-slate-500'}`}>{release.status}</span></div><div className="mt-2 grid gap-2 sm:grid-cols-2 lg:grid-cols-3">{Object.entries(release.componentManifest || {}).map(([name, component])=><div key={name} className="min-w-0 rounded-md bg-slate-50 px-2.5 py-2"><span className="block truncate text-[10px] font-bold text-slate-600">{name}</span><span className="mt-0.5 block truncate text-[10px] text-slate-500">{component.version}</span><span className="mt-0.5 block font-mono text-[9px] text-slate-400">sha256:{shortDigest(component.imageDigest)}</span></div>)}</div></div>)}{!platformReleases.length&&<p className="py-4 text-center text-xs text-slate-400">{loading ? 'Loading releases…' : 'No complete release package has been registered.'}</p>}</div></div>}
      </section>
      <section className="hbdr-section-card overflow-hidden"><div className="hbdr-section-toolbar"><div><h3>Cluster Components</h3><p>{platformUpdateAvailable ? `Included with HyperCDR ${latestPlatformRelease?.version}` : `Included with the current HyperCDR release`}</p></div></div><div className="divide-y divide-slate-100">{!manifestReady ? <div className="px-5 py-4 text-xs text-slate-500" role="status"><p>{releaseManifestMessage(loading, manifestError, displayedRelease?.version)}</p>{!loading && <button type="button" className="hbdr-dr-action-secondary mt-3" onClick={() => void loadCatalog(true)}>Retry component information</button>}</div> : clusterComponents.map(name => { const component=displayedManifest[name]; return <div key={name} className="grid items-center gap-3 px-5 py-3.5 md:grid-cols-[minmax(220px,1fr)_160px_minmax(260px,1.5fr)]"><strong className="text-xs text-slate-800">{componentDisplayName(name)}</strong><span className="text-xs font-semibold text-slate-600">{componentDisplayVersion(name, component?.version)}</span><div className="min-w-0"><span className="block truncate font-mono text-[10px] text-slate-400">{component?.image || 'No image in release manifest'}</span>{component?.imageDigest&&<span className="mt-0.5 block font-mono text-[9px] text-slate-400">sha256:{shortDigest(component.imageDigest)}</span>}</div></div>})}</div></section>
      {platformUpgrades.length>0&&<section className="hbdr-section-card overflow-hidden"><div className="hbdr-section-toolbar"><div><h3>Upgrade History</h3><p>Recent platform upgrade results.</p></div></div><div className="divide-y divide-slate-100 px-5">{platformUpgrades.slice(0,5).map(job=><div key={job.id} className="flex items-center justify-between py-3 text-xs"><span>{job.fromVersion} → <strong>{job.targetVersion}</strong></span><span className={job.status==='succeeded'?'font-bold text-emerald-700':job.status==='failed'?'font-bold text-rose-700':'text-slate-500'}>{job.status==='succeeded'?'Succeeded':job.status==='failed'?'Failed':`${job.progress}%`}</span></div>)}</div></section>}
    </motion.div>
  );
}
