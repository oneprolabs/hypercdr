# HyperCDR current architecture

The implementation is a Go control plane, React frontend, PostgreSQL persistence, and outbound cluster agents. The production topology is defined in `docker-compose.yml`.

```text
Browser → HTTPS edge :12443 → active blue/green frontend and API
                                  API ↔ PostgreSQL
Cluster comm-agent → WSS edge → API → persisted tasks and inventory
Cluster comm-agent → Kubernetes API → Velero / node-agent → object storage
Registration executor → Kubernetes API (Install for me)
Host upgrade runner → platform upgrade API → blue/green deployment script
Optional website → independent HTTPS :12445
```

PostgreSQL stores identities, user preferences, clusters, inventories, policies, protection plans, tasks, restore points and release metadata. There is no MemoryStore fallback. Tests use isolated PostgreSQL databases with real migrations. No Redis or external message broker is required by this topology.

Agents normally initiate outbound WebSocket connections. Platform-direct registration is a separate operation: the registration executor uses the supplied kubeconfig and needs connectivity to the managed Kubernetes API. Command registration runs on a host with that connectivity instead.

An application is represented by a namespace. Protection configuration associates source applications, target cluster, object storage and policy; the UI supports the three-stage workflow. Inventory and task results are reported by agents and persisted by the API. Dashboard platform and selected-cluster scopes use resource and task records, rather than sample metrics.

The Namespace detail drawer prefetches restore points and the first page of DR Plan tasks independently when opened. Switching tabs reuses the current page or its pending request. Changing the task page cancels the previous request, and reopening the drawer refreshes the first page. The Tasks tab uses ten rows per page and returns to the last available page if the requested page is beyond the end. Storage uses the loaded repository catalog.

`GET /api/v1/tasks?protectionPlanId=<id>&view=summary&types=backup,restore,drill,takeover,retention-cleanup,protection-cleanup&page=1&pageSize=10` returns `{ "items": [...], "total": 123 }`. PostgreSQL applies tenant scope and all requested filters before counting or selecting rows, ordered by `createdAt` descending and then task ID descending. The count and rows come from the same snapshot, so even an empty page reports the full matching total. New tasks may shift row positions between requests.

Pagination requires a positive `pageSize`, capped at 500 rows per page. The one-based `page` defaults to 1. Invalid values or using pagination with `limit` or `latestPerPlanType=true` return HTTP 400. Requests without either pagination parameter keep the original `{ "items": [...] }` response and existing limit behavior.

DR configuration cleanup separates Agent resource deletion from platform finalization. Normal object cleanup uses bounded S3 requests and reports confirmed batch deletions. Successful batches reset the retry budget for consecutive attempts without progress. A retry lists the scoped prefixes again and deletes remaining objects. Force cleanup retains its bounded, best-effort behavior. After every required Agent completes, the platform clears the plan and historical tasks in a database transaction, returns its applications to pending protection, and retains the cleanup receipt and events so the details drawer can show the committed result.

Data protection tasks use scoped request timeouts and observed progress instead of a shared execution deadline. The Agent starts a transfer inactivity window only when item or volume counters provide evidence of unfinished transfer. A phase transition, more transferred bytes, or completed work refreshes the window. An observation outage is reported independently. The bundled Velero build also refreshes its file-level and asynchronous item windows on recorded volume or item progress. External OADP builds retain their own timeout semantics.

The command-line installer uses scoped request and readiness limits by default. With an explicit `--timeout-minutes`, the installer additionally enforces an overall time limit and invokes rollback on failure. Registration tokens retain their existing expiry and are independent of execution timing.

The versioned GitHub Release manifest supplies component images and versions. Installation activates a local manifest; successful platform blue/green deployment activates the target manifest. Cluster registration and component upgrades use the active component catalog. The host upgrade runner is distinct from cluster-side executors.

Native Kubernetes and CCE use the community Velero path; OpenShift has a separate OADP path. Bundled Velero source under `third_party/velero/` is retained and used by image builds. Repository assets or an adaptation checklist do not by themselves certify every Kubernetes distribution, storage driver or version combination.

Source boundaries: `backend/internal/httpserver/`, `backend/internal/store/`, `backend/internal/migrations/sql/`, `agent/comm-agent/`, `frontend/src/`, `deploy/online/`, `scripts/release/`, `website/`.

See [database](../database/schema.md), [registration](cluster-registration-v2.md), [implementation boundaries](../development/architecture.md), and [installation](../deployment/deployment-guide.zh.md).

### Editing an existing DR configuration

The protection wizard uses `PUT /api/v1/protection-plans/{id}` when editing,
while creation uses `POST /api/v1/protection-plans`. Updates retain the plan ID,
creation time, application membership, restore points, and task history. The
same organization ownership and resource validation apply to both operations.
An update cannot change the source cluster or application membership and is
rejected while configuration, cleanup, or task execution is in progress.
After persistence, storage and schedule configuration run in the background;
the existing plan enters Configuring until activation completes.

Protection plan saves acquire foreign-key locks on the referenced clusters before locking applications. Agent inventory also locks the cluster before updating applications, which keeps concurrent saves and inventory refreshes from waiting on one another in reverse order.

Cluster list responses expose `visibleNamespaceCount` for the same application inventory used by Application DR, Dashboard coverage, and Cluster Details. Application list responses mark internal namespaces with `drInternalNamespace`. The two fields share a PostgreSQL visibility predicate. Raw inventory and its reported counts remain available for cluster management.

### Interactive sessions

The built-in identity provider issues one-hour sessions for password login and
SaaS automatic sign-in. The authenticated `POST /api/v1/auth/session/renew`
endpoint extends an active session by one hour, capped at eight hours from
creation. It does not rotate the bearer token or revive an expired or revoked
session. The browser only requests renewal on trusted pointer, keyboard or
scroll input in a visible tab, throttled to one request every 30 seconds.
Background reads and task polling do not extend the session.

The browser warns within five minutes of expiry. Tabs with the same account
and token synchronize newer expiration times. A new sign-in restores the last
page. An unsubmitted DR configuration can be restored in the same tab and
account from memory. Explicit logout, another account or reload discards
that draft. Backend task execution is independent of the browser session.
