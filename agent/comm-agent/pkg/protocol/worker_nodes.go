package protocol

import "strings"

// IsWorkerNodeRole excludes dedicated control planes. Explicit worker roles
// count even when combined with control-plane/master. Scheduling state does
// not change subscription usage.
func IsWorkerNodeRole(role string) bool {
	controlPlane := false
	for _, part := range strings.Split(role, ",") {
		switch strings.TrimSpace(part) {
		case "worker":
			return true
		case "control-plane", "master":
			controlPlane = true
		}
	}
	return !controlPlane
}
