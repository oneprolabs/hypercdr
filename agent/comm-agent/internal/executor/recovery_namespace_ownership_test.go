package executor

import (
	"context"
	"errors"
	"hypercdr-platform/agent/comm-agent/internal/kube"
	"hypercdr-platform/agent/comm-agent/internal/velero"
	"hypercdr-platform/agent/comm-agent/pkg/protocol"
	"testing"
)

type ownershipReplacingApplier struct{ fakeNamespaceReplacingApplier }

func (applier *ownershipReplacingApplier) ReplaceRecoveryNamespaceAndWait(ctx context.Context, namespace, taskID, kind string) error {
	return applier.ReplaceNamespaceAndWait(ctx, namespace)
}

func (applier *ownershipReplacingApplier) PrepareRecoveryNamespace(ctx context.Context, namespace, taskID, kind string) (kube.RecoveryNamespaceOwnership, error) {
	return kube.RecoveryNamespaceOwnership{Namespace: namespace, UID: "uid-" + namespace, TaskID: taskID, Type: kind, Created: true}, nil
}

func TestPartialReplacementFailurePreservesCreatedNamespaceEvidence(t *testing.T) {
	applier := &ownershipReplacingApplier{fakeNamespaceReplacingApplier: fakeNamespaceReplacingApplier{failNamespace: "second", replaceNamespaceErr: errors.New("replacement denied")}}
	executor := KubernetesRestoreExecutor{agentNamespace: "hypercdr-agent", applier: applier}
	manifest := velero.RestoreManifest{}
	manifest.Metadata.Namespace = "hypercdr-agent"
	manifest.Metadata.Labels = map[string]string{"hypercdr.io/conflict-policy": "replace", "hypercdr.io/task-id": "task", "hypercdr.io/task-type": "takeover"}
	manifest.Spec.IncludedNamespaces = []string{"first", "second"}
	var proofs []protocol.RecoveryNamespaceOwnership
	manifest.RecordNamespaceOwnership = func(proof protocol.RecoveryNamespaceOwnership) error { proofs = append(proofs, proof); return nil }
	if err := executor.SubmitRestore(context.Background(), manifest); err == nil {
		t.Fatal("expected second namespace replacement failure")
	}
	if len(proofs) != 1 || proofs[0].Namespace != "first" || !proofs[0].Created {
		t.Fatalf("partial failure lost created namespace evidence: %+v", proofs)
	}
	if len(applier.manifests) != 0 {
		t.Fatal("restore submitted after replacement failure")
	}
}
