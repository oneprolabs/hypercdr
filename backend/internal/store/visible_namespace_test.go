package store

import (
	"testing"
	"time"
)

func TestVisibleNamespaceCountMatchesInventory(t *testing.T) {
	repo := newTestStore(t)
	for _, tc := range []struct {
		clusterType string
		namespaces  []string
		want        int
	}{
		{"native-kubernetes", []string{"hypercdr-agent", "openshift-adp", "kube-system", "hypercdr-agent-business"}, 3},
		{"openshift", []string{"hypercdr-agent", "openshift-adp", "kube-system"}, 1},
		{"huaweicloud-cce", []string{"hypercdr-agent"}, 0},
	} {
		t.Run(tc.clusterType, func(t *testing.T) {
			token, err := repo.CreateAgentToken(DefaultTenantID, "", tc.clusterType, time.Hour, tc.clusterType)
			if err != nil {
				t.Fatal(err)
			}
			cluster, _, err := repo.RegisterCluster(RegisterClusterInput{
				Token: token.Token, ClusterName: tc.clusterType, ClusterType: tc.clusterType,
			})
			if err != nil {
				t.Fatal(err)
			}
			apps := make([]Application, 0, len(tc.namespaces))
			for _, name := range tc.namespaces {
				apps = append(apps, Application{ID: NewPublicID(), Namespace: name, Name: name, Status: "Active"})
			}
			if _, _, err := repo.ApplyInventory(InventoryInput{
				ClusterID: cluster.ID, CollectedAt: time.Now().UTC(), Hash: cluster.ID,
				NamespaceCount: len(apps), Apps: apps,
			}); err != nil {
				t.Fatal(err)
			}
			items, err := repo.ListApplications(cluster.ID)
			if err != nil {
				t.Fatal(err)
			}
			visible := 0
			for _, app := range items {
				if !app.DRInternalNamespace {
					visible++
				}
			}
			clusters, err := repo.ListClusters()
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range clusters {
				if item.ID == cluster.ID {
					if len(items) != len(apps) || visible != tc.want || item.VisibleNamespaceCount == nil ||
						*item.VisibleNamespaceCount != visible || item.NamespaceCount != len(apps) {
						t.Fatalf("raw inventory=%d, raw namespace count=%d, visible inventory=%d, visible count=%v, expected %d visible",
							len(items), item.NamespaceCount, visible, item.VisibleNamespaceCount, tc.want)
					}
					return
				}
			}
			t.Fatal("cluster missing from list")
		})
	}
}
