import { useState, type FormEvent } from 'react';
import { CheckCircle2, Mail, Send } from 'lucide-react';
import { apiPost } from '../../api/client';
import { HyperCDRMark } from '../../components/hypercdr-mark';
import './contact-us-page.css';

type ContactForm = { inquiryType: string; name: string; company: string; email: string; phone: string; country: string; message: string };
const initialForm: ContactForm = { inquiryType: 'Enterprise plan', name: '', company: '', email: '', phone: '', country: '', message: '' };

export default function ContactUsPage() {
  const [form, setForm] = useState<ContactForm>(initialForm);
  const [busy, setBusy] = useState(false);
  const [submitted, setSubmitted] = useState(false);
  const [error, setError] = useState('');
  const update = (field: keyof ContactForm, value: string) => setForm(previous => ({ ...previous, [field]: value }));
  async function submit(event: FormEvent) {
    event.preventDefault();
    if (busy) return;
    setBusy(true); setError('');
    try {
      await apiPost('/api/v1/saas/contact', form);
      setSubmitted(true);
      setForm(initialForm);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Your request could not be saved. Please try again.');
    } finally { setBusy(false); }
  }
  return <main className="hc-public-contact">
    <header className="hc-public-contact-header"><a href="/" aria-label="Back to HyperCDR home"><HyperCDRMark className="hc-public-contact-logo" /><span>Hyper<strong>CDR</strong></span></a><a href="/login">Sign in</a></header>
    <div className="hc-public-contact-layout">
      <section className="hc-public-contact-intro"><p className="hc-public-contact-kicker">HyperCDR · Contact us</p><h1>Get in touch with us</h1><p>Whether you are evaluating HyperCDR, planning an Enterprise deployment, or need help with your recovery strategy, tell us how we can assist you.</p><div className="hc-public-contact-note"><Mail size={18} /><span>We will review your request and follow up with the right team.</span></div></section>
      <section className="hc-public-contact-card" aria-labelledby="contact-form-title">
        {submitted ? <div className="hc-public-contact-success" role="status"><CheckCircle2 size={34} /><h2 id="contact-form-title">Request received</h2><p>Thank you for contacting us. Your request has been recorded and our team will follow up.</p><button type="button" onClick={() => setSubmitted(false)}>Send another request</button></div> : <form onSubmit={submit}><div className="hc-public-contact-form-title"><div><h2 id="contact-form-title">Tell us how we can help</h2><p>All fields marked with * are required.</p></div></div><label>Inquiry type *<select value={form.inquiryType} onChange={event => update('inquiryType', event.target.value)}><option>Enterprise plan</option><option>Private deployment</option><option>Product question</option><option>Technical support</option><option>Other</option></select></label><div className="hc-public-contact-grid"><label>Name *<input required maxLength={120} value={form.name} onChange={event => update('name', event.target.value)} /></label><label>Company *<input required maxLength={200} value={form.company} onChange={event => update('company', event.target.value)} /></label><label>Work email *<input required type="email" maxLength={254} value={form.email} onChange={event => update('email', event.target.value)} /></label><label>Phone<input maxLength={80} value={form.phone} onChange={event => update('phone', event.target.value)} /></label><label>Country / region<input maxLength={100} value={form.country} onChange={event => update('country', event.target.value)} /></label></div><label>Message<textarea maxLength={4000} rows={5} value={form.message} onChange={event => update('message', event.target.value)} placeholder="Tell us about your environment or requirements" /></label>{error && <p className="hc-public-contact-error" role="alert">{error}</p>}<button className="hc-public-contact-submit" disabled={busy}><Send size={16} />{busy ? 'Saving…' : 'Submit request'}</button></form>}
      </section>
    </div>
  </main>;
}
