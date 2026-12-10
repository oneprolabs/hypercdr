import React, { useEffect, useState, type ReactNode } from 'react';

const PAGE_LOAD_TIMEOUT_MS = 10_000;

function ModuleLoadError({ message }: { message: string }) {
  return (
    <div className="hbdr-dr-table-card flex min-h-48 flex-col items-center justify-center gap-3 p-4" role="alert">
      <p>{message}</p>
      <button type="button" className="hbdr-dr-more" onClick={() => window.location.reload()}>Reload page</button>
    </div>
  );
}

function ModuleLoading({ pageName }: { pageName: string }) {
  const [timedOut, setTimedOut] = useState(false);
  useEffect(() => {
    const timer = window.setTimeout(() => setTimedOut(true), PAGE_LOAD_TIMEOUT_MS);
    return () => window.clearTimeout(timer);
  }, []);

  if (timedOut) return <ModuleLoadError message={`The ${pageName} page is taking longer than expected to load.`} />;
  return (
    <div className="hbdr-dr-table-card flex min-h-48 items-center justify-center p-4" role="status">
      Loading {pageName} page…
    </div>
  );
}

class PageModuleBoundary extends React.Component<{ children: ReactNode; pageName: string }, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  render() {
    return this.state.failed
      ? <ModuleLoadError message={`The ${this.props.pageName} page could not be loaded.`} />
      : this.props.children;
  }
}

export function PageModule({ children, pageName }: { children: ReactNode; pageName: string }) {
  return (
    <PageModuleBoundary pageName={pageName}>
      <React.Suspense fallback={<ModuleLoading pageName={pageName} />}>{children}</React.Suspense>
    </PageModuleBoundary>
  );
}
