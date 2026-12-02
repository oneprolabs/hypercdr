import { useEffect, useRef, type ReactNode } from 'react';
import { X } from 'lucide-react';

/** Shared presentation for create flows opened from management pages or the DR wizard. */
export function ResourceCreateDrawer({ title, kind, onClose, children, actions, className = '' }: {
  title: string;
  kind: 'policy' | 'storage' | 'cluster';
  onClose: () => void;
  children: ReactNode;
  actions: ReactNode;
  className?: string;
}) {
  const panelRef = useRef<HTMLElement>(null);
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  useEffect(() => {
    if (!className.includes('is-scoped')) return;
    const previous = document.activeElement as HTMLElement | null;
    const panel = panelRef.current;
    const items = () => Array.from(panel?.querySelectorAll<HTMLElement>('button:not(:disabled),input:not(:disabled),a[href],[tabindex="0"]') || []).filter(element => element.getClientRects().length);
    (items()[0] || panel)?.focus();
    const keydown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') { event.preventDefault(); event.stopImmediatePropagation(); closeRef.current(); }
      if (event.key !== 'Tab') return;
      const controls = items();
      if (!controls.length) { event.preventDefault(); panel?.focus(); }
      else if (event.shiftKey && document.activeElement === controls[0]) { event.preventDefault(); controls[controls.length - 1].focus(); }
      else if (!event.shiftKey && document.activeElement === controls[controls.length - 1]) { event.preventDefault(); controls[0].focus(); }
    };
    document.addEventListener('keydown', keydown, true);
    return () => { document.removeEventListener('keydown', keydown, true); previous?.focus(); };
  }, [className]);
  return <div className="hbdr-resource-create-layer">
    <div className="hbdr-filter-drawer-backdrop" onClick={onClose} />
    <aside ref={panelRef} tabIndex={-1} className={`hbdr-filter-drawer hbdr-resource-create-drawer hbdr-resource-create-${kind} ${kind === 'policy' ? 'hbdr-policy-drawer' : ''} ${className}`} role="dialog" aria-modal="true" aria-label={title}>
      <div className="hbdr-filter-drawer-head"><strong>{title}</strong><button type="button" onClick={onClose} aria-label={`Close ${title}`}><X size={18} /></button></div>
      <div className="hbdr-filter-drawer-body hbdr-resource-create-body">{children}</div>
      <div className="hbdr-filter-drawer-actions hbdr-resource-create-actions">{actions}</div>
    </aside>
  </div>;
}
