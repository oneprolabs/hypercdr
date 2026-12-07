export function releaseManifestReady(manifest: Record<string, unknown> | undefined): boolean {
  return Boolean(manifest && Object.keys(manifest).length);
}

export function releaseManifestMessage(loading: boolean, error: string, version?: string): string {
  if (loading) return 'Loading release component information…';
  if (error) return `Release component information could not be loaded. ${error}`;
  return version ? `The component manifest for ${version} is unavailable. Retry loading the release catalog.` : 'No release component information is available. Retry loading the release catalog.';
}

export function upgradeFailureMessage(error: unknown): string {
  const failure = error as { message?: string; requestId?: string; details?: { component?: string } } | null;
  const parts = [failure?.details?.component ? `Component: ${failure.details.component}.` : '', failure?.message || 'Platform upgrade could not start.', failure?.requestId ? `Request ID: ${failure.requestId}` : ''];
  return parts.filter(Boolean).join(' ');
}
