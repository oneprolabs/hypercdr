import { requestSessionToken, assertRequestSession } from '../auth/session.ts';
import { AUTH_EXPIRED_EVENT, readStoredAuthSession } from '../auth/session.ts';

export class ApiRequestError extends Error {
  readonly status: number;
  readonly code: string;
  readonly requestId: string;
  readonly details: Record<string, unknown>;

  constructor(message: string, response: Response, details: Record<string, unknown> = {}) {
    super(message);
    this.name = 'ApiRequestError';
    this.status = response.status;
    this.code = String(details.error || 'request_failed');
    this.requestId = response.headers.get('x-request-id') || String(details.requestId || '');
    this.details = details;
  }
}

async function readApiError(response: Response): Promise<Error> {
  try {
    const body = await response.json() as Record<string, unknown>;
    const message = body?.message || body?.error || `${response.status} ${response.statusText}`;
    return new ApiRequestError(String(message), response, body);
  } catch {
    return new ApiRequestError(`${response.status} ${response.statusText}`, response);
  }
}

export async function ensureApiResponse(response: Response, path: string, requestToken = ''): Promise<Response> {
  assertRequestSession(requestToken);
  if (response.ok) return response;
  const publicAuthRequest = path === '/api/v1/auth/login' || path === '/api/v1/auth/captcha' || path === '/api/v1/auth/forgot-password' || path === '/api/v1/auth/reset-password';
  const currentToken = readStoredAuthSession()?.session.token || '';
  if (response.status === 401 && !publicAuthRequest && requestToken !== '' && requestToken === currentToken) {
    window.dispatchEvent(new Event(AUTH_EXPIRED_EVENT));
  }
  throw await readApiError(response);
}

export function apiHeaders(json = false, token = requestSessionToken()): Record<string, string> {
  const headers: Record<string, string> = {};
  if (json) headers['Content-Type'] = 'application/json';
  if (token) headers.Authorization = `Bearer ${token}`;
  return headers;
}

const getRequests = new Map<string, Promise<unknown>>();

export async function apiGet<T>(path: string, signal?: AbortSignal): Promise<T> {
  const token = requestSessionToken();
  const key = `${token}\n${path}`;
  const existing = signal ? undefined : getRequests.get(key);
  if (existing) return existing as Promise<T>;
  const request = (async () => {
    const response = await ensureApiResponse(await fetch(path, { cache: 'no-store', headers: apiHeaders(false, token), signal }), path, token);
    return response.json() as Promise<T>;
  })().finally(() => { if (!signal) getRequests.delete(key); });
  if (!signal) getRequests.set(key, request);
  return request;
}

export async function apiPost<T>(path: string, body: unknown): Promise<T> {
  const token = requestSessionToken();
  const response = await ensureApiResponse(await fetch(path, {
    method: 'POST',
    headers: apiHeaders(true, token),
    body: JSON.stringify(body),
  }), path, token);
  return response.json() as Promise<T>;
}

export async function apiPut<T>(path: string, body: unknown): Promise<T> {
  const token = requestSessionToken();
  const response = await ensureApiResponse(await fetch(path, { method: 'PUT', headers: apiHeaders(true, token), body: JSON.stringify(body) }), path, token);
  return response.json() as Promise<T>;
}

export async function apiPatch<T>(path: string, body: unknown): Promise<T> {
  const token = requestSessionToken();
  const response = await ensureApiResponse(await fetch(path, {
    method: 'PATCH',
    headers: apiHeaders(true, token),
    body: JSON.stringify(body),
  }), path, token);
  return response.json() as Promise<T>;
}

export async function apiDelete<T>(path: string): Promise<T> {
  const token = requestSessionToken();
  const response = await ensureApiResponse(await fetch(path, { method: 'DELETE', headers: apiHeaders(false, token) }), path, token);
  if (response.status === 204 || response.headers.get('content-length') === '0') return undefined as T;
  return response.json() as Promise<T>;
}

// Multipart requests and binary downloads share session expiry/error handling
// with JSON requests. Let the browser set the multipart boundary.
export async function apiUpload<T>(path: string, body: FormData): Promise<T> {
  const token = requestSessionToken();
  const response = await ensureApiResponse(await fetch(path, { method: 'POST', headers: apiHeaders(false, token), body }), path, token);
  return response.json() as Promise<T>;
}

export async function apiDownload(path: string): Promise<Blob> {
  const token = requestSessionToken();
  const response = await ensureApiResponse(await fetch(path, { headers: apiHeaders(false, token) }), path, token);
  return response.blob();
}
