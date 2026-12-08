import type { ComponentType } from 'react';
import type { LucideIcon } from 'lucide-react';
import type { ApiLoginResponse } from '../auth/types';

export type ExtensionViewId = `extension:${string}`;

export type FrontendModuleContext = {
  currentUser: ApiLoginResponse['user'];
  clusters: Array<{ id: string; tenantId: string; name: string; connectionStatus: string }>;
  toast: (message: string) => void;
  onCurrentUserChange?: (user: ApiLoginResponse['user']) => void;
};

export type FrontendModuleVisibilityContext = {
  currentUser: ApiLoginResponse['user'];
  capabilities: Record<string, { enabled?: boolean }>;
};

export interface HyperCDRFrontendModule {
  id: string;
  view: ExtensionViewId;
  navigation: {
    label: string;
    description: string;
    icon: LucideIcon;
    order: number;
    group: 'settings' | 'operations';
  };
  component: ComponentType<FrontendModuleContext>;
  isVisible?: (context: FrontendModuleVisibilityContext) => boolean;
}

export function validateFrontendModules(modules: HyperCDRFrontendModule[]): HyperCDRFrontendModule[] {
  const ids = new Set<string>();
  const views = new Set<string>();
  for (const module of modules) {
    if (ids.has(module.id)) throw new Error(`Duplicate HyperCDR module id: ${module.id}`);
    if (views.has(module.view)) throw new Error(`Duplicate HyperCDR module view: ${module.view}`);
    ids.add(module.id);
    views.add(module.view);
  }
  return [...modules].sort((left, right) => left.navigation.order - right.navigation.order);
}

// Persisted navigation can outlive a module or the user's access to it.
export function resolveAvailableNavigationView(
  requested: string,
  availableViews: readonly string[],
): string {
  if (availableViews.includes(requested)) return requested;
  const aliases: Record<string, string> = {
    tenants: 'extension:platform-organizations',
    users: 'extension:platform-users',
    support_bundle: 'logs',
  };
  const replacement = aliases[requested];
  if (replacement && availableViews.includes(replacement)) return replacement;
  return availableViews[0] || 'dashboard';
}
