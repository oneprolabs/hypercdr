import { useCallback, useEffect, useRef, useState } from 'react';
import { Check, CreditCard, RefreshCw } from 'lucide-react';
import { apiGet, apiPost } from '../../api/client';
import type { FrontendModuleContext } from '../../app/extensions';
import { formatLocalDateTime } from '../../lib/date-time';
import { SettingsHeader } from './organization-settings';
import { LicensePage } from './license-page';
import { EnterpriseContact } from './subscription-sales';
import { clearBillingReturn } from './billing-return';
import { subscriptionStatusLabel, workerQuotaNotice, type SubscriptionSnapshot } from './subscription-model';
import './tenant-access.css';

type SubscriptionResponse = {
  mode: 'online' | 'offline';
  usage: {
    source: 'subscription' | 'license'; plan: 'free' | 'commercial'; status: string;
    unlimited?: boolean; validUntil?: string; workerNodes: number; maxWorkerNodes: number;
    workerNodesOverLimit: boolean; workerGracePeriodEndsAt?: string; workerTasksBlocked: boolean;
  };
  subscription: SubscriptionSnapshot | null;
  canManage: boolean;
};
const money = (minor: number) => new Intl.NumberFormat('en-US', { style: 'currency', currency: 'USD', maximumFractionDigits: 0 }).format(minor / 100);

