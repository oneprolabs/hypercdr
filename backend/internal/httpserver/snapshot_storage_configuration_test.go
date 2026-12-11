package httpserver

import (
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"hypercdr-platform/platform/backend/internal/protocol"
	"hypercdr-platform/platform/backend/internal/store"
)

func TestSnapshotStorageScopeReadiness(t *testing.T) {
	volume := func(name, class, candidates string) protocol.NamedCapabilityInventory {
		return protocol.NamedCapabilityInventory{Name: name, Driver: "disk.csi.everest.io", Fields: map[string]string{
			"namespace": "app", "storageClass": class, "snapshotStorageCandidates": candidates,
		}}
	}
	proof := func(storage, snapshot, fingerprint string) snapshotStorageProof {
		return snapshotStorageProof{StorageClass: storage, Driver: "disk.csi.everest.io", SnapshotClass: snapshot, Fingerprint: fingerprint}
	}
	primary := proof("disk", "daily", "uid-and-spec")
	other := proof("other", "weekly", "other-uid-and-spec")
	configurations := map[[2]string]snapshotStorageProof{{"disk", primary.Driver}: primary, {"other", other.Driver}: other}
	for _, scenario := range []struct {
		name      string
		volumes   []protocol.NamedCapabilityInventory
		wantError string
	}{
		{name: "no PVCs"},
		{name: "saved", volumes: []protocol.NamedCapabilityInventory{volume("data", "disk", `{"daily":"uid-and-spec","new":"new"}`)}},
		{name: "replaced snapshot class", volumes: []protocol.NamedCapabilityInventory{volume("data", "disk", `{"daily":"recreated"}`)}, wantError: "app/data"},
		{name: "different classes for one driver", volumes: []protocol.NamedCapabilityInventory{volume("data", "disk", `{"daily":"uid-and-spec"}`), volume("data2", "other", `{"weekly":"other-uid-and-spec"}`)}, wantError: "disk and other"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			err := validateSnapshotStorageScope(scenario.volumes, configurations)
			if scenario.wantError == "" && err != nil || scenario.wantError != "" && (err == nil || !strings.Contains(err.Error(), scenario.wantError)) {
				t.Fatalf("got %v, want %q", err, scenario.wantError)
			}
		})
	}
}

func TestSnapshotStorageProofRequiresTerminalExplicitCheck(t *testing.T) {
	task := store.Task{Type: "storage-validation", Status: "running", Payload: map[string]any{
		"storageClasses":    []string{"disk"},
		"sourceOnly":        true,
		"selection":         map[string]any{"namespace": "app", "pvc": "data", "snapshotClass": "disk"},
		"storageValidation": map[string]any{"results": []snapshotStorageProof{{StorageClass: "disk", Driver: "disk.csi.everest.io", SnapshotClass: "disk", Fingerprint: "proof", Status: "passed", CompletedAt: time.Now().UTC()}}},
	}}
	if _, ok := storageProof(task); ok {
		t.Fatal("running task was accepted as proof")
	}
	task.Status = "succeeded"
	if _, ok := storageProof(task); !ok {
		t.Fatal("completed source check was not accepted as proof")
	}
	delete(task.Payload, "selection")
	if _, ok := storageProof(task); ok {
		t.Fatal("legacy provisioner-based check was accepted as a bound-driver proof")
	}
}

func TestSnapshotSelectionCapabilityBelongsToCurrentConnection(t *testing.T) {
	hub := newSessionHub()
	legacy, modern := new(websocket.Conn), new(websocket.Conn)
	hub.set("cluster", modern)
	hub.setSnapshotStorageSelectionSupport("cluster", modern, true)
	if !hub.supportsSnapshotStorageSelection("cluster", modern) {
		t.Fatal("explicit storage selection not advertised")
	}
	hub.set("cluster", legacy)
	if hub.supportsSnapshotStorageSelection("cluster", legacy) || hub.supportsSnapshotStorageSelection("cluster", modern) {
		t.Fatal("reconnected old Agent inherited selection capability")
	}
}

func TestSnapshotStorageProofTracksDedicatedClass(t *testing.T) {
	proof := snapshotStorageProof{StorageClass: "longhorn", Driver: "driver.longhorn.io", SnapshotClass: "snapshot",
		Fingerprint: "source", TemporaryStorageClass: "temporary", TemporaryFingerprint: "temporary-uid-and-spec"}
	volume := protocol.NamedCapabilityInventory{Driver: proof.Driver, Fields: map[string]string{
		"storageClass": proof.StorageClass, "snapshotStorageCandidates": `{"snapshot":"source"}`,
		"temporaryStorageCandidates": `{"temporary":"temporary-uid-and-spec"}`,
	}}
	if !snapshotStorageMatches(proof, volume) {
		t.Fatal("valid dedicated configuration was rejected")
	}
	volume.Fields["temporaryStorageCandidates"] = `{"temporary":"replacement"}`
	if snapshotStorageMatches(proof, volume) {
		t.Fatal("a replaced dedicated StorageClass was accepted")
	}
	delete(volume.Fields, "temporaryStorageCandidates")
	if snapshotStorageMatches(proof, volume) {
		t.Fatal("a removed dedicated StorageClass was accepted")
	}
	proof.TemporaryStorageClass, proof.TemporaryFingerprint = "longhorn", ""
	if !snapshotStorageMatches(proof, volume) {
		t.Fatal("business StorageClass fallback was rejected")
	}
}
