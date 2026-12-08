# Agent installer module architecture

HyperCDR exposes one user-facing `/install.sh` command. The control plane
assembles that response in memory from independently maintained installer
modules, so modularity does not add downloads or network round trips.

For Native Kubernetes, CCE and OpenShift, the default Agent WebSocket endpoint
uses the installer download request's host and port (forwarded host/protocol
when behind a reverse proxy). HTTPS becomes WSS, HTTP becomes WS, and the path
is `/ws/agent`. Installer defaults ignore configured Agent private, public and
primary endpoint variables; generated commands do not inject these variables.
Reverse proxies must preserve the external host and protocol and support
WebSocket upgrades on `/ws/agent`. The optional `--platform-ip` replaces the
host with an IPv4 address while retaining the download entry's port and protocol.
Legacy `--endpoint`, `--endpoint-private` and `--endpoint-public` arguments are
rejected as unknown parameters. Existing installed Agents are not changed.

## Incomplete-installation retry

Registration credentials are checked first, including in other namespaces.
If `hypercdr-agent-credential` exists, registration exits without changing any
resources and directs the user to unregister on the existing control platform.
Pod readiness is not registration success. The installer still records
`installing` and changes the state to `registered` after successful registration.

Without credentials, recognizable HyperCDR remnants trigger a default-No
interactive cleanup prompt. A fresh installation needs no additional prompt.
Ready Agent Pods and a bound Agent state PVC do not prevent retry cleanup.
Declining, EOF or a missing interactive terminal exits without deletion.

Before confirmation and again afterwards, cleanup verifies ownership and lists
all stored namespaced resource types. Unrelated objects, existing backup records,
unavailable APIs or foreign/shared cluster RBAC stop cleanup. The Agent state PV
must match its claim and have a `Delete` reclaim policy; `Retain` volumes require
manual review. The prompt explicitly includes deletion of the Agent state volume.

After consent, the installer stops the old Agent and checks for credentials
again to protect a registration that completed during the confirmation window.
It deletes the verified dedicated namespace, waits for namespace and Agent PV
deletion, and removes the namespace-specific Agent/Velero cluster RBAC. Deletes
use UID/resource-version preconditions. No finalizers are forced. A conflict or
cleanup timeout stops installation rather than starting over partial remnants.
The normal fresh installation then recreates the namespace and components.

Application namespaces, shared Velero CRDs, StorageClasses, storage drivers,
external backups and OADP resources outside the dedicated namespace are retained.
Failure handling retains target resources for diagnosis and a confirmed retry.

The production edge proxy preserves the external Host including its port using
`$http_host`, so downloading via an IP and custom HTTPS port produces the same
WebSocket authority. Domain access with the default HTTPS port remains unchanged.

## Dependency direction

```text
/install.sh entry and argument parser
  -> registration scenario contract
  -> provider contract
      -> native-kubernetes provider
      -> huaweicloud-cce provider
  -> common preflight and resource installation
  -> readiness and rollback
```

Provider modules implement context selection, provider verification, platform
trust preparation, provider preflight and trust installation hooks. Core code
must not contain a cloud vendor name. The Native provider must not call CCE
kubeconfig discovery or identity checks. CCE delegates platform trust and
provider preflight hooks to the unchanged Native provider, rather than adding
mandatory CA downloads, temporary storage provisioning, or connectivity Pods.
Both paths use the existing Native TLS policy (platform certificate verification
is skipped). This is a compatibility policy, not verified TLS trust; changing it
requires a separate, coordinated migration for both providers.

The registration entry point accepts only the `fresh-install` scenario.
Upgrade, Community-to-Enterprise handover, online unregister and offline
uninstall remain separate workflows with their own authorization, state
machine and rollback semantics. They must not be added as branches inside the
fresh registration implementation.

## Performance rules

- Command-based registration uses the administration host's existing kubectl.
  It never downloads, replaces, or switches to a cached client. A missing client
  is a prerequisite error, not a request to install one. Existing caches from
  earlier installers are left untouched and are not selected automatically.
- CCE client/server version skew is advisory. Even outside the upstream
  recommended one-minor skew, registration proceeds using actual API,
  permission, resource readiness, and Agent registration checks. This does not
  certify unsupported client versions or widen the server registration range.
- CCE node-query failures report the underlying kubectl error and are distinct
  from a successful query that finds no CCE identity markers.

- Token, Kubernetes API and provider identity checks fail fast before mutation.
- Independent component image pulls execute concurrently. Adding another
  component must not add another full pull timeout to registration.
- CCE uses the same image probes, resource installation, rollout readiness,
  registration handshake, and rollback as Native Kubernetes. The Agent state
  PVC and actual Pod readiness validate storage without an extra cloud disk.
- Every polling operation has a fixed deadline and prints actionable evidence
  before failing.
- Explicit failures and unexpected command errors use the same rollback path.
- The UI begins connection monitoring only after the user copies the command.

## Extension checklist

Adding a provider requires a new module implementing every provider-contract
hook, provider-specific tests and real registration/unregister acceptance. It
must not modify another provider module. Adding a lifecycle scenario requires
a dedicated workflow when its authorization, mutation or rollback semantics
differ from fresh registration.

