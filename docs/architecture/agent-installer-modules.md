# Agent installer module architecture

HyperCDR exposes one user-facing `/install.sh` command. The control plane
assembles that response in memory from independently maintained installer
modules, so modularity does not add downloads or network round trips.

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

