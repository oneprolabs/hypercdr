import { useEffect, useState } from 'react';

let consoleStyles: Promise<void> | undefined;

function loadConsoleStyles() {
  return consoleStyles ??= Promise.all(
    Array.from(document.querySelectorAll<HTMLLinkElement>('link[data-hcdr-console-styles]'), login => new Promise<void>((resolve, reject) => {
      const full = document.createElement('link');
      full.rel = 'stylesheet';
      full.href = login.dataset.hcdrConsoleStyles!;
      full.crossOrigin = login.crossOrigin;
      full.onload = () => {
        login.disabled = true;
        resolve();
      };
      full.onerror = () => reject(new Error('Console styles failed to load'));
      login.after(full);
    })),
  ).then(() => undefined);
}

export function useConsoleStyles(enabled: boolean) {
  const [status, setStatus] = useState<'loading' | 'ready' | 'failed'>(() =>
    document.querySelector('link[data-hcdr-console-styles]') ? 'loading' : 'ready',
  );
  useEffect(() => {
    if (!enabled || status !== 'loading') return;
    let cancelled = false;
    void loadConsoleStyles().then(
      () => { if (!cancelled) setStatus('ready'); },
      () => { if (!cancelled) setStatus('failed'); },
    );
    return () => { cancelled = true; };
  }, [enabled, status]);
  return status;
}
