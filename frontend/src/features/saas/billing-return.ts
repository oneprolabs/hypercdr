export function isBillingConfirmation(href: string): boolean {
  return ['success', 'return'].includes(new URL(href).searchParams.get('billing') || '');
}

export function clearBillingReturn(history: History, href: string): void {
  const url = new URL(href);
  if (!['success', 'canceled', 'return'].includes(url.searchParams.get('billing') || '')) return;
  url.searchParams.delete('billing');
  url.searchParams.delete('session_id');
  history.replaceState(history.state, '', url.href);
}

export function refreshBillingReturn(href: string, refresh: () => Promise<boolean>, complete: () => void, timers = { setTimeout: window.setTimeout.bind(window), clearTimeout: window.clearTimeout.bind(window) }): () => void {
  if (!isBillingConfirmation(href)) return () => {};
  let active = true;
  let attempts = 0;
  let timer: number;
  const run = async () => {
    let confirmed = false;
    try { confirmed = await refresh(); } catch { confirmed = false; }
    if (!active) return;
    attempts++;
    if (confirmed || attempts >= 30) { complete(); return; }
    timer = timers.setTimeout(() => { void run(); }, 1000);
  };
  timer = timers.setTimeout(() => { void run(); }, 0);
  return () => { active = false; timers.clearTimeout(timer); };
}
