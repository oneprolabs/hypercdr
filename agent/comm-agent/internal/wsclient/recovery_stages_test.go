package wsclient

import (
	"errors"
	"hypercdr-platform/agent/comm-agent/internal/kube"
	"strings"
	"testing"
	"time"

	"hypercdr-platform/agent/comm-agent/pkg/protocol"
)

func TestRestoreSubmitErrorCodeIdentifiesStaleCleanupTimeout(t *testing.T) {
	got := restoreSubmitErrorCode(errors.New("timed out waiting for stale restore state to be deleted"))
	if got != "RESTORE_STALE_STATE_CLEANUP_TIMEOUT" {
		t.Fatalf("restoreSubmitErrorCode() = %q", got)
	}
	if got := restoreSubmitErrorCode(errors.New("admission rejected restore")); got != "RESTORE_SUBMIT_FAILED" {
		t.Fatalf("generic restore error code = %q", got)
	}
}

func TestWithRecoveryStagesMarksReadinessFailureWithoutRegressingRestore(t *testing.T) {
	task := protocol.TaskDispatchPayload{Type: "drill"}
	payload := withRecoveryStages(task, map[string]any{}, 0, "failed", "RESTORE_WORKLOAD_IMAGE_PULL_FAILED", "image pull failed")
	stages, ok := payload["recoveryStages"].([]map[string]any)
	if !ok || len(stages) != 6 {
		t.Fatalf("recoveryStages = %#v, want six stage snapshots", payload["recoveryStages"])
	}
	want := map[string]string{
		"preparing_restore": "succeeded", "restoring_resources": "succeeded",
		"restoring_data": "succeeded", "waiting_for_workloads": "failed",
		"application_validation": "pending", "finalizing_drill": "pending",
	}
	for _, stage := range stages {
		id, _ := stage["id"].(string)
		if got := stage["status"]; got != want[id] {
			t.Errorf("stage %s status = %v, want %s", id, got, want[id])
		}
	}
}

func TestWithRecoveryStagesClassifiesWorkloadVolumeMountFailureAsReadiness(t *testing.T) {
	task := protocol.TaskDispatchPayload{Type: "drill"}
	payload := withRecoveryStages(task, map[string]any{}, 0, "failed", "RESTORE_WORKLOAD_VOLUME_MOUNT_FAILED", "mount failed")
	stages := payload["recoveryStages"].([]map[string]any)
	for _, stage := range stages {
		if stage["id"] == "restoring_data" && stage["status"] != "succeeded" {
			t.Fatalf("restoring_data status = %v, want succeeded", stage["status"])
		}
		if stage["id"] == "waiting_for_workloads" && stage["status"] != "failed" {
			t.Fatalf("waiting_for_workloads status = %v, want failed", stage["status"])
		}
	}
}

func TestWithRecoveryStagesClassifiesVolumeDataPathFailures(t *testing.T) {
	for _, code := range []string{"RESTORE_VOLUME_FILESYSTEM_READ_ONLY", "RESTORE_VOLUME_DATA_PATH_FAILED", "RESTORE_VOLUME_PROGRESS_STALLED", "RESTORE_VELERO_STALLED"} {
		payload := withRecoveryStages(protocol.TaskDispatchPayload{Type: "drill"}, nil, 74, "failed", code, "restore failed")
		stages := payload["recoveryStages"].([]map[string]any)
		want := map[string]string{"preparing_restore": "succeeded", "restoring_resources": "succeeded", "restoring_data": "failed"}
		for _, stage := range stages {
			id := stage["id"].(string)
			if expected, ok := want[id]; ok && stage["status"] != expected {
				t.Errorf("code %s stage %s = %v, want %s", code, id, stage["status"], expected)
			}
		}
	}
}

func TestWithRecoveryStagesMarksSuccessfulRecovery(t *testing.T) {
	task := protocol.TaskDispatchPayload{Type: "restore"}
	payload := withRecoveryStages(task, nil, 100, "succeeded", "", "complete")
	stages := payload["recoveryStages"].([]map[string]any)
	for _, stage := range stages {
		want := "succeeded"
		if stage["id"] == "application_validation" {
			want = "skipped"
		}
		if stage["status"] != want {
			t.Errorf("stage %v status = %v, want %s", stage["id"], stage["status"], want)
		}
	}
}

