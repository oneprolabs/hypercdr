import { useEffect, useState } from 'react';
import { apiGet } from '../api/client';
import type { SnapshotNamespaceCheck } from '../features/recovery/data-protection-model';

export function useSnapshotStorageInventory(clusterId: string | undefined, namespaces: string[], enabled: boolean, revision = 0) {
  const key = JSON.stringify([clusterId, [...new Set(namespaces)].sort(), revision]);
  const [result, setResult] = useState<{ key: string; checks: SnapshotNamespaceCheck[] }>();
  useEffect(() => {
    if (!enabled || !clusterId) {
      setResult(undefined);
      return;
    }
    const controller = new AbortController();
    const [, names] = JSON.parse(key) as [string, string[]];
    const load = async () => {
      const checks = await Promise.all(names.map(async namespace => {
        try {
          const { volumes } = await apiGet<Pick<SnapshotNamespaceCheck, 'volumes'>>(
            `/api/v1/clusters/${encodeURIComponent(clusterId)}/storage-validation?snapshotNamespace=${encodeURIComponent(namespace)}`,
            controller.signal,
          );
          return { namespace, status: 'configured', volumes };
        } catch (error) {
          return { namespace, status: 'error', volumes: [], error: error instanceof Error ? error.message : 'Unable to read source storage.' };
        }
      }));
      if (!controller.signal.aborted) setResult({ key, checks });
    };
    void load();
    return () => controller.abort();
  }, [key, clusterId, enabled]);
  return enabled && result?.key === key ? result.checks : undefined;
}
