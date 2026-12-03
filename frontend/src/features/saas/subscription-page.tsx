import { useCallback, useEffect, useRef, useState } from 'react';
import { AlertCircle, AlertTriangle, ArrowRight, Check, CheckCircle2, Clock3, CreditCard, Info, LoaderCircle, RefreshCw } from 'lucide-react';
import { apiGet, apiPost } from '../../api/client';
import { ConfirmDialog } from '../../components/confirm-dialog';
import type { FrontendModuleContext } from '../../app/extensions';
import { formatLocalDateTime } from '../../lib/date-time';
import { SettingsHeader } from './organization-settings';
import { LicensePage } from './license-page';
import { EnterpriseContact } from './subscription-sales';
import { clearBillingReturn, isBillingConfirmation, refreshBillingReturn } from './billing-return';
import { flexAdjustmentAction, flexConfigurationDefaults, subscriptionStatusLabel, subscriptionStatusTone, workerQuotaNotice, type SubscriptionSnapshot } from './subscription-model';
import './tenant-access.css';

type SubscriptionResponse = {
  mode: 'online' | 'offline';
  usage: {
    source: 'subscription' | 'license'; plan: 'free' | 'commercial'; status: string;
    unlimited?: boolean; validUntil?: string; workerNodes: number; maxWorkerNodes: number;
    workerNodesOverLimit: boolean; workerGracePeriodEndsAt?: string; workerTasksBlocked: boolean;
  };
  subscription: SubscriptionSnapshot | null;
  payment?: { configured: boolean; testMode: boolean; billingMode?: 'test' | 'live' };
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
  const [resumeOpen, setResumeOpen] = useState(false);
  const [cancelReductionOpen, setCancelReductionOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [checkoutError, setCheckoutError] = useState('');
  const request = useRef(0);
  const initialized = useRef(false);
  const initialSubscription = useRef<SubscriptionSnapshot | null | undefined>(undefined);
  const billingReturn = useRef(window.location.href);
  const [confirmingPayment, setConfirmingPayment] = useState(() => isBillingConfirmation(window.location.href));
  useEffect(() => { clearBillingReturn(window.history, window.location.href); }, []);
  const load = useCallback(async () => {
    const version = ++request.current;
    setLoading(true);
    setError('');
    try {
      const response = await apiGet<SubscriptionResponse>('/api/v1/saas/subscription');
      if (version !== request.current) return;
      setData(response);
      if (initialSubscription.current === undefined) initialSubscription.current = response.subscription;
      if (!initialized.current) {
        const defaults = flexConfigurationDefaults(response.usage.workerNodes, response.subscription, response.usage.plan === 'commercial');
        setSubscribedNodes(String(defaults.nodes));
        setInterval(defaults.interval);
        initialized.current = true;
      }
      return response;
    } catch (failure) {
      if (version === request.current) setError(failure instanceof Error ? failure.message : 'Could not load subscription.');
    } finally {
      if (version === request.current) setLoading(false);
    }
  }, []);
  useEffect(() => { void load(); return () => { request.current++; }; }, [load]);
  useEffect(() => refreshBillingReturn(billingReturn.current, async () => {
    const response = await load();
    if (response?.usage.plan === 'commercial' && response.subscription?.status === 'active') {
      if (new URL(billingReturn.current).searchParams.get('billing') === 'success' || JSON.stringify(response.subscription) !== JSON.stringify(initialSubscription.current)) {
        const defaults = flexConfigurationDefaults(response.usage.workerNodes, response.subscription, true);
        setSubscribedNodes(String(defaults.nodes));
        setInterval(defaults.interval);
        return true;
      }
    }
    return false;
  }, () => setConfirmingPayment(false)), [load]);
  useEffect(() => { setCheckoutError(''); }, [subscribedNodes, data?.usage.workerNodes, interval, selected]);

  if (data?.mode === 'offline') return <LicensePage {...context} />;
  const usage = data?.usage;
  const snapshot = data?.subscription;
  const paid = usage?.plan === 'commercial';
  const knownPlan = snapshot?.plan.id.startsWith('flex-') ? 'Flex' : snapshot?.plan.id.startsWith('business-') || snapshot?.plan.id === 'business' ? 'Business (legacy)' : snapshot?.plan.id.startsWith('enterprise') ? 'Enterprise' : null;
  const currentPlan = paid ? knownPlan || (usage?.source === 'license' ? 'License' : 'Previous paid plan') : 'Free';
  const editingFlex = currentPlan === 'Flex' && snapshot?.provider === 'stripe';
  const statusTone = paid && snapshot ? subscriptionStatusTone(snapshot.status, snapshot.cancelAtPeriodEnd) : 'neutral';
  const StatusIcon = statusTone === 'success' ? CheckCircle2 : statusTone === 'danger' ? AlertCircle : statusTone === 'warning' ? Clock3 : Info;
  const quantity = subscribedNodes.trim() === '' ? NaN : Number(subscribedNodes);
  const minimumNodes = Math.max(1, usage?.workerNodes ?? 0);
  const validNodes = Number.isInteger(quantity) && quantity >= minimumNodes && quantity <= 1000000;
  const factor = interval === 'year' ? 10 : 1;
  const flexPrice = validNodes ? quantity * 4900 * factor : null;
  const reducing = editingFlex && validNodes && quantity < (snapshot?.plan.maxClusters ?? 0);
  const pendingReduction = !!snapshot?.pendingQuantity && !!snapshot.pendingEffectiveAt;
  const adjustmentAction = flexAdjustmentAction(snapshot ?? null, quantity);
  const cancelBeforeAdjustment = editingFlex && adjustmentAction === 'cancel_reduction';
  const portal = async (action?: 'quantity' | 'cancel' | 'resume' | 'cancel_reduction') => {
    if (busy || !data?.canManage) return;
    setBusy(true);
    setCheckoutError('');
    try {
      const response = await apiPost<{ url: string; resumed?: boolean; reductionCanceled?: boolean }>('/api/v1/saas/subscription/portal', action ? { action, ...(action === 'quantity' ? { quantity } : {}) } : {});
      if (action === 'resume' && response.resumed) { setResumeOpen(false); await load(); return; }
      if (action === 'cancel_reduction' && response.reductionCanceled) { setCancelReductionOpen(false); await load(); setSelected(null); return; }
      const destination = new URL(response.url);
      if (destination.protocol !== 'https:' || destination.hostname !== 'billing.stripe.com') throw new Error('Invalid billing destination.');
      window.location.assign(destination.href);
    } catch (failure) { setCheckoutError(failure instanceof Error ? failure.message : 'Billing could not be opened.'); }
    finally { setBusy(false); }
  };
  const checkout = async () => {
    if (cancelBeforeAdjustment && data?.canManage && !busy) { setCancelReductionOpen(true); return; }
    if (selected !== 'flex' || !validNodes || !data?.canManage || busy) return;
    if (editingFlex) { await portal('quantity'); return; }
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
      <header><h4>Current subscription</h4><div className="hc-billing-choice">{snapshot?.provider === 'stripe' && <button className="hbdr-dr-action-secondary" disabled={busy || !data?.canManage} onClick={() => void portal()}>Manage billing</button>}<button className="hbdr-dr-action-secondary" disabled={loading} onClick={() => void load()}><RefreshCw size={14} />Refresh</button></div></header>
      {error && <div className="hc-billing-notice is-danger" role="alert"><AlertCircle size={16} aria-hidden="true" /><div><strong>Subscription could not be loaded</strong><p>{error} Refresh to retry.</p></div></div>}
      {confirmingPayment && <div className="hc-billing-notice is-info" role="status" aria-live="polite"><LoaderCircle size={16} className="animate-spin" aria-hidden="true" /><div><strong>Confirming your payment or subscription update</strong><p>Details refresh automatically. Please do not pay again.</p></div></div>}
      {loading && !data && <p role="status">Loading subscription…</p>}
      {usage && <>
        <div className="hc-member-overview">
          <div className="hc-member-identity"><span>Your plan</span><div><strong>{currentPlan}</strong><span className={`hc-billing-status is-${statusTone}`}><StatusIcon size={12} aria-hidden="true" />{statusTone === 'danger' && snapshot ? subscriptionStatusLabel(snapshot.status) : paid && snapshot?.cancelAtPeriodEnd ? 'Downgrade scheduled' : paid && snapshot ? subscriptionStatusLabel(snapshot.status) : paid ? 'Licensed' : 'Free account'}</span></div><small>{paid ? 'Paid membership' : 'Free forever · No credit card required'}</small></div>
          <div className={usage.workerNodesOverLimit ? `hc-usage-health is-${usage.workerTasksBlocked ? 'danger' : 'warning'}` : ''}><span>Worker node usage</span><strong>{usage.workerNodes} <small>/ {usage.unlimited ? 'Unlimited' : usage.maxWorkerNodes} nodes</small></strong>{!usage.unlimited && <progress aria-label="Worker node usage" value={Math.min(usage.workerNodes, usage.maxWorkerNodes)} max={Math.max(1, usage.maxWorkerNodes)} />}<small>{usage.workerNodesOverLimit ? 'Over quota · Review your capacity' : usage.unlimited ? 'Unlimited capacity included' : `${Math.max(0, usage.maxWorkerNodes - usage.workerNodes)} nodes available`}</small></div>
          <div><span>Current subscription price</span><strong>{paid && snapshot ? <>{money(snapshot.plan.amountMinor)} <small>/ {snapshot.plan.interval}</small></> : paid ? 'License-based' : '$0'}</strong><small>{paid && usage.validUntil ? `${snapshot?.cancelAtPeriodEnd ? 'Paid access ends' : 'Paid through'} ${formatLocalDateTime(usage.validUntil)}` : paid ? 'License-managed access' : 'Free plan · No expiry'}</small></div>
        </div>
        {paid && (!knownPlan || knownPlan === 'Business (legacy)') && <p className="hc-access-note">Your existing subscription and contracted benefits are preserved. No automatic migration or repricing applies.</p>}
        {paid && snapshot?.cancelAtPeriodEnd && <div className="hc-billing-notice is-warning" role="status"><Clock3 size={16} aria-hidden="true" /><div><strong>Downgrade to Free scheduled · Auto-renewal off</strong><p>Paid access ends{usage.validUntil ? ` on ${formatLocalDateTime(usage.validUntil)}` : ' at the end of your paid period'}. Your account then moves to Free (up to 5 nodes, no expiry). No further renewal charges; existing recovery points are retained.</p></div></div>}
        {!paid && snapshot?.paidUntil && Date.parse(snapshot.paidUntil) <= Date.now() && <div className="hc-billing-notice is-neutral" role="status"><Info size={16} aria-hidden="true" /><div><strong>Previous paid membership has ended</strong><p>Paid access ended on {formatLocalDateTime(snapshot.paidUntil)}. Your account remains active on Free (up to 5 nodes, no expiry). Existing recovery points are retained; subscribe to Flex for more capacity.</p></div></div>}
        {paid && pendingReduction && snapshot && <div className="hc-billing-notice is-warning" role="status"><Clock3 size={16} aria-hidden="true" /><div><strong>Node reduction scheduled · {snapshot.plan.maxClusters} → {snapshot.pendingQuantity} nodes</strong><p>Effective {formatLocalDateTime(snapshot.pendingEffectiveAt!)}. Next renewal: {money(snapshot.pendingQuantity! * 4900 * (snapshot.plan.interval === 'year' ? 10 : 1))} / {snapshot.plan.interval}. Current capacity stays unchanged; no current-period refund.</p><p>To change the scheduled quantity or switch plans, cancel this change first.</p></div><button className="hbdr-dr-action-secondary" disabled={busy || !data.canManage} onClick={() => setCancelReductionOpen(true)}>Cancel scheduled change</button></div>}
        {paid && snapshot && ['past_due', 'unpaid', 'incomplete', 'incomplete_expired'].includes(snapshot.status) && <div className={`hc-billing-notice is-${statusTone}`} role="alert"><AlertCircle size={16} aria-hidden="true" /><div><strong>Payment needs attention</strong><p>Review your invoice and payment method in Manage billing. Access is based on verified paid capacity.</p></div></div>}
        {usage.workerNodesOverLimit && <div className={`hc-billing-notice hc-quota-warning is-${usage.workerTasksBlocked ? 'danger' : 'warning'}`} role="alert"><AlertTriangle size={16} aria-hidden="true" />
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
          {editingFlex && <small className="hc-subscription-muted">{(usage?.workerNodes ?? 0) > 5 ? 'Reduce usage to 5 nodes before downgrading.' : 'Downgrade takes effect after your paid period ends.'}</small>}
          <footer><button className="hbdr-dr-action-secondary" disabled={busy || !data?.canManage || !editingFlex || (usage?.workerNodes ?? 0) > 5 || !!snapshot?.cancelAtPeriodEnd || pendingReduction} title={paid ? 'Free supports up to 5 nodes. Cancellation takes effect at the end of the paid period.' : undefined} onClick={event => { event.stopPropagation(); void portal('cancel'); }}>{currentPlan === 'Free' ? 'Current plan' : snapshot?.cancelAtPeriodEnd ? 'Downgrade scheduled' : 'Downgrade to Free'}</button></footer>
        </article>
        <article onClick={() => { if (!busy && !snapshot?.cancelAtPeriodEnd) { if (editingFlex && pendingReduction) { if (data.canManage) { setCheckoutError(''); setCancelReductionOpen(true); } } else setSelected('flex'); } }} className={`hc-subscription-plan${currentPlan === 'Flex' ? ' is-current' : ''}${selected === 'flex' ? ' is-selected' : ''}`}>
          <div className="hc-subscription-plan-heading"><h5>Flex</h5>{currentPlan === 'Flex' && <span className="hc-subscription-label">Current plan</span>}</div>
          <p>Flexible node-based pricing</p><p className="hc-subscription-price">$49 <small>/ node / month</small></p>
          <ul><li><Check size={14} />All subscribed nodes are charged</li><li><Check size={14} />Reserve capacity for expansion</li><li><Check size={14} />30-day over-quota grace period</li></ul>
          {editingFlex && snapshot?.cancelAtPeriodEnd && <small className="hc-subscription-muted">Keep your current nodes and billing cycle. No immediate charge.</small>}
          <footer><button className="hbdr-dr-action-primary" disabled={busy || !data.canManage} aria-pressed={selected === 'flex'} onClick={event => { event.stopPropagation(); if (editingFlex && snapshot?.cancelAtPeriodEnd) { setCheckoutError(''); setResumeOpen(true); } else if (editingFlex && pendingReduction) { setCheckoutError(''); setCancelReductionOpen(true); } else setSelected('flex'); }}>{busy ? 'Opening…' : editingFlex && snapshot?.cancelAtPeriodEnd ? 'Resume auto-renewal' : editingFlex && pendingReduction ? 'Cancel node reduction' : editingFlex ? 'Adjust nodes' : 'Subscribe to Flex'}</button></footer>
        </article>
        <article onClick={() => { if (!busy) { setSelected(null); setContactOpen(true); } }} className={`hc-subscription-plan${currentPlan === 'Enterprise' ? ' is-current' : ''}`}>
          <div className="hc-subscription-plan-heading"><h5>Enterprise</h5>{currentPlan === 'Enterprise' && <span className="hc-subscription-label">Current plan</span>}</div>
          <p>Tailored to your organization</p><p className="hc-subscription-price">Custom Pricing</p>
          <ul><li><Check size={14} />Contract-based node capacity</li><li><Check size={14} />Customized pricing and service terms</li><li><Check size={14} />Talk to sales about your requirements</li></ul>
          <footer><button className="hbdr-dr-action-secondary" disabled={busy} onClick={() => { setSelected(null); setContactOpen(true); }}>Contact Sales</button></footer>
        </article>
      </div>
      {selected && !(editingFlex && pendingReduction) ? <>
        <div className="hc-flex-cycle"><strong>{editingFlex ? 'Adjust subscribed nodes' : 'Configure Flex'}</strong>{editingFlex ? <span className="hc-billing-period">{interval === 'year' ? 'Annual billing' : 'Monthly billing'}</span> : <div className="hc-billing-choice" aria-label="Flex billing cycle"><button aria-pressed={interval === 'month'} className={interval === 'month' ? 'is-active' : ''} disabled={busy} onClick={() => setInterval('month')}>Monthly</button><button aria-pressed={interval === 'year'} className={interval === 'year' ? 'is-active' : ''} disabled={busy} onClick={() => setInterval('year')}>Annual <small>Pay for 10 months · Save 16.7%</small></button></div>}</div>
        <div className={editingFlex ? 'hc-node-adjustment' : undefined}>
        <div className="hc-plan-config-bar">
          {editingFlex ? <>
            <label className="hc-adjust-input" htmlFor="hc-subscribed-nodes"><span>New node capacity</span><input id="hc-subscribed-nodes" type="number" min={minimumNodes} max="1000000" step="1" value={subscribedNodes} disabled={busy} onChange={event => setSubscribedNodes(event.target.value)} aria-describedby="hc-config-help" /><small>Currently subscribed: {snapshot?.plan.maxClusters} nodes</small></label>
            <div className="hc-adjust-change" aria-live="polite"><span>Capacity change</span><strong>{validNodes && quantity !== snapshot?.plan.maxClusters ? <>{snapshot?.plan.maxClusters} → {quantity} nodes</> : 'No change'}</strong><small>{reducing ? 'Effective at next renewal' : `Current usage: ${usage?.workerNodes ?? 0} nodes`}</small></div>
          </> : <><div className="hc-config-plan"><strong>Flex</strong><span>{money(4900 * factor)} / node / {interval}</span></div>
          <div className="hc-config-nodes"><div><span>Current usage</span><strong>{usage?.workerNodes ?? 0} nodes</strong></div><label htmlFor="hc-subscribed-nodes"><span>Subscribed nodes</span><input id="hc-subscribed-nodes" type="number" min={minimumNodes} max="1000000" step="1" value={subscribedNodes} disabled={busy} onChange={event => setSubscribedNodes(event.target.value)} aria-describedby="hc-config-help" /></label></div>
          </>}
          <div className="hc-config-price" aria-live="polite"><span>{reducing ? 'Next renewal price' : editingFlex ? 'New subscription price' : `${validNodes ? quantity : '—'} nodes total`}</span><strong>{flexPrice === null ? '—' : money(flexPrice)}<small> / {interval}</small></strong>{editingFlex && <small>Current: {money(snapshot?.plan.amountMinor ?? 0)} / {interval}</small>}</div>
          <button className="hbdr-dr-action-primary" disabled={!data.canManage || busy || (!cancelBeforeAdjustment && (!validNodes || (editingFlex && adjustmentAction === 'unchanged'))) || !!snapshot?.cancelAtPeriodEnd} onClick={() => void checkout()}>{busy ? 'Opening…' : cancelBeforeAdjustment ? 'Continue adjustment' : editingFlex ? 'Continue to Stripe' : 'Subscribe to Flex'}<ArrowRight size={14} aria-hidden="true" /></button>
        </div>
        {editingFlex && <div className="hc-adjust-explanation"><Info size={14} aria-hidden="true" /><span>{cancelBeforeAdjustment ? 'Cancel the previous scheduled adjustment first. Your current capacity and billing period stay unchanged.' : reducing ? `Reduction starts ${formatLocalDateTime(snapshot!.periodEnd)}. No payment or refund now; current capacity stays unchanged until renewal. Confirm the scheduled change in Stripe.` : 'Added nodes activate after prorated payment. Fewer nodes take effect at next renewal, with no current-period refund. Your existing subscription is updated.'}</span></div>}
        </div>
        <p id="hc-config-help" className="hc-subscription-footnote">{editingFlex ? 'Capacity cannot be lower than current usage. To move to Free, choose Downgrade to Free.' : 'Allow extra nodes for future expansion. All subscribed nodes are billed; the 5-node free allowance is not deducted.'}</p>
        {selected === 'flex' && !validNodes && <p className="hc-subscription-footnote">Enter a whole number between {minimumNodes} and 1,000,000. Capacity cannot be lower than current usage.</p>}
      </> : <p className="hc-subscription-footnote">Choose a plan to configure your subscription. Your current plan remains {currentPlan}.</p>}
      {checkoutError && <div className="hc-billing-notice is-danger" role="alert"><AlertCircle size={16} aria-hidden="true" /><div><strong>Billing action could not be completed</strong><p>{checkoutError}</p></div></div>}
      {selected && !editingFlex && <p className="hc-subscription-footnote">{data?.payment?.testMode ? 'Continue to Stripe sandbox. No real payment is taken.' : 'Continue to Stripe to confirm payment.'} Your plan changes only after payment is verified.</p>}
      {!data.canManage && <p className="hc-access-note">Only organization administrators can manage subscriptions.</p>}
      <details className="hc-subscription-rules"><summary>Node billing and over-quota rules</summary><div><section><h5>Free versus Flex</h5><p>Free includes up to 5 nodes. Flex charges every subscribed node; the first 5 are not deducted. Annual subscriptions cost 10 monthly payments for a full year. Enterprise capacity, pricing and service terms are agreed by contract.</p></section><section><h5>30-day grace period</h5><p>Tasks continue normally while over quota for 30 days. Afterward, new Sync, Drill and recovery tasks are restricted. Existing recovery points and running tasks are unaffected. Cluster registration remains available.</p></section></div></details>
    </div>}
    <ConfirmDialog open={resumeOpen} title="Resume auto-renewal?" description="Your existing Flex subscription will renew automatically." confirmLabel="Confirm resume" cancelLabel="Not now" busy={busy} onClose={() => { if (!busy) setResumeOpen(false); }} onConfirm={() => { if (editingFlex && snapshot?.cancelAtPeriodEnd && data?.canManage) void portal('resume'); }}>
      {snapshot && <div className="space-y-2 text-xs">
        <p><strong>Flex</strong> · {snapshot.plan.maxClusters} worker nodes</p>
        <p>Next renewal: {formatLocalDateTime(snapshot.periodEnd)}</p>
        <p>Recurring price: <strong>{money(snapshot.plan.amountMinor)} / {snapshot.plan.interval}</strong></p>
        <p>No immediate charge. Your node capacity and billing cycle stay unchanged.</p>
        {checkoutError && <p className="ee-settings-error" role="alert">{checkoutError}</p>}
      </div>}
    </ConfirmDialog>
    <ConfirmDialog open={cancelReductionOpen} title="Cancel node reduction?" description={`Cancel the scheduled reduction from ${snapshot?.plan.maxClusters ?? 0} to ${snapshot?.pendingQuantity ?? 0} nodes at next renewal.`} confirmLabel="Cancel node reduction" cancelLabel="Keep reduction" busy={busy} onClose={() => { if (!busy) setCancelReductionOpen(false); }} onConfirm={() => void portal('cancel_reduction')}>
      <p className="text-xs">Keep your current {snapshot?.plan.maxClusters} nodes and renewal price of {snapshot ? money(snapshot.plan.amountMinor) : '—'} / {snapshot?.plan.interval}. No immediate charge.</p>
      {checkoutError && <p className="ee-settings-error" role="alert">{checkoutError}</p>}
    </ConfirmDialog>
    {contactOpen && <EnterpriseContact email={context.currentUser.email || ''} nodes={Math.max(1, usage?.workerNodes || 0)} canManage={!!data?.canManage} onClose={() => setContactOpen(false)} />}
  </section>;
}
