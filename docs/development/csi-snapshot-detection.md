# DR configuration snapshot detection

Opening the backup-method step submits a fresh namespace-scoped inventory
request (`scope: capabilities`). Each detection uses its own request ID; it
does not reuse the cluster's shared inventory or another browser's result.

`GET /api/v1/clusters/{id}/inventory/requests/{requestId}` now includes
`snapshotCheck` for completed namespace capability requests:

```json
{
  "requestId": "request-id",
  "clusterId": "cluster-id",
  "namespace": "app",
  "status": "succeeded",
  "completedAt": "2026-12-07T04:00:00Z",
  "snapshotCheck": {
    "namespace": "app",
    "status": "configured",
    "volumes": []
  }
}
```

`configured`, `unsupported`, and `error` retain the existing CSI prerequisite
meaning. The platform validates the namespace marker, complete flag, exact PVC
count, unique names/UIDs and each PVC's status from that specific report. An
empty, complete namespace remains configured. Missing/incomplete data is an
error, never evidence of unsupported storage. Per-volume reasons and guidance
remain available to the UI.

The platform records completion with its own UTC clock and checks the two-minute
retrieval window using the same clock. Agent collection timestamps and browser
clocks are not involved. Duplicate reports do not replace a terminal request;
timed-out or failed requests require a new request to retry. A platform restart
loses the existing in-memory request status; the existing 404 response instructs
the user to retry detection. No Agent protocol or database migration is required.

The create and edit flows consume only `snapshotCheck` from their request.
They distinguish checking, supported, unsupported and failed detection, with
recheck available after failure. A missing response field during a platform
upgrade fails closed with a retry/upgrade explanation, without falling back to
shared data or local clock comparisons. These checks do not replace the actual
snapshot admission checks when a backup executes.
