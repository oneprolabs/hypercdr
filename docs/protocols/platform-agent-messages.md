# Platform-Agent Message Protocol

Last updated: 2026-06-11

This document defines the first-phase message contract between the HyperCDR platform and the cluster-side `comm-agent`.

## Design Rules

### Collection cadence and node cache usage

All collection tiers share the existing Agent WebSocket connection. Lightweight
heartbeats and component readiness run every 30 seconds. Node status is collected
every minute; resource inventories, image details and cache configuration every
five minutes; cluster basics and StorageClasses every hour. Changed inventories
use `agent.inventory.report`. Heartbeats reuse cached component details and do not
wait for inventory or disk scans. Velero observation runs every minute while idle
and every five seconds during active work. Component upgrade and cache-setting
completion invalidate the relevant observation cache.

Node cache disk usage is collected at Agent startup, then hourly, or on explicit
`platform.inventory.request` with `scope: "cache-usage"`. Concurrent requests share
one scan. Reports use `agent.inventory.report` with the same scope and a
`cacheUsage` object containing `phase`, `error`, UTC `observedAt`, and `nodes`.
Each node has `name`, `index`, and `drill`; each cache carries `enabled`, `path`,
`maxBytes`, optional `usedBytes`, UTC `observedAt`, and optional `error`.
Usage is allocated disk blocks, not logical file length. Read-only node Jobs
inspect directory metadata without following symlinks or accessing object storage.
Failed observations retain previous values and their original timestamps only
for the same node and directory. A new directory never inherits old usage.
The platform persists these reports separately from application inventory and
rejects manual refresh for Agents without `nodeCacheUsageSupported`.
`cacheObservationPending` heartbeats preserve the last cache configuration while
an asynchronous runtime observation is pending; legacy absent values retain
their previous protocol behavior.

- Every WebSocket frame uses the same envelope.
- Platform-to-agent commands are modeled as tasks.
- Agent-to-platform messages are modeled as reports, acknowledgements, progress, terminal results, or events.
- Every task has one `taskId`, one `commandId`, one `type`, one `deadline`, and exactly one typed command object.
- Do not add ad hoc command fields to the envelope. Add a typed command under `payload` instead.
- Do not use unstructured maps for primary command intent when a typed command exists.
- `messageId` identifies one WebSocket message. `correlationId` is the related `commandId` for task messages.
- Task terminal states are `succeeded` and `failed`. A terminal task must not be redispatched.

## Envelope

```json
{
  "version": "v1",
  "messageId": "msg_public_id",
  "type": "platform.task.dispatch",
  "tenantId": "00000000-0000-0000-0000-000000000001",
  "clusterId": "cluster_public_id",
  "agentId": "agent_public_id",
  "timestamp": "2026-06-11T00:00:00Z",
  "correlationId": "command_public_id",
  "payload": {}
}
```

Required fields:

- `version`
- `messageId`
- `type`
- `timestamp`
- `payload`

Task-related messages must include `clusterId` and `correlationId`.

## Platform To Agent

### `platform.task.dispatch`

The platform uses this message for all executable work.

```json
{
  "taskId": "task_public_id",
  "commandId": "command_public_id",
  "type": "backup",
  "deadline": "2026-06-11T00:30:00Z",
  "backup": {}
}
```

Supported task types:

- `storage-sync`: write object storage credentials/configuration and apply Velero `BackupStorageLocation`.
- `backup`: create a Velero `Backup`.
- `restore`: create a Velero `Restore`.
- `drill`: create a Velero `Restore` for recovery drill validation.
- `takeover`: create a Velero `Restore` for takeover flow.
- `unregister`: agent self-uninstall and platform cleanup after success.

Exactly one of these command fields must be present:

- `storageSync`
- `backup`
- `restore`
- `unregister`

For `drill` and `takeover`, use the `restore` command body with the task `type` carrying the workflow intent.

