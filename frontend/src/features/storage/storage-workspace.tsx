import React, { useEffect, useState, type ReactNode } from 'react';
import { Archive } from 'lucide-react';
import PageTitleBar from '../../components/page-title-bar';

const PAGE_LOAD_TIMEOUT_MS = 10_000;

function ModuleLoadError({ message }: { message: string }) {
  return (
    <div className="hbdr-dr-table-card flex min-h-48 flex-col items-center justify-center gap-3 p-4" role="alert">
      <p>{message}</p>
      <button type="button" className="hbdr-dr-more" onClick={() => window.location.reload()}>Reload page</button>
    </div>
  );
}

function ModuleLoading() {
  const [timedOut, setTimedOut] = useState(false);
  useEffect(() => {
    const timer = window.setTimeout(() => setTimedOut(true), PAGE_LOAD_TIMEOUT_MS);
    return () => window.clearTimeout(timer);
  }, []);

  if (timedOut) return <ModuleLoadError message="The storage page is taking longer than expected to load." />;
  return (
    <div className="hbdr-dr-table-card flex min-h-48 items-center justify-center p-4" role="status">
      Loading storage page…
    </div>
  );
}

class StorageModuleBoundary extends React.Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  render() {
    return this.state.failed
      ? <ModuleLoadError message="The storage page could not be loaded." />
      : this.props.children;
  }
}

export function StorageWorkspace({ children }: { children: ReactNode }) {
  return (
    <div className="storage-page space-y-5">
      <PageTitleBar>
        <div className="flex items-center gap-3">
          <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border border-slate-200 bg-slate-50 text-blue-600 shadow-sm"><Archive size={18} /></div>
          <div className="hbdr-storage-page-title">
            <h3 className="text-xs font-black uppercase tracking-tight text-slate-800">Storage</h3>
            <p className="mt-0.5 text-[11px] font-medium text-slate-400">Maintain shared restore-point repositories across clusters.</p>
          </div>
        </div>
      </PageTitleBar>
      <StorageModuleBoundary>
        <React.Suspense fallback={<ModuleLoading />}>{children}</React.Suspense>
      </StorageModuleBoundary>
    </div>
  );
}