func TestWithRecoveryStagesKeepsReadinessRunningAfterDataCompletes(t *testing.T) {
	task := protocol.TaskDispatchPayload{Type: "drill", Restore: &protocol.RestoreCommand{WaitForWorkloads: true, RunValidation: true}}
	payload := withRecoveryStages(task, map[string]any{"readinessStage": "started"}, 95, "running", "", "waiting for workloads")
	stages := payload["recoveryStages"].([]map[string]any)
	statuses := map[string]string{}
	for _, stage := range stages {
		statuses[stage["id"].(string)] = stage["status"].(string)
	}
	if statuses["restoring_data"] != "succeeded" || statuses["waiting_for_workloads"] != "running" {
		t.Fatalf("unexpected recovery stages: %#v", statuses)
	}
}

func TestWithRecoveryStagesMarksPersistentDataNotApplicableFromCatalog(t *testing.T) {
	task := protocol.TaskDispatchPayload{Type: "drill", Restore: &protocol.RestoreCommand{ContentCatalogLoaded: true, PersistentDataExpected: false, WaitForWorkloads: true}}
	payload := withRecoveryStages(task, nil, 100, "succeeded", "", "complete")
	stages := payload["recoveryStages"].([]map[string]any)
	for _, stage := range stages {
		if stage["id"] == "restoring_data" && stage["status"] != "not_applicable" {
			t.Fatalf("restoring_data status = %v, want not_applicable", stage["status"])
		}
	}
}

func TestWithRecoveryStagesLeavesBackupPayloadUnchanged(t *testing.T) {
	task := protocol.TaskDispatchPayload{Type: "backup"}
	payload := map[string]any{"kind": "Backup"}
	if got := withRecoveryStages(task, payload, 20, "running", "", ""); got["recoveryStages"] != nil {
		t.Fatalf("backup unexpectedly received recovery stages: %#v", got)
	}
}

func TestRestoreVolumeFailureDetailsPreservesStartTimeout(t *testing.T) {
	code, message := restoreVolumeFailureDetails(map[string]any{"items": []map[string]any{{
		"errorCode": "RESTORE_VOLUME_START_TIMEOUT",
		"message":   "pod volume restore pvr-a did not start within 10m0s",
	}}})
	if code != "RESTORE_VOLUME_START_TIMEOUT" || message != "pod volume restore pvr-a did not start within 10m0s" {
		t.Fatalf("got (%q, %q)", code, message)
	}
}

func TestRestoreVolumeFailureDetailsClassifiesDataPathErrors(t *testing.T) {
	for _, scenario := range []struct {
		message string
		code    string
	}{
		{"Kopia restore: open /target/file: read-only file system", "RESTORE_VOLUME_FILESYSTEM_READ_ONLY"},
		{"Kopia restore: input/output error", "RESTORE_VOLUME_DATA_PATH_FAILED"},
	} {
		code, message := restoreVolumeFailureDetails(map[string]any{"items": []map[string]any{
			{"phase": "Completed", "message": "completed successfully", "errorCode": ""},
			{"phase": "Failed", "message": scenario.message, "errorCode": ""},
		}})
		if code != scenario.code || message != scenario.message {
			t.Fatalf("got (%q, %q), want (%q, %q)", code, message, scenario.code, scenario.message)
		}
	}
}

func TestRestoreVolumeFailureDetailsPreservesCanceledEvidence(t *testing.T) {
	code, message := restoreVolumeFailureDetails(map[string]any{"items": []map[string]any{
		{"phase": "Completed", "message": "completed successfully"},
		{"phase": "Canceled", "message": "Cancel datadownload because the exposing pod is in abnormal status", "namespace": "demo-nextcloud", "volume": "postgres-data", "pod": "restore-a", "node": "node-a", "diagnostics": []string{"DetachedUnexpectedly: engine dead unexpectedly"}},
	}})
	if code != "RESTORE_VOLUME_EXPOSING_POD_FAILED" {
		t.Fatalf("code = %q", code)
	}
	for _, evidence := range []string{"demo-nextcloud", "postgres-data", "restore-a", "node-a", "DetachedUnexpectedly"} {
		if !strings.Contains(message, evidence) {
			t.Fatalf("missing %q in %q", evidence, message)
		}
	}
}