### `platform.task.cancel`

Reserved for later. First phase does not depend on cancellation.

### `platform.inventory.request`

Periodic reports are supplemented by on-demand inventory requests. The
`backup-temporary-cleanup` scope is sent with `backupTaskId` and
`veleroBackupName` for a terminal sync task. The agent verifies the Backup task
label and its DataUpload owners before requesting a new Velero reconciliation.
The request does not cancel active uploads or delete backup data. Inventory
reports carry `temporaryCleanup` on the corresponding recent Backup summary.
Its cleanup status is independent of the sync result.

## Agent To Platform

### `agent.register`

Sent when the agent starts or reconnects.

Initial registration uses `installToken`. Reconnect uses `agentCredential`.

Payload contains:

- `cluster`: cluster fingerprint/name/version/count summary.
- `agent`: agent version, namespace, pod name.
- `velero`: installed/version/status summary.

### `agent.heartbeat`

Sent periodically by the agent.

Payload contains:

- agent and cluster health fields.
- `nodeCount`, `namespaceCount`, `applicationCount`.
- `activeTasks`.
- `inventoryHash` and `inventoryChanged`.

### `agent.inventory.report`

Sent after registration and whenever inventory changes.

Payload contains:

- `cluster` summary.
- `nodes`: complete node inventory, including dedicated control-plane nodes.
- namespace-level `applications`.
- Velero inventory: `BackupStorageLocation`, `VolumeSnapshotLocation`, recent backups, recent restores.

The cluster API keeps `nodeCount` as the existing subscription Worker count:
dedicated `control-plane`/`master` nodes are excluded, but an explicit `worker`
role takes precedence for dual-role nodes. Cluster inventory UI totals use the
complete `nodes` array length instead. The API returns `nodes: null` when no
inventory was collected and `nodes: []` for a collected empty list; clients must
not substitute subscription usage for a missing total. Existing agents require
no protocol change.

### Task Lifecycle Messages

After receiving `platform.task.dispatch`, the agent reports lifecycle messages in this order:

1. `agent.task.accepted`
2. zero or more `agent.task.progress`
3. exactly one terminal message:
   - `agent.task.completed`
   - `agent.task.failed`

`agent.task.accepted` payload:

```json
{
  "taskId": "task_public_id",
  "commandId": "command_public_id",
  "acceptedAt": "2026-06-11T00:00:01Z"
}
```

`agent.task.progress` payload:

```json
{
  "taskId": "task_public_id",
  "status": "running",
  "progress": 50,
  "message": "velero backup is running",
  "velero": {
    "kind": "Backup",
    "name": "backup-name",
    "phase": "InProgress"
  }
}
```

`agent.task.completed` payload:

```json
{
  "taskId": "task_public_id",
  "status": "succeeded",
  "progress": 100,
  "message": "velero backup completed",
  "velero": {
    "kind": "Backup",
    "name": "backup-name",
    "phase": "Completed"
  }
}
```

`agent.task.failed` payload:

```json
{
  "taskId": "task_public_id",
  "status": "failed",
  "errorCode": "VELERO_BACKUP_FAILED",
  "message": "velero backup failed",
  "details": {
    "phase": "Failed",
    "errors": 1
  }
}
```

### `agent.velero.event`

Reserved for asynchronous Velero events that are not tied to a single progress update.

## Command Templates

### Storage Sync

```json
{
  "taskId": "task_id",
  "commandId": "command_id",
  "type": "storage-sync",
  "deadline": "2026-06-11T00:10:00Z",
  "storageSync": {
    "repositoryId": "repo_id",
    "name": "minio-primary",
    "type": "S3",
    "endpoint": "http://minio.example:9000",
    "bucket": "hypercdr",
    "region": "us-east-1",
    "tlsEnabled": false,
    "secretRef": "hypercdr-storage-minio-primary",
    "credentials": {
      "accessKey": "provided only in dispatch",
      "secretKey": "provided only in dispatch"
    },
    "config": {}
  }
}
```