export function SubscriptionPage(context: FrontendModuleContext) {
  const [data, setData] = useState<SubscriptionResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [subscribedNodes, setSubscribedNodes] = useState('');
  const [interval, setInterval] = useState<'month' | 'year'>('month');
  const [selected, setSelected] = useState<'flex' | null>(null);
  const [contactOpen, setContactOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [checkoutError, setCheckoutError] = useState('');
  const request = useRef(0);
  const initialized = useRef(false);
  useEffect(() => { clearBillingReturn(window.history, window.location.href); }, []);
  const load = useCallback(async () => {
    const version = ++request.current;
    setLoading(true);
    setError('');
    try {
      const response = await apiGet<SubscriptionResponse>('/api/v1/saas/subscription');
      if (version !== request.current) return;
      setData(response);
      if (!initialized.current) {
        setSubscribedNodes(String(Math.max(6, response.usage.workerNodes)));
        initialized.current = true;
      }
    } catch (failure) {
      if (version === request.current) setError(failure instanceof Error ? failure.message : 'Could not load subscription.');
    } finally {
      if (version === request.current) setLoading(false);
    }
  }, []);
  useEffect(() => { void load(); return () => { request.current++; }; }, [load]);
  useEffect(() => { setCheckoutError(''); }, [subscribedNodes, data?.usage.workerNodes, interval, selected]);

  if (data?.mode === 'offline') return <LicensePage {...context} />;
  const usage = data?.usage;
  const snapshot = data?.subscription;
  const paid = usage?.plan === 'commercial';
  const knownPlan = snapshot?.plan.id.startsWith('flex-') ? 'Flex' : snapshot?.plan.id.startsWith('business-') || snapshot?.plan.id === 'business' ? 'Business (legacy)' : snapshot?.plan.id.startsWith('enterprise') ? 'Enterprise' : null;
  const currentPlan = paid ? knownPlan || (usage?.source === 'license' ? 'License' : 'Previous paid plan') : 'Free';
  const quantity = subscribedNodes.trim() === '' ? NaN : Number(subscribedNodes);
  const minimumNodes = Math.max(1, usage?.workerNodes ?? 0);
  const validNodes = Number.isInteger(quantity) && quantity >= minimumNodes && quantity <= 1000000;
  const factor = interval === 'year' ? 10 : 1;
  const flexPrice = validNodes ? quantity * 4900 * factor : null;
  const checkout = async () => {
    if (selected !== 'flex' || !validNodes || !data?.canManage || busy) return;
    setBusy(true);
    setCheckoutError('');
    try {
      const response = await apiPost<{ url: string }>('/api/v1/saas/subscription/checkout', { planId: `flex-${interval === 'year' ? 'annual' : 'monthly'}`, quantity });
      const destination = new URL(response.url);
      if (destination.protocol !== 'https:' || destination.hostname !== 'checkout.stripe.com') throw new Error('Invalid checkout destination.');
      window.location.assign(destination.href);
    } catch (failure) {
      setCheckoutError(failure instanceof Error ? failure.message : 'Checkout could not be opened.');
    } finally { setBusy(false); }
  };

  return <section className="ee-organization-access hc-subscription-page">
    <SettingsHeader title="Subscription & billing" description="Manage your plan, node capacity and billing cycle." icon={<CreditCard size={18} />} />
    <div className="ee-settings-panel">
      <header><h4>Current subscription</h4><button className="hbdr-dr-action-secondary" disabled={loading} onClick={() => void load()}><RefreshCw size={14} />Refresh</button></header>
      {error && <p className="ee-settings-error" role="alert">{error} Refresh to retry.</p>}
      {loading && !data && <p role="status">Loading subscription…</p>}
      {usage && <>
        <div className="hc-member-overview">
          <div className="hc-member-identity"><span>Your plan</span><div><strong>{currentPlan}</strong><span className="hc-subscription-label">{paid && snapshot ? subscriptionStatusLabel(snapshot.status) : paid ? 'Licensed' : 'Free account'}</span></div><small>{paid ? 'Paid membership' : 'Free forever · No credit card required'}</small></div>
          <div><span>Worker node usage</span><strong>{usage.workerNodes} <small>/ {usage.unlimited ? 'Unlimited' : usage.maxWorkerNodes} nodes</small></strong>{!usage.unlimited && <progress aria-label="Worker node usage" value={Math.min(usage.workerNodes, usage.maxWorkerNodes)} max={Math.max(1, usage.maxWorkerNodes)} />}<small>{usage.workerNodesOverLimit ? 'Over quota · Review your capacity' : usage.unlimited ? 'Unlimited capacity included' : `${Math.max(0, usage.maxWorkerNodes - usage.workerNodes)} nodes available`}</small></div>
          <div><span>Current billing</span><strong>{paid && snapshot ? `${money(snapshot.plan.amountMinor)} / ${snapshot.plan.interval}` : paid ? 'License-based' : '$0'}</strong><small>{paid && usage.validUntil ? `Paid through ${formatLocalDateTime(usage.validUntil)}` : 'No expiry'}</small></div>
        </div>
        {paid && (!knownPlan || knownPlan === 'Business (legacy)') && <p className="hc-access-note">Your existing subscription and contracted benefits are preserved. No automatic migration or repricing applies.</p>}
        {snapshot?.cancelAtPeriodEnd && <p className="hc-access-note">Cancellation scheduled. Confirmed paid access remains until the paid-through date.</p>}
        {usage.workerNodesOverLimit && <div className={`hc-access-note hc-quota-warning ${usage.workerTasksBlocked ? 'hc-access-note-danger' : 'hc-access-note-warning'}`} role="alert">
          <div><strong>{paid ? 'Subscribed node quota exceeded' : 'Free plan node limit exceeded'} · {usage.workerNodes} / {usage.maxWorkerNodes} nodes</strong><p>{workerQuotaNotice(usage, usage.workerGracePeriodEndsAt ? formatLocalDateTime(usage.workerGracePeriodEndsAt) : '')}</p><p>{paid ? 'Increase your subscribed node quota to remove restrictions.' : 'Upgrade to Flex to cover all your nodes and avoid restrictions.'}</p></div>
          <button className="hbdr-dr-action-primary" disabled={busy || !data?.canManage} onClick={() => { setSelected('flex'); setSubscribedNodes(String(Math.max(6, usage.workerNodes))); window.requestAnimationFrame(() => document.getElementById('hc-subscribed-nodes')?.focus()); }}>{paid ? 'Configure Flex' : 'Upgrade to Flex'}</button>
        </div>}
      </>}
    </div>
    {data && <div className="ee-settings-panel">
      <header><div><h4>Available plans</h4><span className="hc-subscription-muted">All plans include unlimited cluster registrations.</span></div><span className="hc-subscription-muted">Prices in USD</span></header>
      <div className="hc-subscription-plans hc-worker-plans">
        <article onClick={() => { if (!busy) setSelected(null); }} className={`hc-subscription-plan${currentPlan === 'Free' ? ' is-current' : ''}`}>
          <div className="hc-subscription-plan-heading"><h5>Free</h5>{currentPlan === 'Free' && <span className="hc-subscription-label">Current plan</span>}</div>
          <p>For small environments</p><p className="hc-subscription-price">$0 <small>forever</small></p>
          <ul><li><Check size={14} />Up to 5 worker nodes</li><li><Check size={14} />No credit card required</li><li><Check size={14} />Free forever</li></ul>
          <footer><button className="hbdr-dr-action-secondary" disabled={busy} onClick={() => setSelected(null)}>{currentPlan === 'Free' ? 'Current plan' : 'View free tier'}</button></footer>
        </article>
        <article onClick={() => { if (!busy) setSelected('flex'); }} className={`hc-subscription-plan${currentPlan === 'Flex' ? ' is-current' : ''}${selected === 'flex' ? ' is-selected' : ''}`}>
          <div className="hc-subscription-plan-heading"><h5>Flex</h5>{currentPlan === 'Flex' && <span className="hc-subscription-label">Current plan</span>}</div>
          <p>Flexible node-based pricing</p><p className="hc-subscription-price">$49 <small>/ node / month</small></p>
          <ul><li><Check size={14} />All subscribed nodes are charged</li><li><Check size={14} />Reserve capacity for expansion</li><li><Check size={14} />30-day over-quota grace period</li></ul>
          <footer><button className="hbdr-dr-action-secondary" disabled={busy} aria-label="Configure Flex" aria-pressed={selected === 'flex'} onClick={() => setSelected('flex')}>Configure Flex</button></footer>
        </article>
        <article onClick={() => { if (!busy) { setSelected(null); setContactOpen(true); } }} className={`hc-subscription-plan${currentPlan === 'Enterprise' ? ' is-current' : ''}`}>
          <div className="hc-subscription-plan-heading"><h5>Enterprise</h5>{currentPlan === 'Enterprise' && <span className="hc-subscription-label">Current plan</span>}</div>
          <p>Tailored to your organization</p><p className="hc-subscription-price">Custom Pricing</p>
          <ul><li><Check size={14} />Contract-based node capacity</li><li><Check size={14} />Customized pricing and service terms</li><li><Check size={14} />Talk to sales about your requirements</li></ul>
          <footer><button className="hbdr-dr-action-secondary" disabled={busy} onClick={() => { setSelected(null); setContactOpen(true); }}>Contact Sales</button></footer>
        </article>
      </div>
      {selected ? <>
        <div className="hc-flex-cycle"><strong>Configure Flex</strong><div className="hc-billing-choice" aria-label="Flex billing cycle"><button aria-pressed={interval === 'month'} className={interval === 'month' ? 'is-active' : ''} disabled={busy} onClick={() => setInterval('month')}>Monthly</button><button aria-pressed={interval === 'year'} className={interval === 'year' ? 'is-active' : ''} disabled={busy} onClick={() => setInterval('year')}>Annual <small>Pay for 10 months · Save 16.7%</small></button></div></div>
        <div className="hc-plan-config-bar">
          <div className="hc-config-plan"><strong>Flex</strong><span>{money(4900 * factor)} / node / {interval}</span></div>
          <div className="hc-config-nodes"><div><span>Current usage</span><strong>{usage?.workerNodes ?? 0} nodes</strong></div><label htmlFor="hc-subscribed-nodes"><span>Subscribed nodes</span><input id="hc-subscribed-nodes" type="number" min={minimumNodes} max="1000000" step="1" value={subscribedNodes} disabled={busy} onChange={event => setSubscribedNodes(event.target.value)} aria-describedby="hc-config-help" /></label></div>
          <div className="hc-config-price" aria-live="polite"><span>{validNodes ? quantity : '—'} nodes total</span><strong>{flexPrice === null ? '—' : money(flexPrice)}<small> / {interval}</small></strong></div>
          <button className="hbdr-dr-action-primary" disabled={!data.canManage || busy || !validNodes} onClick={() => void checkout()}>{busy ? 'Opening…' : 'Subscribe to Flex'}</button>
        </div>
        <p id="hc-config-help" className="hc-subscription-footnote">Allow extra nodes for future expansion. All subscribed nodes are billed; the 5-node free allowance is not deducted.</p>
        {selected === 'flex' && !validNodes && <p className="ee-settings-error" role="alert">Enter a whole number between {minimumNodes} and 1,000,000. Subscription capacity cannot be lower than current usage.</p>}
      </> : <p className="hc-subscription-footnote">Choose a plan to configure your subscription. Your current plan remains {currentPlan}.</p>}
      {checkoutError && <p className="ee-settings-error" role="alert">{checkoutError}</p>}
      {selected && <p className="hc-subscription-footnote">Continue to Stripe sandbox to confirm payment. Your plan changes only after payment is verified.</p>}
      {!data.canManage && <p className="hc-access-note">Only organization administrators can manage subscriptions.</p>}
      <details className="hc-subscription-rules"><summary>Node billing and over-quota rules</summary><div><section><h5>Free versus Flex</h5><p>Free includes up to 5 nodes. Flex charges every subscribed node; the first 5 are not deducted. Annual subscriptions cost 10 monthly payments for a full year. Enterprise capacity, pricing and service terms are agreed by contract.</p></section><section><h5>30-day grace period</h5><p>Tasks continue normally while over quota for 30 days. Afterward, new Sync, Drill and recovery tasks are restricted. Existing recovery points and running tasks are unaffected. Cluster registration remains available.</p></section></div></details>
    </div>}
    {contactOpen && <EnterpriseContact email={context.currentUser.email || ''} nodes={Math.max(1, usage?.workerNodes || 0)} canManage={!!data?.canManage} onClose={() => setContactOpen(false)} />}
  </section>;
}
