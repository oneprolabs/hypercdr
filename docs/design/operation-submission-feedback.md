# Operation submission feedback

Drill, Takeover and Sync display the task returned by a successful submission
immediately, before refreshing the platform snapshot. A submission captures the
plan's previous task pointer. Its accepted task takes precedence over that old
pointer until the plan catches up; a different subsequent pointer remains
authoritative. No task is invented before the API accepts a request. Failure
handling and backend scheduling remain unchanged.

Queued/dispatched tasks without execution evidence display Starting drill,
Starting takeover or Starting sync. Execution events and real progress replace
this label. Terminal results and newer snapshots cannot be overwritten by delayed
polls. Lists and details use the same task identity. DR configuration uses its
persisted plan status: saved, applying configuration, ready, or failed.

Drill cleanup is separate from removing a DR configuration. Plan removal
reconciliation considers only source/target cleanup tasks, never Drill or
Takeover cleanup results.

A Drill cleanup whose original target cluster has been removed completes with
`CLEANUP_TARGET_CLUSTER_MISSING` and a warning event. Resource deletion is skipped;
physical cleanup on the former cluster is not claimed. Historical active tasks
are reconciled by the maintenance loop. The handler reuses a previous matching
cleanup, and never substitutes a newly registered cluster or the plan's current
target. A registered but offline target is not treated as missing. A failed
cluster lookup does not confirm absence. Existing Agent namespace cleanup is
idempotent for Kubernetes NotFound responses and continues to enforce namespace
UID and recovery ownership checks for existing objects.