### Backup

```json
{
  "taskId": "task_id",
  "commandId": "command_id",
  "type": "backup",
  "deadline": "2026-06-11T00:30:00Z",
  "backup": {
    "appNamespace": "demo",
    "scope": "namespace",
    "labelSelector": "",
    "storageRepo": "minio-primary",
    "ttl": "720h",
    "includeClusterResources": false,
    "excludeResources": [],
    "hooks": {
      "pre": [],
      "post": []
    }
  }
}
```

First-phase backup must enable Velero filesystem backup for PVC data and avoid local snapshot dependency.

### Restore / Drill / Takeover

```json
{
  "taskId": "task_id",
  "commandId": "command_id",
  "type": "restore",
  "deadline": "2026-06-11T00:30:00Z",
  "restore": {
    "restorePointId": "rp_id",
    "veleroBackupName": "backup-name",
    "sourceNamespace": "demo",
    "targetNamespace": "demo-drill",
    "targetMode": "new-namespace",
    "restoreMode": "full",
    "artifactMode": "reuse",
    "conflictPolicy": "skip-existing",
    "includeClusterScoped": false,
    "useTransforms": true,
    "transformPreset": "namespace-remap",
    "storageProfileMode": "same",
    "alternateProfileId": ""
  }
}
```

### Unregister

```json
{
  "taskId": "task_id",
  "commandId": "command_id",
  "type": "unregister",
  "deadline": "2026-06-11T00:10:00Z",
  "unregister": {
    "clusterId": "cluster_id",
    "namespace": "hypercdr-agent",
    "deleteVelero": true,
    "deleteNamespace": true,
    "reason": "requested from platform cluster page"
  }
}
```

Normal unregister flow:

1. User requests unregister in the platform UI.
2. Platform creates an `unregister` task.
3. Platform dispatches the task to the connected agent, or keeps it queued if the agent is offline.
4. Agent accepts the task.
5. Agent reports completion after acknowledging self-uninstall intent.
6. Agent deletes the HyperCDR namespace and cluster-level RBAC.
7. Platform removes the cluster record only after `agent.task.completed`.

`DELETE /api/v1/clusters/{id}?force=true` is platform-only cleanup and must be treated as an operational fallback, not the default UI path.

## Cache configuration transitions

`CacheSettingsCommand` accepts an optional `transition` object containing
`isolationId`, `nodes`, `paths`, and `previous`. `previous` is a complete cache
configuration snapshot, including the independent index and Drill host paths,
enable flags, sizes, and root path. The node list and isolation identity must
remain fixed across retries and Agent restart recovery. Legacy commands omit
this object and remain decodable; isolation dispatch requires a qualified Agent
and node-agent image and must not silently fall back to deleting the original
directory.

The transition contract requires configuration application and all-node directory
isolation before configuration success. Isolation failure starts rollback and
must not create a deletion task. Successful rollback permits configuration
failure and lock release; incomplete rollback requires continued task-start
protection. After isolation succeeds, independent cleanup tasks delete only the
recorded isolation identity, including during manual retry. The isolation ID
must not change when a cleanup task is retried.

The Agent persists the transition phase before each side effect and resumes
unfinished cache tasks every 30 seconds while connected, as well as on restart.
Unknown isolation state retains task-start protection until all node Jobs settle;
only confirmed terminal isolation failure starts directory and configuration
rollback. Presence of the schema alone is not a runtime capability advertisement.
The node-agent image must advertise image-bound
`hypercdr.io/cache-isolation-supported: v1`.

Automatic retries and restart recovery reuse the cleanup task's Job identity.
Manual retry creates new Jobs under a new task identity, while retaining the
original isolation ID, node list and paths. This gives the manual attempt a fresh
bounded retry allowance without ever targeting a newly created original path.
