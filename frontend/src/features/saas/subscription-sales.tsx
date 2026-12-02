import { useState } from 'react';
import { apiPost } from '../../api/client';
import { ModalFrame } from '../../components/modal-frame';

export function EnterpriseContact({ email, nodes, canManage, onClose }: { email: string; nodes: number; canManage: boolean; onClose: () => void }) {
  const [contactEmail, setContactEmail] = useState(email);
  const [company, setCompany] = useState('');
  const [quantity, setQuantity] = useState(String(nodes));
  const [requirements, setRequirements] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [reference, setReference] = useState('');
  return <ModalFrame title="Contact Sales" subtitle="Enterprise · Custom pricing" onClose={onClose} maxWidthClass="hc-sales-request">
    {reference ? <div role="status"><h4>Request recorded</h4><p>Your Enterprise pricing request has been saved. Your subscription is unchanged and no payment was taken.</p><p className="hc-subscription-footnote">Reference: {reference}</p><button type="button" className="hbdr-dr-action-secondary" onClick={onClose}>Close</button></div> : <form onSubmit={event => {
      event.preventDefault();
      if (busy || !canManage) return;
      setBusy(true); setError('');
      void apiPost<{ id: string }>('/api/v1/saas/subscription/sales-request', { email: contactEmail, company, nodes: Number(quantity), requirements }).then(result => setReference(result.id)).catch(cause => setError(cause instanceof Error ? cause.message : 'Unable to save your request. Please retry.')).finally(() => setBusy(false));
    }}>
      <p>Tell us about your environment. Node capacity, price and service terms will be agreed separately.</p>
      <label>Work email<input type="email" required maxLength={254} value={contactEmail} disabled={busy} onChange={event => setContactEmail(event.target.value)} /></label>
      <label>Company<input required maxLength={200} value={company} disabled={busy} onChange={event => setCompany(event.target.value)} /></label>
      <label>Estimated worker nodes<input type="number" required min={1} max={1000000} step={1} value={quantity} disabled={busy} onChange={event => setQuantity(event.target.value)} /></label>
      <label>Requirements <small>Optional</small><textarea maxLength={2000} rows={3} value={requirements} disabled={busy} onChange={event => setRequirements(event.target.value)} /></label>
      {error && <p className="ee-settings-error" role="alert">{error}</p>}
      {!canManage && <p>Only organization administrators can submit a pricing request.</p>}
      <footer><button type="button" className="hbdr-dr-action-secondary" onClick={onClose}>Cancel</button><button type="submit" className="hbdr-dr-action-primary" disabled={busy || !canManage}>{busy ? 'Saving…' : 'Request pricing'}</button></footer>
    </form>}
  </ModalFrame>;
}
