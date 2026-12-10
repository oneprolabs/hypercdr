import type { ReactNode } from 'react';
import { Archive } from 'lucide-react';
import PageTitleBar from '../../components/page-title-bar';
import { PageModule } from '../../components/page-module';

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
      <PageModule pageName="storage">{children}</PageModule>
    </div>
  );
}
