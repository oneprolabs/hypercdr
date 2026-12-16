import { useEffect, useState } from 'react';
import { RefreshCw } from 'lucide-react';
import PageTitleBar from '../../components/page-title-bar';
import { HyperTable, type HyperTableColumn } from '../../components/table';
import { apiGet } from '../../api/client';
import { formatLocalDateTime } from '../../lib/date-time';
import { OperationsScope, scopeParams, type OperationsUser } from './operations-scope';
type Issue={id:string;severity:string;title:string;resource:string;resourceType:string;resourceId:string;tenantId:string;clusterId?:string;taskId?:string;message:string;checkedAt?:string};
type Health={status:string;checkedAt:string;issues:Issue[];runningTasks:number;notes:string[]};
export default function OperationsCenterPage({ currentUser, openResource, openTasks }: {currentUser:OperationsUser;openResource:(type:string,id:string,clusterId?:string)=>void;openTasks:()=>void}) {
 const [scope,setScope]=useState(currentUser.systemAdmin?'system':currentUser.tenantId);const [data,setData]=useState<Health|null>(null);const [error,setError]=useState('');const [loading,setLoading]=useState(true);const [refresh,setRefresh]=useState(0);const [selected,setSelected]=useState<Issue|null>(null);
 useEffect(() => {
   const scopeLifetime = new AbortController();
   let checking = false;
   let lastCheckStarted = 0;

   const load = async () => {
     if (document.hidden || checking) return;
     checking = true;
     lastCheckStarted = Date.now();
     setLoading(true);
     try {
       const signal = AbortSignal.any([scopeLifetime.signal, AbortSignal.timeout(15000)]);
       const response = await apiGet<Health>(`/api/v1/operations/health?${scopeParams(scope)}`, signal);
       if (scopeLifetime.signal.aborted) return;
       setData(response);
       setError('');
     } catch (error) {
       if (!scopeLifetime.signal.aborted) setError(error instanceof Error ? error.message : 'Health check failed');
     } finally {
       checking = false;
       if (!scopeLifetime.signal.aborted) setLoading(false);
     }
   };

   const refreshIfStale = () => {
     if (Date.now() - lastCheckStarted >= 30000) void load();
   };
   void load();
   const timer = window.setInterval(refreshIfStale, 30000);
   document.addEventListener('visibilitychange', refreshIfStale);
   return () => {
     scopeLifetime.abort();
     window.clearInterval(timer);
     document.removeEventListener('visibilitychange', refreshIfStale);
   };
 }, [scope, refresh]);
 const columns:HyperTableColumn<Issue>[]=[
 {id:'severity',header:'State',accessorFn:i=>i.severity,size:110,cell:info=><span className={info.row.original.severity==='critical'?'text-rose-700':info.row.original.severity==='unknown'?'text-slate-500':'text-amber-700'}>{info.row.original.severity}</span>},
 {id:'title',header:'Current issue',accessorFn:i=>i.title,size:260},
 {id:'resource',header:'Resource',accessorFn:i=>i.resource,size:180},
 {id:'message',header:'Impact / next step',accessorFn:i=>i.message,size:400},
 {id:'checkedAt',header:'Observed at',accessorFn:i=>i.checkedAt||'',size:180,cell:info=>formatLocalDateTime(info.row.original.checkedAt)||'Not observed'},
 ];
 const changeScope=(value:string)=>{setScope(value);setData(null);setSelected(null);setError('');setLoading(true)};
 return <div className="operations-center-page space-y-4">
   <PageTitleBar>
     <div>
       <h3 className="text-sm font-bold">System Health</h3>
       <p className="mt-1 text-xs text-slate-500">Current availability and issues that still need attention.</p>
     </div>
   </PageTitleBar>
   <div className="flex items-center justify-between gap-3">
     <OperationsScope user={currentUser} value={scope} onChange={changeScope} allowSystem />
     <div className="hbdr-list-tool shrink-0">
       <button type="button" aria-label="Refresh health" title={loading ? 'Checking health…' : 'Refresh health'} disabled={loading} onClick={() => setRefresh(v => v + 1)}>
         <RefreshCw size={14} aria-hidden="true" className={loading ? 'motion-safe:animate-spin' : undefined} />
       </button>
     </div>
   </div>
 {error&&<div role="alert" className="hbdr-management-notice is-error">Health check failed. {error} {data?'Previous observations are shown; current health is unknown.':''}<button onClick={()=>setRefresh(v=>v+1)}>Retry</button></div>}
 <div className="hbdr-dr-table-card flex flex-wrap items-center gap-6 px-4 py-3 text-xs"><span>Observed health: <strong>{error?'Unknown':data?.status||'Checking'}</strong></span><span>Current issues: <strong>{data?.issues.length??'—'}</strong></span><span>Running operations: <strong>{data?.runningTasks??'—'}</strong></span><span className="text-slate-500">Checked: {formatLocalDateTime(data?.checkedAt)||'Not checked'}</span>{scope===currentUser.tenantId&&<button className="text-blue-600" onClick={openTasks}>View tasks</button>}</div>
 <div className="hbdr-dr-table-card"><HyperTable variant="page" density="comfortable" columns={columns} data={data?.issues||[]} getRowId={i=>i.id} onRowClick={row=>setSelected(row)} emptyMessage={loading&&!data?'Checking current health…':error?'Current health could not be determined.':'No current issues were found in the available observations.'}/></div>
 <p className="text-xs text-slate-500">{data?.notes.join(' ')}</p>
 {selected&&<><div className="hbdr-filter-drawer-backdrop" onClick={()=>setSelected(null)}/><aside className="hbdr-filter-drawer" role="dialog" aria-modal="true" aria-label="Health issue details"><div className="hbdr-filter-drawer-head"><h3>{selected.title}</h3><button onClick={()=>setSelected(null)} aria-label="Close issue details">×</button></div><div className="hbdr-filter-drawer-body space-y-4"><p>{selected.resource}</p><p className="text-xs">{selected.message}</p><p className="text-xs text-slate-500">Observation: {formatLocalDateTime(selected.checkedAt)||'Unavailable'}</p>{selected.tenantId!==currentUser.tenantId&&<p className="text-xs text-slate-500">This observation belongs to another organization. Business navigation remains restricted to your organization.</p>}</div><div className="hbdr-filter-drawer-actions"><button onClick={()=>setSelected(null)}>Close</button>{selected.tenantId===currentUser.tenantId&&<button className="hbdr-dr-action-primary" onClick={()=>openResource(selected.resourceType,selected.resourceId,selected.clusterId)}>View {selected.resourceType==='task'?'task details':selected.resourceType}</button>}</div></aside></>}
 </div>;
}
