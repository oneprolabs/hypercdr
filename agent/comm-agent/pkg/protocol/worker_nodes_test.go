package protocol

import "testing"

func TestWorkerNodeRole(t *testing.T) {
	for _, tc := range []struct {
		role string
		want bool
	}{
		{"", true}, {"<none>", true}, {"worker", true}, {"control-plane", false},
		{"master", false}, {"control-plane,worker", true}, {"worker,master", true},
		{"control-plane,etcd", false}, {"master,control-plane", false},
	} {
		t.Run(tc.role, func(t *testing.T) {
			if got := IsWorkerNodeRole(tc.role); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
