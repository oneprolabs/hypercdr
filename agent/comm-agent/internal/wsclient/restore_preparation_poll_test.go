package wsclient

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"hypercdr-platform/agent/comm-agent/internal/kube"
	"hypercdr-platform/agent/comm-agent/pkg/protocol"
)

type preparationFailureVolumeReader struct {
	kube.VolumeProgressReader
}

type failedRestoreDeletionApplier struct {
	abortDrillApplier
	cancelCalls      int
	deferredStopped  chan struct{}
	namespaceDeleted chan struct{}
}

func (applier *failedRestoreDeletionApplier) CancelRestoreVolumeOperations(context.Context, string, string) error {
	applier.cancelCalls++
	if applier.cancelCalls > 1 {
		close(applier.deferredStopped)
		return errors.New("retry cancellation unavailable")
	}
	return nil
}

func (applier *failedRestoreDeletionApplier) DeleteObject(context.Context, kube.AppliedObject) error {
	return errors.New("Restore deletion forbidden")
}

func (applier *failedRestoreDeletionApplier) DeleteOwnedRecoveryNamespace(context.Context, kube.RecoveryNamespaceOwnership, string) error {
	applier.namespaceDeleted <- struct{}{}
	return nil
}

func TestFailurePreservesNamespaceUntilRestoreDeletionConfirmed(t *testing.T) {
	ledger, err := newTaskLedger(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	task := protocol.TaskDispatchPayload{TaskID: "drill-task", Type: "drill", Restore: &protocol.RestoreCommand{TargetNamespace: "target"}}
	if err := ledger.recordTask(task.TaskID, "command", "", task, taskLedgerObject{}); err != nil {
		t.Fatal(err)
	}
	if err := ledger.recordNamespaceOwnership(task.TaskID, protocol.RecoveryNamespaceOwnership{Namespace: "target", UID: "owned-uid", TaskID: task.TaskID, Type: "drill", Created: true}); err != nil {
		t.Fatal(err)
	}
	applier := &failedRestoreDeletionApplier{deferredStopped: make(chan struct{}), namespaceDeleted: make(chan struct{}, 2)}
	client := &Client{ledger: ledger, applier: applier, logger: slog.Default(), taskRunsClosed: true}
	client.failRestoreTask(task, kube.AppliedObject{Kind: "Restore", Namespace: "agent", Name: "restore"}, "RESTORE_TEMPORARY_VOLUME_UNAVAILABLE", "quota exceeded", nil)
	select {
	case <-applier.deferredStopped:
	case <-time.After(time.Second):
		t.Fatal("deferred cleanup did not run")
	}
	select {
	case <-applier.namespaceDeleted:
		t.Fatal("namespace deleted while Restore could still create background operations")
	default:
	}
}

func (preparationFailureVolumeReader) GetRestoreVolumeProgress(context.Context, string, string) (kube.VolumeProgress, error) {
	return kube.VolumeProgress{Items: []kube.VolumeProgressItem{{
		Kind: "DataDownload", Name: "download", Phase: "Accepted",
		ErrorCode: "RESTORE_TEMPORARY_VOLUME_UNAVAILABLE", Message: "temporary PVC agent/download: quota exceeded",
	}}}, nil
}

func TestBothRestorePollingPathsStopOnPreparationFailure(t *testing.T) {
	for _, withSuccess := range []bool{false, true} {
		name := "generic"
		if withSuccess {
			name = "restore-with-success"
		}
		t.Run(name, func(t *testing.T) {
			connections := make(chan *websocket.Conn, 1)
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				connection, err := (&websocket.Upgrader{}).Upgrade(writer, request, nil)
				if err == nil {
					connections <- connection
				}
			}))
			defer server.Close()
			connection, _, err := websocket.DefaultDialer.Dial("ws"+server.URL[4:], nil)
			if err != nil {
				t.Fatal(err)
			}
			defer connection.Close()
			peer := <-connections
			defer peer.Close()
			box, err := newEventOutbox(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			reader := &sequenceManifestStatusReader{results: []manifestStatusResult{{status: kube.ManifestStatus{Phase: "WaitingForPluginOperations"}}}}
			applier := &abortDrillApplier{}
			client := &Client{conn: connection, outbox: box, statusReader: reader, volumeReader: preparationFailureVolumeReader{}, applier: applier}
			task := protocol.TaskDispatchPayload{TaskID: "restore-task", Type: "restore", Deadline: time.Now().Add(time.Second)}
			object := kube.AppliedObject{Kind: "Restore", Namespace: "agent", Name: "restore"}
			decide := func(kube.ManifestStatus, time.Duration) (bool, bool, int, string, string) {
				return false, false, 0, "waiting", ""
			}
			if withSuccess {
				client.pollVeleroStatusWithSuccess(task, object, nil, decide, func(map[string]any, string) { t.Error("unexpected success") })
			} else {
				client.pollVeleroStatus(task, object, nil, decide)
			}
			if reader.calls != 1 {
				t.Fatalf("status reads = %d, want immediate failure after one read", reader.calls)
			}
			if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			var event protocol.Message[protocol.TaskFailedPayload]
			if err := peer.ReadJSON(&event); err != nil {
				t.Fatal(err)
			}
			if event.Type != protocol.MessageAgentTaskFailed || event.Payload.ErrorCode != "RESTORE_TEMPORARY_VOLUME_UNAVAILABLE" {
				t.Fatalf("unexpected result: %+v", event)
			}
			if len(applier.steps) != 2 || applier.steps[0] != "cancel" || applier.steps[1] != "restore" {
				t.Fatalf("failure did not stop writes before deleting Restore: %v", applier.steps)
			}
		})
	}
}
