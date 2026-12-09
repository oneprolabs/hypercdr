package store

import (
	"encoding/json"
	"testing"
)

func TestClusterNodeInventoryDistinguishesEmptyAndUncollected(t *testing.T) {
	for _, tc := range []struct{ name, metadata, want string }{
		{"uncollected", `{}`, "null"},
		{"empty", `{"nodes":[]}`, "[]"},
		{"observed", `{"nodes":[{"name":"control","roles":"control-plane"},{"name":"worker","roles":"worker"}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cluster := Cluster{NodeCount: 1}
			applyClusterMetadata(&cluster, []byte(tc.metadata))
			raw, err := json.Marshal(cluster)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			if tc.want != "" && string(fields["nodes"]) != tc.want {
				t.Fatalf("nodes=%s, want %s", fields["nodes"], tc.want)
			}
			if tc.want == "" && len(cluster.Nodes) != 2 {
				t.Fatal("complete inventory lost")
			}
			if cluster.NodeCount != 1 {
				t.Fatal("subscription Worker count changed")
			}
		})
	}
}
