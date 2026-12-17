import type { ProtectConfig } from '../dr-configuration-modal';
import type { AuthSession } from './types';

export const PRESERVE_SESSION_DRAFT_EVENT = 'hypercdr:preserve-session-draft';

type DRSessionDraft = {
  owner: string;
  clusterId: string;
  mode: 'create' | 'modify';
  step: 1 | 2 | 3 | 4 | 5 | 6;
  applications: string[];
  config: ProtectConfig;
};

// Tab memory only. A different account, explicit logout or a page reload
// discards the draft.
let pendingDraft: DRSessionDraft | undefined;

export function sessionDraftOwner(user: AuthSession['user']) {
  return JSON.stringify([user.tenantId, user.id]);
}

export function rememberDRSessionDraft(draft: DRSessionDraft) {
  pendingDraft = draft;
}

export function restoreDRSessionDraft(owner: string, clusterId: string, validApplications: string[]) {
  if (pendingDraft?.owner !== owner || pendingDraft.clusterId !== clusterId ||
    !pendingDraft.applications.every(name => validApplications.includes(name))) return;
  const draft = pendingDraft;
  pendingDraft = undefined;
  return draft;
}

export function clearDRSessionDraft(owner?: string) {
  if (pendingDraft?.owner !== owner) pendingDraft = undefined;
}
