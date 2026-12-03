package wsclient

import (
	"hypercdr-platform/agent/comm-agent/pkg/protocol"
	"testing"
)

func TestRecoveryOwnershipPersistsAndRejectsReplacement(t *testing.T) {
	dir := t.TempDir()
	ledger, err := newTaskLedger(dir)
	if err != nil {
		t.Fatal(err)
	}
	task := protocol.TaskDispatchPayload{TaskID: "task", Type: "takeover"}
	if err := ledger.recordTask("task", "command", "", task, taskLedgerObject{}); err != nil {
		t.Fatal(err)
	}
	proof := protocol.RecoveryNamespaceOwnership{Namespace: "target", UID: "original", TaskID: "task", Type: "takeover", Created: true}
	if err := ledger.recordNamespaceOwnership("task", proof); err != nil {
		t.Fatal(err)
	}
	reloaded, err := newTaskLedger(dir)
	if err != nil {
		t.Fatal(err)
	}
	if proofs := reloaded.recoveryNamespaceOwnership("task"); len(proofs) != 1 || proofs[0] != proof {
		t.Fatalf("ownership lost: %+v", proofs)
	}
	replacement := proof
	replacement.UID = "replacement"
	if err := reloaded.recordNamespaceOwnership("task", replacement); err == nil {
		t.Fatal("replacement overwrote original UID")
	}
	client := &Client{ledger: reloaded}
	if payload := client.withNamespaceOwnership(task, nil); payload["namespaceOwnership"] == nil {
		t.Fatal("terminal event lost ownership")
	}
}

func TestRecoveryCleanupCommandsCannotMixDrillAndTakeover(t *testing.T) {
	for _, scenario := range []string{"owned", "takeover-in-drill", "foreign-task", "missing-proof", "duplicate-proof", "agent-namespace", "source-namespace", "preexisting"} {
		t.Run(scenario, func(t *testing.T) {
			proof := protocol.RecoveryNamespaceOwnership{Namespace: "target", UID: "uid", TaskID: "task", Type: "drill", Created: true}
			command := &protocol.ProtectionCleanupCommand{RecoveryTaskID: "task", DrillNamespaces: []string{"target"}}
			switch scenario {
			case "takeover-in-drill":
				proof.Type = "takeover"
			case "foreign-task":
				proof.TaskID = "foreign"
			case "agent-namespace":
				proof.Namespace = "hypercdr-agent"
				command.DrillNamespaces = []string{proof.Namespace}
			case "source-namespace":
				command.SourceNamespaces = []string{"target"}
			case "preexisting":
				proof.Created = false
			}
			command.NamespaceOwnership = []protocol.RecoveryNamespaceOwnership{proof}
			if scenario == "missing-proof" {
				command.NamespaceOwnership = nil
			}
			if scenario == "duplicate-proof" {
				command.NamespaceOwnership = append(command.NamespaceOwnership, proof)
			}
			_, err := validateRecoveryCleanupCommand(command, "drill", "hypercdr-agent")
			if (err == nil) != (scenario == "owned") {
				t.Fatalf("unsafe command accepted: %s %v", scenario, err)
			}
		})
	}
}
