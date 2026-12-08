import { useEffect, useState } from 'react';
import { apiGet } from '../../api/client';
import type { ApiLoginResponse } from '../../auth/types';
export type OperationsUser = ApiLoginResponse['user'];
export function scopeParams(scope: string) { return new URLSearchParams(scope === 'system' ? { scope: 'system' } : { tenantId: scope }); }
export function OperationsScope({ user, value, onChange, allowSystem = false }: { user: OperationsUser; value: string; onChange: (value: string) => void; allowSystem?: boolean }) {
 const [tenants,setTenants]=useState<{id:string;name:string}[]>([]); const [error,setError]=useState('');
 useEffect(()=>{let active=true;if(user.systemAdmin) void apiGet<{items:{id:string;name:string}[]}>('/api/v1/operations/tenants').then(r=>{if(active)setTenants(r.items)}).catch(()=>{if(active)setError('Organization choices could not be loaded. Your organization remains available.')});return()=>{active=false}},[user.systemAdmin,user.tenantId]);
 const organizationName=user.tenantName || tenants.find(t=>t.id===user.tenantId)?.name || user.tenantId;
 return <div className="flex flex-wrap items-center gap-3 text-xs"><label className="flex items-center gap-2"><span className="text-slate-500">Scope</span><select aria-label="Operations scope" className="hbdr-dr-action-secondary" value={value} onChange={e=>onChange(e.target.value)}>{allowSystem&&user.systemAdmin&&<option value="system">Platform overview</option>}<option value={user.tenantId}>My organization · {organizationName}</option>{user.systemAdmin&&tenants.filter(t=>t.id!==user.tenantId).map(t=><option key={t.id} value={t.id}>{t.name}</option>)}</select></label>{user.systemAdmin&&value!==user.tenantId&&<span className="text-slate-500">Explicit administrative scope · access is recorded</span>}{error&&<span role="status" className="text-amber-700">{error}</span>}</div>;
}
