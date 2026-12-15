import { useEffect, useMemo, useRef, useState } from 'react';
import { Download, RefreshCw } from 'lucide-react';
import PageTitleBar from '../../components/page-title-bar';
import { HyperTable, type HyperTableColumn } from '../../components/table';
import { apiDownload, apiGet, apiPost } from '../../api/client';
import { formatLocalDateTime, getUserTimeZone } from '../../lib/date-time';
import { OperationsScope, scopeParams, type OperationsUser } from './operations-scope';
import SupportBundlePage from './support-bundle-page';
type Log={id:string;eventAt:string;level:string;component:string;message:string;taskId?:string;requestId?:string;details?:Record<string,unknown>};
export default function DiagnosticLogsPage({currentUser,toast,initialTaskId='',initialTool='logs'}:{currentUser:OperationsUser;toast:(message:string)=>void;advancedTenancy?:boolean;initialTaskId?:string;initialTool?:'logs'|'bundles'}) {
 const [tool,setTool]=useState(initialTool);const [source,setSource]=useState(currentUser.systemAdmin?'platform':'cluster');const [scope,setScope]=useState(currentUser.systemAdmin?'system':currentUser.tenantId);const [clusters,setClusters]=useState<{id:string;name:string}[]>([]);const [cluster,setCluster]=useState('');const [component,setComponent]=useState('');const [level,setLevel]=useState('');const [query,setQuery]=useState(initialTaskId);const [hours,setHours]=useState('1');const [offset,setOffset]=useState(0);const [logs,setLogs]=useState<Log[]>([]);const [loading,setLoading]=useState(initialTool === 'logs');const [collecting,setCollecting]=useState(false);const [error,setError]=useState('');const [notice,setNotice]=useState('');const [refresh,setRefresh]=useState(0);const [selected,setSelected]=useState<Log|null>(null);
 const collectionGeneration=useRef(0);
 useEffect(()=>{collectionGeneration.current+=1;setCollecting(false);setNotice('');return()=>{collectionGeneration.current+=1}},[scope,source,cluster,component,tool]);
 useEffect(()=>{setQuery(initialTaskId);setOffset(0)},[initialTaskId]);
 const from=useMemo(()=>new Date(Date.now()-Number(hours)*3600000).toISOString(),[hours,refresh]);
 const params=useMemo(()=>{const p=scopeParams(scope);p.set('source',source);p.set('from',from);p.set('limit','200');p.set('offset',String(offset));if(cluster&&source==='cluster')p.set('clusterId',cluster);if(component)p.set('component',component);if(level)p.set('level',level);if(query)p.set('q',query);return p},[scope,source,from,offset,cluster,component,level,query]);
 useEffect(() => {
   if (tool !== 'logs' || source !== 'cluster' || scope === 'system') return;
   const request = new AbortController();
   const signal = AbortSignal.any([request.signal, AbortSignal.timeout(15000)]);
   void apiGet<{ items: { id: string; name: string }[] }>(`/api/v1/diagnostic-log-sources?${scopeParams(scope)}`, signal)
     .then(response => { if (!request.signal.aborted) setClusters(response.items); })
     .catch(() => { if (!request.signal.aborted) setError('Cluster sources could not be loaded'); });
   return () => request.abort();
 }, [scope, source, tool]);
 const lastRequestedQuery = useRef(query);
 useEffect(() => {
   if (tool !== 'logs') return;
   const request = new AbortController();
   setLoading(true);
   const load = async () => {
     lastRequestedQuery.current = query;
     try {
       const signal = AbortSignal.any([request.signal, AbortSignal.timeout(15000)]);
       const response = await apiGet<{ items: Log[] }>(`/api/v1/diagnostic-logs?${params}`, signal);
       if (request.signal.aborted) return;
       setLogs(response.items);
       setError('');
     } catch (error) {
       if (!request.signal.aborted) setError(error instanceof Error ? error.message : 'Log search failed');
     } finally {
       if (!request.signal.aborted) setLoading(false);
     }
   };
   const timer = query !== lastRequestedQuery.current ? window.setTimeout(() => void load(), 200) : undefined;
   if (timer === undefined) void load();
   return () => {
     window.clearTimeout(timer);
     request.abort();
   };
 }, [params, query, tool]);
 const reset=()=>{setOffset(0);setLogs([]);setSelected(null);setNotice('');setError('')};
 const switchSource=(value:string)=>{setSource(value);setScope(value==='platform'?'system':currentUser.tenantId);setCluster('');setComponent('');setClusters([]);reset()};
 const collect=async()=>{if(!cluster||!component)return;const generation=collectionGeneration.current;setCollecting(true);setNotice('Collecting component logs. Retained history remains available.');try{const response=await apiPost<{coverageComplete:boolean;message?:string}>(`/api/v1/clusters/${cluster}/logs/search`,{component,from,to:new Date().toISOString()});if(generation!==collectionGeneration.current)return;setNotice(response.coverageComplete?'Requested interval is covered.':response.message||'Only part of the interval is still retained by the cluster.');setRefresh(v=>v+1)}catch(e){if(generation!==collectionGeneration.current)return;setNotice('Collection failed; retained logs can still be searched.');setError(e instanceof Error?e.message:'Collection failed')}finally{if(generation===collectionGeneration.current)setCollecting(false)}};
 const download=async()=>{try{const p=new URLSearchParams(params);p.set('timezone',getUserTimeZone());const blob=await apiDownload(`/api/v1/diagnostic-logs/export?${p}`);const url=URL.createObjectURL(blob);const a=document.createElement('a');a.href=url;a.download=`hypercdr-${source}-logs.log`;a.click();URL.revokeObjectURL(url)}catch(e){setError(e instanceof Error?e.message:'Export failed')}};
 const columns:HyperTableColumn<Log>[]=[{id:'time',header:'Time',accessorFn:i=>i.eventAt,size:190,cell:info=>formatLocalDateTime(info.row.original.eventAt)},{id:'level',header:'Level',accessorFn:i=>i.level,size:90},{id:'component',header:'Component',accessorFn:i=>i.component,size:140},{id:'message',header:'Message',accessorFn:i=>i.message,size:500},{id:'task',header:'Task / request',accessorFn:i=>i.taskId||i.requestId||'—',size:170}];
 return <div className="diagnostic-logs-page space-y-5"><PageTitleBar><div className="flex flex-wrap items-center justify-between gap-3"><div><h3 className="text-sm font-bold">Diagnostic Logs</h3><p className="mt-1 text-xs text-slate-500">Search retained component logs or collect scoped support materials.</p></div><div className="flex gap-2" role="tablist" aria-label="Diagnostic tools"><button className="hbdr-dr-action-secondary" role="tab" aria-selected={tool==='logs'} onClick={()=>setTool('logs')}>Logs</button><button className="hbdr-dr-action-secondary" role="tab" aria-selected={tool==='bundles'} onClick={()=>setTool('bundles')}>Support bundles</button></div></div></PageTitleBar>
 {tool==='bundles'?<SupportBundlePage currentUser={currentUser} toast={toast}/>:<><div className="flex flex-wrap items-center gap-4">{currentUser.systemAdmin&&<select aria-label="Log source" className="hbdr-dr-action-secondary" value={source} onChange={e=>switchSource(e.target.value)}><option value="platform">Platform logs</option><option value="cluster">Cluster component logs</option></select>}<OperationsScope user={currentUser} value={scope} allowSystem={source==='platform'} onChange={v=>{setScope(v);setCluster('');setClusters([]);reset()}}/></div>
 <div className="hbdr-dr-table-card"><div className="hbdr-dr-table-head"><div className="hbdr-dr-toolbar"><div className="hbdr-dr-query-group">{source==='cluster'&&<select aria-label="Log cluster" value={cluster} onChange={e=>{setCluster(e.target.value);reset()}}><option value="">All clusters</option>{clusters.map(c=><option key={c.id} value={c.id}>{c.name}</option>)}</select>}<select aria-label="Log component" value={component} onChange={e=>{setComponent(e.target.value);reset()}}><option value="">All components</option>{(source==='platform'?['platform-api','platform-upgrader','task']:['comm-agent','velero','node-agent']).map(c=><option key={c}>{c}</option>)}</select><select aria-label="Log level" value={level} onChange={e=>{setLevel(e.target.value);reset()}}><option value="">All levels</option>{['info','warning','error','debug'].map(l=><option key={l}>{l}</option>)}</select><select aria-label="Log time range" value={hours} onChange={e=>{setHours(e.target.value);reset()}}><option value="1">Last hour</option><option value="24">Last 24 hours</option><option value="168">Last 7 days</option></select><label className="hbdr-dr-search"><input aria-label="Search diagnostic logs" placeholder="Message, Task ID or Request ID" value={query} onChange={e=>{setQuery(e.target.value);reset()}}/></label></div><div className="hbdr-dr-action-group"><button className="hbdr-dr-action-secondary" disabled={loading} onClick={()=>setRefresh(v=>v+1)}><RefreshCw size={14}/>Refresh</button><button className="hbdr-dr-action-secondary" disabled={loading} onClick={()=>void download()}><Download size={14}/>Export</button></div></div></div>
 {error&&<div role="alert" className="hbdr-management-notice is-error">{error}<button onClick={()=>setRefresh(v=>v+1)}>Retry</button></div>}{notice&&<p role="status" className="px-4 py-2 text-xs">{notice}</p>}<HyperTable pagination={false} variant="page" density="comfortable" columns={columns} data={logs} getRowId={i=>i.id} onRowClick={row=>setSelected(row)} emptyMessage={loading?'Searching retained logs…':error?'Logs could not be loaded.':'No retained entries match this range. This does not prove that no error occurred.'}/><div className="flex flex-wrap items-center justify-between gap-3 border-t border-slate-100 px-4 py-3 text-xs"><span className="text-slate-500">Retained history · up to 200 entries per page · exports contain up to 5,000 entries</span><div className="flex gap-3"><button disabled={loading||offset===0} onClick={()=>{setOffset(v=>v-200);setLogs([])}}>Previous</button><button disabled={loading||logs.length<200} onClick={()=>{setOffset(v=>v+200);setLogs([])}}>Next</button></div></div></div>
 {source==='cluster'&&<div className="flex flex-wrap items-center gap-3 text-xs"><button className="hbdr-dr-action-secondary" disabled={collecting||!cluster||!component||scope!==currentUser.tenantId} onClick={()=>void collect()}>{collecting?'Collecting…':'Collect missing interval'}</button><span className="text-slate-500">Requires an online Agent; only cluster-retained history can be recovered. Collection is limited to your organization.</span></div>}</>}
 {selected&&tool==='logs'&&<><div className="hbdr-filter-drawer-backdrop" onClick={()=>setSelected(null)}/><aside className="hbdr-filter-drawer" role="dialog" aria-modal="true" aria-label="Log details"><div className="hbdr-filter-drawer-head"><h3>{selected.component}</h3><button aria-label="Close log details" onClick={()=>setSelected(null)}>×</button></div><div className="hbdr-filter-drawer-body space-y-3 text-xs"><p>{formatLocalDateTime(selected.eventAt)} · {selected.level}</p><p className="whitespace-pre-wrap break-words">{selected.message}</p><p className="break-all font-mono">{selected.taskId||selected.requestId}</p>{selected.details&&<pre className="overflow-auto whitespace-pre-wrap">{JSON.stringify(selected.details,null,2)}</pre>}</div></aside></>}
 </div>;
}