func TestRestorePreparationErrorFailsPollingWithoutPretendingCancellation(t *testing.T) {
	payload := map[string]any{"failedCount": int64(0), "items": []map[string]any{{"phase": "Accepted", "errorCode": "RESTORE_TEMPORARY_VOLUME_UNAVAILABLE", "message": "insufficient storage", "node": "target-node"}}}
	if !restorePreparationFailed(payload) {
		t.Fatal("preparation rejection did not stop polling")
	}
	code, message := restoreVolumeFailureDetails(payload)
	if code != "RESTORE_TEMPORARY_VOLUME_UNAVAILABLE" || !strings.Contains(message, "insufficient storage") || !strings.Contains(message, "target-node") {
		t.Fatalf("lost storage diagnostics: %s %s", code, message)
	}
	if restorePreparationFailed(map[string]any{"items": []map[string]any{{"phase": "Accepted"}}}) {
		t.Fatal("ordinary preparation was failed")
	}
	done, _, _, waiting, _ := restoreStatusResult(kube.ManifestStatus{Phase: "WaitingForPluginOperations"}, time.Second)
	if done || strings.Contains(waiting, "to start") {
		t.Fatalf("plugin wait misrepresented: %s", waiting)
	}
}

func TestRestoreVolumeEvidenceSurvivesTemporaryResourceCleanup(t *testing.T) {
	previous := kube.VolumeProgressItem{Kind: "DataDownload", Name: "download-a", Node: "node-a", Diagnostics: []string{"Pod Failed", "DetachedUnexpectedly"}}
	progress := kube.VolumeProgress{Items: []kube.VolumeProgressItem{{Kind: "DataDownload", Name: "download-a", Phase: "Canceled", Diagnostics: []string{"Pod Failed"}}}}
	preserved := preserveRestoreVolumeEvidence(&progress, []volumeProgressSample{{volumeEvidence: map[string]kube.VolumeProgressItem{"download-a": previous}}})
	if progress.Items[0].Node != "node-a" || len(progress.Items[0].Diagnostics) != 2 || len(preserved["download-a"].Diagnostics) != 2 {
		t.Fatalf("lost evidence after cleanup: %#v", progress.Items[0])
	}
}

func TestRecoveryStagesIgnoreWeightedPercentAndMissingMarkers(t *testing.T) {
	for _, progress := range []int{2, 90, 95, 100} {
		p := withRecoveryStages(protocol.TaskDispatchPayload{Type: "drill"}, map[string]any{"restoreCache": map[string]any{"usable": true}}, progress, "running", "", "")
		want := []string{"running", "pending", "pending", "pending", "pending", "pending"}
		for i, stage := range p["recoveryStages"].([]map[string]any) {
			if stage["status"] != want[i] {
				t.Fatalf("percent %d stage %v = %v", progress, stage["id"], stage["status"])
			}
		}
	}
}
func TestRecoveryDataRequiresCompletedVolumes(t *testing.T) {
	p := map[string]any{"status": map[string]any{"phase": "InProgress", "raw": map[string]any{"progress": map[string]any{"totalItems": 23, "itemsRestored": 23}}}, "volumeProgress": map[string]any{"itemCount": 2, "completedCount": 0, "allTotalsKnown": true, "bytesDone": 950, "totalBytes": 1000}}
	stages := withRecoveryStages(protocol.TaskDispatchPayload{Type: "drill"}, p, 95, "running", "", "")["recoveryStages"].([]map[string]any)
	if stages[1]["status"] != "succeeded" || stages[2]["status"] != "running" {
		t.Fatalf("stages %#v", stages)
	}
	if got := recoveryTransferPercent(p); got != 95 {
		t.Fatalf("percent %d", got)
	}
	p["volumeProgress"].(map[string]any)["completedCount"] = 2
	if !recoveryDataComplete(p) {
		t.Fatal("completed volumes not detected")
	}
}

func TestRestoreStatusDoesNotInventProgress(t *testing.T) {
	for _, phase := range []string{"New", "InProgress", "Finalizing", "Completed", "Failed", "Unknown"} {
		_, _, progress, _, _ := restoreStatusResult(kube.ManifestStatus{Phase: phase}, time.Hour)
		if progress != 0 {
			t.Fatalf("phase %s fabricated progress %d", phase, progress)
		}
	}
}

func TestRecoveryTransferPercentUsesOnlyKnownBytes(t *testing.T) {
	for _, tc := range []struct {
		volume map[string]any
		want   int
	}{
		{map[string]any{"allTotalsKnown": true, "totalBytes": 100, "bytesDone": 0}, 0},
		{map[string]any{"allTotalsKnown": true, "totalBytes": 100, "bytesDone": 47}, 47},
		{map[string]any{"allTotalsKnown": false, "totalBytes": 100, "bytesDone": 47}, 0},
		{map[string]any{"allTotalsKnown": true, "totalBytes": 100, "bytesDone": 100}, 100},
	} {
		if got := recoveryTransferPercent(map[string]any{"volumeProgress": tc.volume}); got != tc.want {
			t.Fatalf("got %d want %d", got, tc.want)
		}
	}
}
