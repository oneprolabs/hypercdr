package httpserver

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"hypercdr-platform/platform/backend/internal/protocol"
)

func TestSnapshotStatusEndpointExpiresAndCorrelatesResults(t *testing.T) {
	r := &Router{inventory: map[string]inventoryRequestStatus{}}
	read := func(id string) inventoryRequestStatus {
		t.Helper()
		req := httptest.NewRequest("GET", "/", nil)
		req.SetPathValue("id", "cluster")
		req.SetPathValue("requestId", id)
		res := httptest.NewRecorder()
		r.getClusterInventoryRequest(res, req)
		if res.Code != 200 {
			t.Fatalf("status: %d %s", res.Code, res.Body.String())
		}
		var result inventoryRequestStatus
		if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	r.setInventoryRequestStatus(inventoryRequestStatus{ClusterID: "cluster", RequestID: "expired", Scope: "capabilities", Namespace: "app", Status: "succeeded", CompletedAt: time.Now().Add(-3 * time.Minute), SnapshotCheck: snapshotCheckFromReport("app", snapshotTestReport("expired"))})
	if got := read("expired"); got.SnapshotCheck.Status != "error" || len(got.SnapshotCheck.Volumes) != 0 {
		t.Fatalf("stale result exposed: %+v", got)
	}
	r.setInventoryRequestStatus(inventoryRequestStatus{ClusterID: "cluster", RequestID: "timeout", Scope: "capabilities", Namespace: "app", Status: "pending", CreatedAt: time.Now().Add(-2 * time.Minute)})
	if got := read("timeout"); got.Status != "timeout" {
		t.Fatalf("unbounded wait: %+v", got)
	}
	r.completeInventoryRequest("cluster", snapshotTestReport("timeout"))
	if got := read("timeout"); got.Status != "timeout" || got.SnapshotCheck != nil {
		t.Fatalf("late success replaced timeout: %+v", got)
	}
}

func snapshotTestReport(id string) protocol.InventoryReportPayload {
	return protocol.InventoryReportPayload{RequestID: id, Scope: "capabilities", Namespace: "app", Capabilities: []protocol.NamedCapabilityInventory{
		{Type: "CSISnapshotNamespaceInventory", Name: "app", Fields: map[string]string{"namespace": "app", "complete": "true", "volumeCount": "1"}},
		{Type: "CSISnapshotVolumePrerequisite", Name: "data", Fields: map[string]string{"namespace": "app", "uid": "pvc-1", "status": "configured"}},
	}}
}

func TestSnapshotDetectionUsesRequestCompletionNotAgentClock(t *testing.T) {
	for _, offset := range []time.Duration{-24 * time.Hour, 0, 24 * time.Hour} {
		r := &Router{inventory: map[string]inventoryRequestStatus{}}
		r.setInventoryRequestStatus(inventoryRequestStatus{ClusterID: "cluster", RequestID: "request", Scope: "capabilities", Namespace: "app", Status: "pending", CreatedAt: time.Now().UTC()})
		payload := snapshotTestReport("request")
		payload.CollectedAt = time.Now().Add(offset)
		for i := range payload.Capabilities {
			payload.Capabilities[i].Fields["collectedAt"] = payload.CollectedAt.Format(time.RFC3339Nano)
		}
		r.completeInventoryRequest("cluster", payload)
		status, _ := r.getInventoryRequestStatus("cluster", "request")
		if got := snapshotCheckAt(status, time.Now()); got == nil || got.Status != "configured" {
			t.Fatalf("offset %s: %+v", offset, got)
		}
		if got := snapshotCheckAt(status, status.CompletedAt.Add(2*time.Minute+time.Nanosecond)); got.Status != "error" {
			t.Fatalf("old result accepted: %+v", got)
		}
		// Duplicate or late reports cannot replace a completed result.
		payload.Capabilities[1].Fields["status"] = "unsupported"
		r.completeInventoryRequest("cluster", payload)
		later, _ := r.getInventoryRequestStatus("cluster", "request")
		if later.SnapshotCheck.Status != "configured" || later.CompletedAt != status.CompletedAt {
			t.Fatal("late report replaced completed check")
		}
	}
}

func TestSnapshotDetectionValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*protocol.InventoryReportPayload)
		want   string
	}{
		{"supported", func(*protocol.InventoryReportPayload) {}, "configured"},
		{"unsupported", func(p *protocol.InventoryReportPayload) { p.Capabilities[1].Fields["status"] = "unsupported" }, "unsupported"},
		{"read failure", func(p *protocol.InventoryReportPayload) { p.Capabilities[1].Fields["status"] = "error" }, "error"},
		{"wrong namespace", func(p *protocol.InventoryReportPayload) { p.Namespace = "other" }, "error"},
		{"wrong scope", func(p *protocol.InventoryReportPayload) { p.Scope = "summary" }, "error"},
		{"missing marker", func(p *protocol.InventoryReportPayload) { p.Capabilities = p.Capabilities[1:] }, "error"},
		{"incomplete", func(p *protocol.InventoryReportPayload) { p.Capabilities[0].Fields["complete"] = "false" }, "error"},
		{"count mismatch", func(p *protocol.InventoryReportPayload) { p.Capabilities[0].Fields["volumeCount"] = "2" }, "error"},
		{"missing uid", func(p *protocol.InventoryReportPayload) { delete(p.Capabilities[1].Fields, "uid") }, "error"},
		{"duplicate", func(p *protocol.InventoryReportPayload) {
			p.Capabilities = append(p.Capabilities, p.Capabilities[1])
			p.Capabilities[0].Fields["volumeCount"] = "2"
		}, "error"},
		{"no pvc", func(p *protocol.InventoryReportPayload) {
			p.Capabilities = p.Capabilities[:1]
			p.Capabilities[0].Fields["volumeCount"] = "0"
		}, "configured"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := snapshotTestReport("request")
			tc.mutate(&p)
			if got := snapshotCheckFromReport("app", p); got.Status != tc.want {
				t.Fatalf("got %+v want %s", got, tc.want)
			}
		})
	}
}

