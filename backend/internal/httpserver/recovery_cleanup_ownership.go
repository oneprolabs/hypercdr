package httpserver

import (
	"encoding/json"
	"fmt"
	"hypercdr-platform/platform/backend/internal/protocol"
	"hypercdr-platform/platform/backend/internal/store"
)

func recoveryCleanupOwnership(task store.Task, namespaces []string, mode string) ([]protocol.RecoveryNamespaceOwnership, error) {
	proofs := recoveryNamespaceOwnershipFromAny(task.Payload["namespaceOwnership"])
	result := make([]protocol.RecoveryNamespaceOwnership, 0, len(namespaces))
	for _, namespace := range namespaces {
		var matches []protocol.RecoveryNamespaceOwnership
		for _, proof := range proofs {
			if proof.Namespace == namespace {
				matches = append(matches, proof)
			}
		}
		if len(matches) != 1 || !matches[0].Created || matches[0].UID == "" || matches[0].TaskID != task.ID || matches[0].Type != mode {
			return nil, fmt.Errorf("creation ownership for namespace %q is not established; inspect legacy or pre-existing resources manually", namespace)
		}
		result = append(result, matches[0])
	}
	return result, nil
}

func recoveryNamespaceOwnershipFromAny(value any) []protocol.RecoveryNamespaceOwnership {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var proofs []protocol.RecoveryNamespaceOwnership
	if json.Unmarshal(encoded, &proofs) != nil {
		return nil
	}
	return proofs
}
