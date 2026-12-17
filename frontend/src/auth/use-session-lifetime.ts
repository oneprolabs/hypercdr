import { useEffect, useRef, useState } from 'react';
import { ApiRequestError, apiPost } from '../api/client';
import type { AuthSession } from './types';

const renewalInterval = 30_000;
const warningWindow = 5 * 60_000;

export function useSessionLifetime(
  session: AuthSession | null,
  onRenewed: (token: string, expiresAt: string) => void,
  onExpired: (token: string) => void,
) {
  const token = session?.session.token;
  const mayRenew = session?.user.mustChangePassword === false;
  const expiresAt = session?.session.expiresAt;
  const [warningFor, setWarningFor] = useState<string>();
  const lastAttempt = useRef<{ token: string; time: number }>({ token: '', time: 0 });
  useEffect(() => {
    if (!token || !expiresAt) return;
    const expiry = Date.parse(expiresAt);
    const update = () => {
      if (Date.now() >= expiry) onExpired(token);
      else if (Date.now() >= expiry - warningWindow) setWarningFor(expiresAt);
    };
    update();
    const warningTimer = window.setTimeout(update, Math.max(0, expiry - warningWindow - Date.now()));
    const expiryTimer = window.setTimeout(update, Math.max(0, expiry - Date.now()));
    document.addEventListener('visibilitychange', update);
    return () => {
      window.clearTimeout(warningTimer);
      window.clearTimeout(expiryTimer);
      document.removeEventListener('visibilitychange', update);
    };
  }, [token, expiresAt, onExpired]);

  useEffect(() => {
    if (!token || !mayRenew) return;
    let stopped = false;
    let inFlight = false;
    let unsupported = false;
    const renew = (event: Event) => {
      if (!event.isTrusted || document.visibilityState !== 'visible' || inFlight || unsupported) return;
      const now = Date.now();
      if (lastAttempt.current.token === token && now - lastAttempt.current.time < renewalInterval) return;
      lastAttempt.current = { token, time: now };
      inFlight = true;
      void apiPost<{ expiresAt: string }>('/api/v1/auth/session/renew', {}).then(result => {
        if (!stopped) onRenewed(token, result.expiresAt);
      }).catch(error => {
        if (error instanceof ApiRequestError && [404, 405, 501].includes(error.status)) unsupported = true;
      }).finally(() => {
        inFlight = false;
      });
    };
    const events = ['pointerdown', 'keydown', 'wheel'];
    events.forEach(event => window.addEventListener(event, renew, { capture: true, passive: true }));
    return () => {
      stopped = true;
      events.forEach(event => window.removeEventListener(event, renew, true));
    };
  }, [token, mayRenew, onRenewed]);
  return !!session && !!expiresAt && expiresAt === warningFor;
}
