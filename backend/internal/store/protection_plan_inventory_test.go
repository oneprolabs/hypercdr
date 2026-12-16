package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestProtectionPlanSaveDuringInventoryRefresh(t *testing.T) {
	repo := newTestStore(t)
	cluster, app := seedPlanApplication(t, repo)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Pause the real inventory write after it locks the cluster, before it
	// reaches the application upsert. This makes the lock order observable.
	if _, err := repo.db.ExecContext(ctx, `
		create function pause_test_inventory() returns trigger language plpgsql as $$
		begin
			perform pg_advisory_xact_lock(67001);
			return new;
		end;
		$$;
		create trigger pause_test_inventory before update on clusters
		for each row execute function pause_test_inventory()
	`); err != nil {
		t.Fatal(err)
	}
	gate, err := repo.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback()
	if _, err := gate.ExecContext(ctx, `select pg_advisory_xact_lock(67001)`); err != nil {
		t.Fatal(err)
	}

	waitForLock := func(queryPart string, advisory bool) {
		t.Helper()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			var waiting bool
			if err := repo.db.QueryRowContext(ctx, `
				select exists (
					select from pg_stat_activity
					where datname = current_database() and pid <> pg_backend_pid()
					  and wait_event_type = 'Lock' and (wait_event = 'advisory') = $2
					  and query like '%' || $1 || '%'
				)
			`, queryPart, advisory).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting {
				return
			}
			select {
			case <-ticker.C:
			case <-ctx.Done():
				t.Fatalf("did not observe transaction waiting in %s", queryPart)
			}
		}
	}

	inventoryDone := make(chan error, 1)
	go func() {
		_, _, err := repo.ApplyInventory(InventoryInput{
			ClusterID: cluster.ID, CollectedAt: time.Now().UTC(), NamespaceCount: 1,
			Apps: []Application{{Namespace: app.Namespace, Name: app.Name, Status: "active", WorkloadCount: 3}},
		})
		inventoryDone <- err
	}()
	waitForLock("update clusters", true)

	input := ProtectionPlanInput{
		SourceClusterID: cluster.ID, AppID: app.ID,
		DataProtection: DataProtectionSettings{
			Mode: "live-filesystem", RiskAcknowledgement: LiveFilesystemRiskAcknowledgement,
			RiskAcceptance: &DataProtectionRiskAcceptance{ActorID: "test-operator", AcceptedAt: time.Now().UTC()},
		},
	}
	saveDone := make(chan error, 1)
	go func() {
		_, err := repo.CreateProtectionPlan(input)
		saveDone <- err
	}()
	waitForLock("protection_plan", false)
	if err := gate.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, result := range []struct {
		name string
		done <-chan error
	}{{"plan save", saveDone}, {"inventory refresh", inventoryDone}} {
		select {
		case err := <-result.done:
			if err != nil {
				t.Errorf("%s: %v", result.name, err)
			}
		case <-ctx.Done():
			t.Fatalf("%s did not finish", result.name)
		}
	}
	_, err = repo.CreateProtectionPlan(input)
	var duplicate *ApplicationAlreadyProtectedError
	if !errors.As(err, &duplicate) {
		t.Fatalf("expected duplicate plan to be rejected, got %v", err)
	}
}
