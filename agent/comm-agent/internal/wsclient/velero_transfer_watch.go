package wsclient

import (
	"time"

	"hypercdr-platform/agent/comm-agent/internal/kube"
)

const veleroTransferInactivity = 10 * time.Minute

type veleroTransferWatch struct {
	observedAt            time.Time
	phase                 string
	items, bytes, volumes int64
}

func (w *veleroTransferWatch) stalled(now time.Time, status kube.ManifestStatus, volume map[string]any, ready bool, threshold time.Duration) bool {
	switch status.Phase {
	case "InProgress", "WaitingForPluginOperations", "WaitingForPluginOperationsPartiallyFailed":
	default:
		w.observedAt = time.Time{}
		return false
	}
	items := int64(status.ItemsDone)
	bytes := int64FromAny(volume["bytesDone"])
	volumes := int64FromAny(volume["completedCount"])
	// Unavailable totals and initial provision/mount states do not prove a
	// transfer stalled. Start measuring only once a data or item counter
	// demonstrates active work with measurable items remaining.
	itemPending := status.Phase == "InProgress" && items > 0 && items < int64(status.ItemsTotal)
	volumePending := ready && volume["allTotalsKnown"] == true && bytes > 0 && volumes < int64FromAny(volume["itemCount"])
	if !itemPending && !volumePending {
		w.observedAt = time.Time{}
		return false
	}
	if w.observedAt.IsZero() || w.phase != status.Phase || items > w.items || bytes > w.bytes || volumes > w.volumes {
		w.observedAt = now
		w.phase = status.Phase
		w.items = max(w.items, items)
		w.bytes = max(w.bytes, bytes)
		w.volumes = max(w.volumes, volumes)
	}
	return now.Sub(w.observedAt) >= threshold
}
