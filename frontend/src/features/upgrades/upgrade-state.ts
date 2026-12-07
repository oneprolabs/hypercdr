export function releaseManifestReady(manifest: Record<string, unknown> | undefined): boolean {
  return Boolean(manifest && Object.keys(manifest).length);
}

export function upgradeStageMessage(step: string): string {
  return ({
    queued: 'Waiting to start',
    preparing: 'Preparing upgrade',
    downloading_images: 'Downloading platform images',
    starting_services: 'Starting and checking the new services',
    switching_traffic: 'Switching traffic to the new version',
    verifying_services: 'Verifying the new version after traffic switching',
    updating_executor: 'Updating the cluster registration executor',
    draining_old_services: 'New version is serving traffic; waiting for old connections to close',
    completed: 'Upgrade completed',
  } as Record<string, string>)[step] || step;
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
