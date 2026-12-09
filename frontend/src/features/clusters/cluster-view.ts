export type ClusterView = 'cards' | 'list';
export const clusterViewKey = 'hypercdr.clusters.view';

export function readClusterView(storage: Pick<Storage, 'getItem'>): ClusterView {
  try { return storage.getItem(clusterViewKey) === 'list' ? 'list' : 'cards'; }
  catch { return 'cards'; }
}

export function saveClusterView(storage: Pick<Storage, 'setItem'>, view: ClusterView): void {
  try { storage.setItem(clusterViewKey, view); } catch { return; }
}

export function filterClusters<ClusterRow extends { name: string; id: string; connectionStatus?: string }>(clusters: ClusterRow[], query: string, connection: string): ClusterRow[] {
  const search = query.trim().toLowerCase();
  return clusters.filter(cluster => (!search || cluster.name.toLowerCase().includes(search) || cluster.id.toLowerCase().includes(search))
    && (connection === 'all' || (cluster.connectionStatus === 'online' ? 'online' : 'offline') === connection));
}

// Inventory contains all nodes; nodeCount is reserved for subscription usage.
export function clusterNodeCounts(nodes?: Array<{ roles?: string }> | null): { nodes: number | null; workerNodes: number | null } {
  if (!Array.isArray(nodes)) return { nodes: null, workerNodes: null };
  const workerNodes = nodes.filter(node => {
    const roles = (node.roles || '').split(',').map(role => role.trim());
    return roles.includes('worker') || !roles.some(role => role === 'control-plane' || role === 'master');
  }).length;
  return { nodes: nodes.length, workerNodes };
}
