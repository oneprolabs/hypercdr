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
	"hypercdr-platform/agent/comm-agent/internal/config"
	"hypercdr-platform/agent/comm-agent/internal/executor"
	"hypercdr-platform/agent/comm-agent/internal/kube"
	"hypercdr-platform/agent/comm-agent/pkg/protocol"
)

type blockingCleanupApplier struct {
	forceCleanupApplier
	started   chan struct{}
	stopped   chan struct{}
	stopError error
}

func (applier *blockingCleanupApplier) CheckProtectionCleanupStorage(ctx context.Context, _, _ string) error {
	close(applier.started)
	<-ctx.Done()
	close(applier.stopped)
	return ctx.Err()
}

func (applier *blockingCleanupApplier) StopBackupDeletionRequests(context.Context, string, []string) error {
	select {
	case <-applier.stopped:
		return applier.stopError
	default:
		return errors.New("cleanup worker has not stopped")
	}
}

func TestAbortStopsBlockedCleanupAndPersistsAcrossRestart(t *testing.T) {
	for _, stopError := range []error{nil, errors.New("cluster API unavailable")} {
		t.Run(fmtAbortScenario(stopError), func(t *testing.T) {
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
			_ = peer.SetReadDeadline(time.Now().Add(3 * time.Second))
			stateDir := t.TempDir()
			box, err := newEventOutbox(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			ledger, err := newTaskLedger(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			applier := &blockingCleanupApplier{started: make(chan struct{}), stopped: make(chan struct{}), stopError: stopError}
			client := &Client{cfg: config.Config{StateDir: stateDir}, conn: connection, outbox: box, ledger: ledger, applier: applier, logger: slog.Default()}
			target := protocol.TaskDispatchPayload{TaskID: "cleanup", CommandID: "cleanup-command", Type: "protection-cleanup", ProtectionCleanup: &protocol.ProtectionCleanupCommand{PlanID: "plan", StorageRepo: "storage", CleanupObjectStorage: true}}
			workerDone := make(chan struct{})
			go func() { defer close(workerDone); client.executeTask(target) }()
			select {
			case <-applier.started:
			case <-time.After(time.Second):
				t.Fatal("cleanup did not start")
			}
			started := time.Now()
			client.executeTask(protocol.TaskDispatchPayload{TaskID: "abort", CommandID: "abort-command", Type: "task-abort", TaskAbort: &target})
			if time.Since(started) > time.Second {
				t.Fatal("abort did not promptly interrupt preflight")
			}
			select {
			case <-workerDone:
			case <-time.After(time.Second):
				t.Fatal("cleanup worker remained active")
			}
			for {
				var message protocol.Message[map[string]any]
				if err := peer.ReadJSON(&message); err != nil {
					t.Fatal(err)
				}
				if message.Payload["taskId"] == "cleanup" && (message.Type == protocol.MessageAgentTaskCompleted || message.Type == protocol.MessageAgentTaskFailed) {
					t.Fatalf("aborted worker emitted a competing terminal result: %+v", message)
				}
				if message.Payload["taskId"] != "abort" || (message.Type != protocol.MessageAgentTaskCompleted && message.Type != protocol.MessageAgentTaskFailed) {
					continue
				}
				want := protocol.MessageAgentTaskCompleted
				if stopError != nil {
					want = protocol.MessageAgentTaskFailed
				}
				if message.Type != want {
					t.Fatalf("got %s, want %s", message.Type, want)
				}
				break
			}
			reloaded, err := newTaskLedger(stateDir)
			if err != nil || !reloaded.abortRequested(target.TaskID) {
				t.Fatalf("abort was not durable: %v", err)
			}
			if len(reloaded.recoverableRecords()) != 0 {
				t.Fatal("restart would resume an aborted cleanup")
			}
			if err := client.sendTaskCompleted(target, nil, "late success"); !errors.Is(err, context.Canceled) {
				t.Fatal("late success was not suppressed")
			}
			if len(applier.deleted) != 0 {
				t.Fatal("abort deleted business resources")
			}
		})
	}
}

func fmtAbortScenario(err error) string {
	if err != nil {
		return "background stop failure stays explicit"
	}
	return "successful stop"
}

func TestAbortDoesNotCancelOtherTaskContexts(t *testing.T) {
	client := &Client{logger: slog.Default()}
	first := protocol.TaskDispatchPayload{TaskID: "first", Type: "backup"}
	second := protocol.TaskDispatchPayload{TaskID: "second", Type: "drill"}
	client.runAbortableTask(first, func() {
		client.runAbortableTask(second, func() {
			client.taskRunMu.Lock()
			client.taskRuns[first.TaskID].cancel()
			client.taskRunMu.Unlock()
			if !errors.Is(client.taskContext(first).Err(), context.Canceled) {
				t.Fatal("target did not cancel")
			}
			if client.taskContext(second).Err() != nil {
				t.Fatal("other task was canceled")
			}
		})
	})
	if len(client.taskRuns) != 0 {
		t.Fatal("task contexts leaked")
	}
}

var _ kube.ManifestApplier = (*blockingCleanupApplier)(nil)

type abortDrillApplier struct {
	forceCleanupApplier
	steps  []string
	failAt string
}

func (applier *abortDrillApplier) step(name string) error {
	applier.steps = append(applier.steps, name)
	if applier.failAt == name {
		return errors.New("injected " + name + " failure")
	}
	return nil
}

func (applier *abortDrillApplier) CancelRestoreVolumeOperations(context.Context, string, string) error {
	return applier.step("cancel")
}

func (applier *abortDrillApplier) DeleteObject(context.Context, kube.AppliedObject) error {
	return applier.step("restore")
}

func (applier *abortDrillApplier) DeleteOwnedRecoveryNamespace(_ context.Context, proof kube.RecoveryNamespaceOwnership, mode string) error {
	if proof.UID != "owned-uid" || proof.TaskID != "drill-task" || mode != "drill" {
		return errors.New("unowned namespace")
	}
	return applier.step("namespace")
}

func TestAbortDrillCleanupOrderedAndRetryable(t *testing.T) {
	for _, failAt := range []string{"", "cancel", "restore", "namespace"} {
		t.Run("failure-"+failAt, func(t *testing.T) {
			ledger, err := newTaskLedger(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			task := protocol.TaskDispatchPayload{TaskID: "drill-task", Type: "drill", Restore: &protocol.RestoreCommand{SourceNamespace: "source", TargetNamespace: "target", VeleroBackupName: "backup"}}
			if err := ledger.recordTask(task.TaskID, "command", "", task, taskLedgerObject{}); err != nil {
				t.Fatal(err)
			}
			if err := ledger.recordNamespaceOwnership(task.TaskID, protocol.RecoveryNamespaceOwnership{Namespace: "target", UID: "owned-uid", TaskID: task.TaskID, Type: "drill", Created: true}); err != nil {
				t.Fatal(err)
			}
			if err := ledger.recordNamespaceOwnership(task.TaskID, protocol.RecoveryNamespaceOwnership{Namespace: "target-second", UID: "owned-uid", TaskID: task.TaskID, Type: "drill", Created: true}); err != nil {
				t.Fatal(err)
			}
			if err := ledger.recordNamespaceOwnership(task.TaskID, protocol.RecoveryNamespaceOwnership{Namespace: "preexisting", UID: "existing-uid", TaskID: task.TaskID, Type: "drill", Created: false}); err != nil {
				t.Fatal(err)
			}
			applier := &abortDrillApplier{failAt: failAt}
			client := &Client{ledger: ledger, applier: applier, restoreExec: executor.NewRestoreExecutor(executor.Config{AgentNamespace: "agent"})}
			err = client.stopTaskObjects(context.Background(), task)
			if (err != nil) != (failAt != "") {
				t.Fatalf("unexpected cleanup result: %v", err)
			}
			want := []string{"cancel", "restore", "namespace", "namespace"}
			for index, step := range applier.steps {
				if step != want[index] {
					t.Fatalf("wrong cleanup order: %v", applier.steps)
				}
			}
			if failAt != "" && applier.steps[len(applier.steps)-1] != failAt {
				t.Fatalf("cleanup continued after failure: %v", applier.steps)
			}
			applier.failAt = ""
			applier.steps = nil
			if err := client.stopTaskObjects(context.Background(), task); err != nil {
				t.Fatalf("retry failed: %v", err)
			}
			if len(applier.steps) != 4 {
				t.Fatalf("retry skipped cleanup: %v", applier.steps)
			}
		})
	}
}

type abortDrillReader struct {
	started chan struct{}
}

func (r abortDrillReader) GetManifestStatus(ctx context.Context, _ kube.AppliedObject) (kube.ManifestStatus, error) {
	close(r.started)
	<-ctx.Done()
	return kube.ManifestStatus{}, ctx.Err()
}

func (r abortDrillReader) GetNamespaceReadiness(ctx context.Context, _ string, _ kube.ReadinessExpectations) (kube.NamespaceReadiness, error) {
	close(r.started)
	<-ctx.Done()
	return kube.NamespaceReadiness{}, ctx.Err()
}

func TestAbortDrillDuringRestoreAndReadiness(t *testing.T) {
	for _, phase := range []string{"restore", "readiness"} {
		t.Run(phase, func(t *testing.T) {
			connections := make(chan *websocket.Conn, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil); err == nil {
					connections <- conn
				}
			}))
			defer server.Close()
			conn, _, err := websocket.DefaultDialer.Dial("ws"+server.URL[4:], nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			peer := <-connections
			defer peer.Close()
			_ = peer.SetReadDeadline(time.Now().Add(3 * time.Second))
			dir := t.TempDir()
			ledger, err := newTaskLedger(dir)
			if err != nil {
				t.Fatal(err)
			}
			outbox, err := newEventOutbox(dir)
			if err != nil {
				t.Fatal(err)
			}
			task := protocol.TaskDispatchPayload{TaskID: "drill-task", CommandID: "command", Type: "drill", Restore: &protocol.RestoreCommand{SourceNamespace: "source", TargetNamespace: "target", VeleroBackupName: "backup"}}
			if err := ledger.recordTask(task.TaskID, task.CommandID, "", task, taskLedgerObject{}); err != nil {
				t.Fatal(err)
			}
			if err := ledger.recordNamespaceOwnership(task.TaskID, protocol.RecoveryNamespaceOwnership{Namespace: "target", UID: "owned-uid", TaskID: task.TaskID, Type: "drill", Created: true}); err != nil {
				t.Fatal(err)
			}
			reader := abortDrillReader{started: make(chan struct{})}
			applier := &abortDrillApplier{}
			client := &Client{conn: conn, logger: slog.Default(), ledger: ledger, outbox: outbox, applier: applier, statusReader: reader, readiness: reader, restoreExec: executor.NewRestoreExecutor(executor.Config{AgentNamespace: "agent"})}
			object := kube.AppliedObject{Kind: "Restore", Namespace: "agent", Name: "drill-restore"}
			go client.runAbortableTask(task, func() {
				if phase == "readiness" {
					client.pollRestoredNamespaceReady(task, object, nil, "target", "restored")
				} else {
					client.pollVeleroStatusWithSuccess(task, object, nil, restoreStatusResult, func(map[string]any, string) {})
				}
			})
			select {
			case <-reader.started:
			case <-time.After(time.Second):
				t.Fatal("drill did not start polling")
			}
			client.executeTaskAbort(protocol.TaskDispatchPayload{TaskID: "abort", Type: "task-abort", TaskAbort: &task})
			if got := applier.steps; len(got) != 3 || got[0] != "cancel" || got[1] != "restore" || got[2] != "namespace" {
				t.Fatalf("unexpected cleanup steps: %v", got)
			}
			for {
				var message protocol.Message[map[string]any]
				if err := peer.ReadJSON(&message); err != nil {
					t.Fatal(err)
				}
				switch message.Type {
				case protocol.MessageAgentTaskFailed:
					t.Fatalf("unexpected failure: %+v", message.Payload)
				case protocol.MessageAgentTaskCompleted:
					if message.Payload["taskId"] != "abort" {
						t.Fatalf("unexpected completion: %+v", message.Payload)
					}
					return
				}
			}
		})
	}
}
