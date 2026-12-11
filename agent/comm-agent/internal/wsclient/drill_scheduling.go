package wsclient

import (
	"fmt"
	"strings"
	"time"

	"hypercdr-platform/agent/comm-agent/internal/kube"
)

const drillSchedulingConflictGrace = time.Minute

func observeDrillSchedulingBlockers(objects []kube.ReadinessObject, previous map[string]time.Time, now time.Time) (map[string]time.Time, string) {
	current := make(map[string]time.Time)
	for _, object := range objects {
		if object.Kind != "Pod" || object.UID == "" || object.Reason != "Unschedulable" {
			continue
		}
		message := strings.ToLower(object.Message)
		if !strings.Contains(message, "didn't match pod anti-affinity rules") &&
			!strings.Contains(message, "had untolerated taint") {
			continue
		}
		key := object.UID + "/" + object.Message
		since := previous[key]
		if since.IsZero() {
			since = now
		}
		current[key] = since
		if now.Sub(since) >= drillSchedulingConflictGrace {
			return current, fmt.Sprintf("%s/%s cannot be scheduled: %s", object.Namespace, object.Name, object.Message)
		}
	}
	return current, ""
}
