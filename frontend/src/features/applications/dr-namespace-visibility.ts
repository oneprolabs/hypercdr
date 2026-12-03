import type { AppItem, Cluster } from '../clusters/types';

export function isDRInternalNamespace(
  app: Pick<AppItem, 'namespace' | 'name' | 'clusterId'>,
  clusters: ReadonlyArray<Pick<Cluster, 'id' | 'clusterType'>>,
  currentCluster?: Pick<Cluster, 'id' | 'clusterType'> | null,
): boolean {
  const namespace = app.namespace || app.name;
  if (namespace === 'hypercdr-agent') return true;
  const cluster = clusters.find(item => item.id === (app.clusterId || currentCluster?.id)) || currentCluster;
  return namespace === 'openshift-adp' && cluster?.clusterType === 'openshift';
}
