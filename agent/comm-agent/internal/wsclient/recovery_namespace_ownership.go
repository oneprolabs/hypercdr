package wsclient

import (
	"context"
	"fmt"
	"hypercdr-platform/agent/comm-agent/internal/kube"
	"hypercdr-platform/agent/comm-agent/pkg/protocol"
	"slices"
)

func (c *Client) deleteFailedOwnedDrillNamespace(ctx context.Context, task protocol.TaskDispatchPayload, namespace string) error {
	deleter, ok := c.applier.(interface {
		DeleteOwnedRecoveryNamespace(context.Context, kube.RecoveryNamespaceOwnership, string) error
	})
	if !ok || task.Type != "drill" {
		return fmt.Errorf("owned Drill cleanup is unavailable")
	}
	for _, proof := range c.ledger.recoveryNamespaceOwnership(task.TaskID) {
		if proof.Namespace == namespace && proof.TaskID == task.TaskID && proof.Type == "drill" {
			return deleter.DeleteOwnedRecoveryNamespace(ctx, proof, "drill")
		}
	}
	return fmt.Errorf("namespace %q has no persisted creation ownership; manual inspection is required", namespace)
}

func (c *Client) deleteFailedOwnedDrillNamespaces(ctx context.Context, task protocol.TaskDispatchPayload) error {
	for _, proof := range c.ledger.recoveryNamespaceOwnership(task.TaskID) {
		if !proof.Created {
			continue
		}
		if task.Type != "drill" || proof.TaskID != task.TaskID || proof.Type != "drill" || proof.Namespace == c.cfg.Namespace {
			return fmt.Errorf("invalid Drill namespace ownership for %q; cleanup not confirmed", proof.Namespace)
		}
		if err := c.deleteFailedOwnedDrillNamespace(ctx, task, proof.Namespace); err != nil {
			return fmt.Errorf("clean up Drill namespace %q: %w", proof.Namespace, err)
		}
	}
	return nil
}

func validateRecoveryCleanupCommand(command *protocol.ProtectionCleanupCommand, mode, agentNamespace string) ([]protocol.RecoveryNamespaceOwnership, error) {
	if command == nil || command.RecoveryTaskID == "" || len(command.DrillNamespaces) == 0 || len(command.NamespaceOwnership) != len(command.DrillNamespaces) {
		return nil, fmt.Errorf("complete recovery creation evidence is required")
	}
	seen := map[string]bool{}
	for _, proof := range command.NamespaceOwnership {
		if !proof.Created || proof.UID == "" || proof.TaskID != command.RecoveryTaskID || proof.Type != mode || !slices.Contains(command.DrillNamespaces, proof.Namespace) || seen[proof.Namespace] || proof.Namespace == agentNamespace || slices.Contains(command.SourceNamespaces, proof.Namespace) || slices.Contains([]string{"default", "kube-system", "kube-public", "kube-node-lease", "hypercdr-agent", "openshift-adp"}, proof.Namespace) {
			return nil, fmt.Errorf("unsafe or unowned recovery namespace %q", proof.Namespace)
		}
		seen[proof.Namespace] = true
	}
	return command.NamespaceOwnership, nil
}

func (c *Client) withNamespaceOwnership(task protocol.TaskDispatchPayload, payload map[string]any) map[string]any {
	if !isRecoveryTask(task.Type) {
		return payload
	}
	proofs := c.ledger.recoveryNamespaceOwnership(task.TaskID)
	if len(proofs) == 0 {
		return payload
	}
	result := make(map[string]any, len(payload)+1)
	for key, value := range payload {
		result[key] = value
	}
	result["namespaceOwnership"] = proofs
	return result
}
