package wsclient

import (
	"testing"
	"time"

	"hypercdr-platform/agent/comm-agent/internal/kube"
	"hypercdr-platform/agent/comm-agent/pkg/protocol"
)

func TestTransferWatchObservesCountersRatherThanElapsedTime(t *testing.T) {
	start := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	threshold := 10 * time.Minute
	status := kube.ManifestStatus{Phase: "InProgress"}
	volume := map[string]any{"allTotalsKnown": true, "itemCount": 1}
	var watch veleroTransferWatch
	if watch.stalled(start.Add(time.Hour), status, volume, true, threshold) {
		t.Fatal("unknown initial transfer was classified as stalled")
	}
	for sample := 1; sample <= 8; sample++ {
		volume["bytesDone"] = sample
		if watch.stalled(start.Add(time.Duration(sample)*9*time.Minute), status, volume, true, threshold) {
			t.Fatalf("advancing transfer stopped at sample %d", sample)
		}
	}
	last := start.Add(72 * time.Minute)
	if watch.stalled(last.Add(threshold-time.Second), status, volume, true, threshold) ||
		!watch.stalled(last.Add(threshold), status, volume, true, threshold) {
		t.Fatal("stagnant counters should fail only after the inactivity threshold")
	}
	if watch.stalled(last.Add(2*threshold), status, nil, false, threshold) {
		t.Fatal("unobservable progress should not be classified as stalled")
	}
	status.Phase = "WaitingForPluginOperations"
	if watch.stalled(last.Add(3*threshold), status, volume, true, threshold) {
		t.Fatal("a new measured phase needs a fresh inactivity window")
	}
}

func TestVolumeAndCleanupTasksHaveNoImplicitDeadline(t *testing.T) {
	for _, kind := range []string{"backup", "restore", "drill", "takeover", "protection-cleanup", "retention-cleanup"} {
		if got := taskExecutionDeadline(protocol.TaskDispatchPayload{Type: kind}); !got.IsZero() {
			t.Errorf("%s unexpectedly received deadline %s", kind, got)
		}
	}
}
