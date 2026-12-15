import { useEffect, useMemo, useRef, useState } from 'react';
import { Download, RefreshCw } from 'lucide-react';
import PageTitleBar from '../../components/page-title-bar';
import { HyperTable, type HyperTableColumn } from '../../components/table';
import { apiDownload, apiGet } from '../../api/client';
import { formatLocalDateTime, getUserTimeZone } from '../../lib/date-time';
import { OperationsScope, scopeParams, type OperationsUser } from './operations-scope';
type Audit={id:string;actor:string;action:string;resourceName?:string;resourceType:string;resourceId?:string;result:string;message?:string;createdAt:string;taskId?:string;category:string;tenantId:string};
export default function ActivityLogPage({currentUser,onOpenTask}:{currentUser:OperationsUser;onOpenTask:(id:string)=>void}) {
 const [scope,setScope]=useState(currentUser.tenantId);const [category,setCategory]=useState('');const [query,setQuery]=useState('');const [result,setResult]=useState('');const [range,setRange]=useState('7');const [offset,setOffset]=useState(0);const [refresh,setRefresh]=useState(0);const [items,setItems]=useState<Audit[]>([]);const [more,setMore]=useState(false);const [loading,setLoading]=useState(true);const [exporting,setExporting]=useState(false);const [error,setError]=useState('');const [selected,setSelected]=useState<Audit|null>(null);
 const params=useMemo(()=>{const p=scopeParams(scope);p.set('limit','50');p.set('offset',String(offset));if(category)p.set('category',category);if(query)p.set('q',query);if(result)p.set('result',result);if(range)p.set('from',new Date(Date.now()-Number(range)*86400000).toISOString());return p},[scope,category,query,result,range,offset]);
 const lastRequestedQuery = useRef(query);
 useEffect(() => {
   const request = new AbortController();
   setLoading(true);
   const load = async () => {
     lastRequestedQuery.current = query;
     try {
       const signal = AbortSignal.any([request.signal, AbortSignal.timeout(15000)]);
       const response = await apiGet<{ items: Audit[]; hasMore: boolean }>(`/api/v1/audit-logs?${params}`, signal);
       if (request.signal.aborted) return;
       setItems(response.items);
       setMore(response.hasMore);
       setError('');
     } catch (error) {
       if (!request.signal.aborted) setError(error instanceof Error ? error.message : 'Operation history unavailable');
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
 }, [params, query, refresh]);
 const change=(setter:(v:string)=>void,value:string)=>{setter(value);setOffset(0);setItems([]);setSelected(null);setError('')};
 const download=async()=>{setExporting(true);try{const p=new URLSearchParams(params);p.delete('offset');p.set('timezone',getUserTimeZone());const blob=await apiDownload(`/api/v1/audit-logs/export?${p}`);const url=URL.createObjectURL(blob);const a=document.createElement('a');a.href=url;a.download='hypercdr-activity.csv';a.click();URL.revokeObjectURL(url)}catch(e){setError(e instanceof Error?e.message:'Export failed')}finally{setExporting(false)}};
 const columns:HyperTableColumn<Audit>[]=[{id:'action',header:'Operation',accessorFn:i=>i.action,size:210},{id:'resource',header:'Resource',accessorFn:i=>i.resourceName||i.resourceType,size:220},{id:'category',header:'Category',accessorFn:i=>i.category,size:110},{id:'result',header:'Operation result',accessorFn:i=>i.result,size:150},{id:'actor',header:'User',accessorFn:i=>i.actor,size:180},{id:'time',header:'Time',accessorFn:i=>i.createdAt,size:190,cell:info=>formatLocalDateTime(info.row.original.createdAt)}];
 return <div className="activity-log-page space-y-5"><PageTitleBar><div className="flex items-center justify-between gap-4"><div><h3 className="text-sm font-bold">Activity Log</h3><p className="mt-1 text-xs text-slate-500">Who performed an operation, on which resource, and when. Submitted tasks have a separate execution result.</p></div><button className="hbdr-dr-action-secondary" disabled={loading} onClick={()=>setRefresh(v=>v+1)}><RefreshCw size={14}/>Refresh</button></div></PageTitleBar><OperationsScope user={currentUser} value={scope} allowSystem onChange={v=>{change(setScope,v);if(v==='system')setCategory('platform');}}/>
 <div className="hbdr-dr-table-card"><div className="hbdr-dr-table-head"><div className="hbdr-dr-toolbar"><div className="hbdr-dr-query-group"><select aria-label="Audit category" value={category} onChange={e=>change(setCategory,e.target.value)}><option value="">All categories</option><option value="business" disabled={scope==='system'}>Business operations</option>{currentUser.role==='admin'&&<option value="tenant" disabled={scope==='system'}>Organization management</option>}{currentUser.systemAdmin&&<option value="platform">Platform management</option>}</select><select aria-label="Operation result" value={result} onChange={e=>change(setResult,e.target.value)}><option value="">All results</option><option value="Success">Accepted / successful</option><option value="Failed">Failed</option></select><select aria-label="History time range" value={range} onChange={e=>change(setRange,e.target.value)}><option value="1">Last 24 hours</option><option value="7">Last 7 days</option><option value="30">Last 30 days</option><option value="">All retained history</option></select><label className="hbdr-dr-search"><input aria-label="Search operation history" placeholder="User, operation or resource" value={query} onChange={e=>change(setQuery,e.target.value)}/></label></div><button className="hbdr-dr-action-secondary" disabled={loading||exporting} onClick={()=>void download()}><Download size={14}/>{exporting?'Exporting…':'Export filtered history'}</button></div></div>
 {error&&<div role="alert" className="hbdr-management-notice is-error">{error}<button onClick={()=>setRefresh(v=>v+1)}>Retry</button></div>}<HyperTable pagination={false} variant="page" density="comfortable" columns={columns} data={items} getRowId={i=>i.id} onRowClick={row=>setSelected(row)} emptyMessage={loading?'Loading operation history…':error?'Operation history is unavailable.':'No operations match the selected filters.'}/><div className="flex items-center justify-end gap-3 border-t border-slate-100 px-4 py-3 text-xs"><span>Page {offset/50+1}</span><button className="hbdr-dr-action-secondary" disabled={loading||offset===0} onClick={()=>{setOffset(v=>v-50);setItems([])}}>Previous</button><button className="hbdr-dr-action-secondary" disabled={loading||!more} onClick={()=>{setOffset(v=>v+50);setItems([])}}>Next</button></div></div>
 {selected&&<><div className="hbdr-filter-drawer-backdrop" onClick={()=>setSelected(null)}/><aside className="hbdr-filter-drawer" role="dialog" aria-modal="true" aria-label="Operation details"><div className="hbdr-filter-drawer-head"><h3>Operation Details</h3><button onClick={()=>setSelected(null)} aria-label="Close operation details">×</button></div><div className="hbdr-filter-drawer-body space-y-4 text-xs"><p>{selected.action} · {selected.result}</p><p>{selected.actor} · {formatLocalDateTime(selected.createdAt)}</p><p>{selected.resourceName||selected.resourceType}</p><p className="break-all font-mono">{selected.resourceId}</p>{selected.message&&<p className="whitespace-pre-wrap">{selected.message}</p>}{selected.taskId&&<p>The request was submitted. View the associated task for its current execution result.</p>}</div><div className="hbdr-filter-drawer-actions"><button onClick={()=>setSelected(null)}>Close</button>{selected.taskId&&scope===currentUser.tenantId&&<button className="hbdr-dr-action-primary" onClick={()=>onOpenTask(selected.taskId!)}>View task</button>}</div></aside></>}
 </div>;
}