func TestSnapshotConcurrentRequestsAndRetryRemainIndependent(t *testing.T) {
	r := &Router{inventory: map[string]inventoryRequestStatus{}}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		id := fmt.Sprint(i)
		r.setInventoryRequestStatus(inventoryRequestStatus{ClusterID: "cluster", RequestID: id, Scope: "capabilities", Namespace: "app", Status: "pending", CreatedAt: time.Now()})
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := snapshotTestReport(id)
			if id == "1" {
				p.Capabilities[1].Fields["status"] = "unsupported"
			}
			r.completeInventoryRequest("cluster", p)
		}()
	}
	wg.Wait()
	for i := 0; i < 20; i++ {
		s, _ := r.getInventoryRequestStatus("cluster", fmt.Sprint(i))
		want := "configured"
		if i == 1 {
			want = "unsupported"
		}
		if s.SnapshotCheck.Status != want {
			t.Fatalf("request %d: %+v", i, s)
		}
	}
	r.setInventoryRequestStatus(inventoryRequestStatus{ClusterID: "cluster", RequestID: "failed", Scope: "capabilities", Namespace: "app", Status: "timeout"})
	r.completeInventoryRequest("cluster", snapshotTestReport("failed"))
	s, _ := r.getInventoryRequestStatus("cluster", "failed")
	if s.Status != "timeout" || s.SnapshotCheck != nil {
		t.Fatal("late report revived timed out request")
	}
	r.setInventoryRequestStatus(inventoryRequestStatus{ClusterID: "cluster", RequestID: "retry", Scope: "capabilities", Namespace: "app", Status: "pending"})
	r.completeInventoryRequest("cluster", snapshotTestReport("retry"))
	s, _ = r.getInventoryRequestStatus("cluster", "retry")
	if s.SnapshotCheck.Status != "configured" {
		t.Fatal("retry failed")
	}
}
