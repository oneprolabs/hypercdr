# Takeover lifecycle and cleanup boundary

## Scope

HyperCDR restores Kubernetes applications and checks resource readiness. Operators
remain responsible for source isolation, business validation, and external traffic
switching. A successful restore does not prove that production traffic has moved.
No automatic DNS, load-balancer, source fencing, or failback is introduced.

## Lifecycle

Keep execution status separate from the operational lifecycle. A successful
Takeover restore is awaiting operator confirmation, not automatically taken over.
Confirmation records the authenticated actor and UTC time and requires explicit
acknowledgement of source isolation, business validation, and traffic switching.
Repeated confirmation must be idempotent and must not change its original actor.

Retirement is a separate destructive operation available for completed Takeover
attempts, including failed attempts with residual resources. Its confirmation
lists the exact namespaces and PVC data-loss consequences, requires matching
namespace names, and acknowledges that business and traffic have moved away.
Only successful resource deletion marks the environment retired. Failed cleanup
remains visible and retryable; task history and recovery points are retained.

## Resource ownership

Record namespace creation ownership before restoring resources. Ownership includes
the recovery task and namespace UID, distinguishing newly created namespaces from
pre-existing namespaces. Never claim a pre-existing namespace merely because it
has a matching name. Kubernetes deletion must use UID preconditions to avoid
deleting a replacement namespace after a concurrent deletion and recreation.

Whole-namespace retirement is permitted only with positive creation ownership.
Pre-existing or legacy namespaces without sufficient ownership evidence are not
automatically deleted. The API must explain why manual inspection is needed.
Never infer ownership solely from a namespace name or a Velero restore label.
PVC deletion follows the storage reclaim policy; do not promise physical erasure.

Check all requested targets before destructive operations. Block overlapping
active recoveries and cleanups transactionally. Reject cleanup if a newer restore
has reused the target, and revalidate ownership at the Agent immediately before
deletion. Missing owned namespaces are an idempotent success, not evidence that
another namespace with the same name may be deleted later.

## Drill compatibility

Drill retains its restore, verification, and cleanup workflow without production
handover confirmation. Drill cleanup must reject Takeover tasks and resources at
both platform and Agent boundaries. Apply the same creation-ownership protection
to Drill cleanup. Do not automatically clean failed Drill resources unless their
ownership is established. Existing business namespaces must never be deleted.

## Upgrade compatibility

Old Agents must not receive destructive retirement instructions they cannot
validate. Require an explicit supported capability or fail closed with upgrade
guidance. Legacy recovery records remain readable, but missing creation evidence
does not grant deletion permission. Preserve tenant and task-operation permission
checks, including confirmation, retirement, retries, and audit reads.

## Acceptance

- Successful Takeover waits for manual confirmation; confirmation is persisted,
  tenant-scoped, permission-checked, auditable, and idempotent.
- Failed/running tasks cannot be confirmed as taken over.
- Retirement requires explicit confirmation, never removes recovery points, and
  supports retry after partial failure without deleting replacement resources.
- Drill cleanup rejects Takeover, pre-existing, foreign, reused, and system
  namespaces at both platform and Agent boundaries.
- Resource deletion is UID-bound, and active overlapping work blocks cleanup.
- Legacy Agents and records fail closed for unsafe destructive operations.
- Focused tests and `make verify` pass. Validate compact light/dark UI and the
  isolated restore/confirm/retire flow on 149 without touching existing business.
# Takeover handover workflow (December 2026)

Takeover uses the shared recovery wizard with an additional Preparation step:
Preparation → Restore → Target → Review. Drill retains its three steps. The
preparation page asks operations to isolate the source, check target readiness,
and prepare validation and traffic-switching plans. It does not claim that traffic
has already switched. Recovery points are repository backups; the obsolete
Local/Remote Snapshot picker is removed. CSI and file-level describe backup
creation, not a new restore-source choice.

Takeover Details keeps its recovery timeline. Only a successful Takeover restore
appends the Business handover stage; the final takeover result follows that stage
only after Complete takeover succeeds. Drill Details has no business handover.
Operations confirms business validation, traffic switching, then source isolation
recheck, in order. Each confirmation is stored with tenant, operator and UTC time;
reopening the detail retains progress. Complete takeover is enabled only after all
three persisted confirmations. These manual operations are not automatically
executed or verified by HyperCDR. Failure does not unlock handover; retirement
prevents further confirmations.

Evidence retains immutable operator IDs for audit, while the tenant-scoped
confirmation API adds `confirmedLogin` for display. Missing accounts display
Unavailable account, never a raw UUID. Persisted lifecycle changes update both
the open detail and owning list. Snapshot reconciliation includes confirmation
time so delayed execution snapshots cannot revert a confirmed takeover to pending.

## Restore failure diagnostics

Canceled DataDownloads are restore failures, not successful volume operations.
The agent reports the target namespace/PVC, temporary Pod, node, Pod termination
status and scoped warning events before cleanup. Evidence collected during
cancellation is retained through final resource deletion and persisted in task
progress events. Longhorn volume warning events are included when the temporary
PV explicitly identifies that driver; other drivers retain standard Kubernetes
Pod/PVC evidence without assuming Longhorn behavior. Normal pending/scheduling
events do not become terminal failures.

`RESTORE_VOLUME_EXPOSING_POD_FAILED` identifies abnormal temporary Pod termination,
not its underlying cause. The UI distinguishes storage interruption evidence
(`DetachedUnexpectedly`) from resource-pressure evidence (`OOMKilled`/`Evicted`).
If those signals are absent, the cause remains unconfirmed. Never repair a
failure by marking the task successful or by deleting business volumes.

The execution task remains succeeded after recovery, so it is not subject to an
active restore timeout while an operator waits. Its separate persisted takeover
lifecycle stays awaiting_confirmation until Complete takeover. Existing confirmed
takeovers remain confirmed without fabricating individual historical step evidence.
Namespace ownership, explicit retirement, recovery-point retention and Drill
cleanup protections are unchanged.
