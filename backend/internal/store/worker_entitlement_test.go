package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"hypercdr-platform/platform/backend/pkg/billing"
)

func TestWorkerEntitlementGraceAndUnlimited(t *testing.T) {
	repo := newTestStore(t)
	repo.EnableCommunityEntitlements()
	repo.EnableWorkerNodeEntitlements()
	owner := testAdmin(t, repo)
	ctx := context.Background()
	for index := 0; index < 2; index++ {
		_, plan := seedProtectionPlan(t, repo)
		if plan.TenantID != owner.TenantID {
			t.Fatalf("fixture tenant %s, expected %s", plan.TenantID, owner.TenantID)
		}
	}
	now := time.Now().UTC()
	if _, err := repo.db.ExecContext(ctx, `update clusters set node_count=case when id=(select id from clusters where tenant_id=$1 limit 1) then 1 else 0 end where tenant_id=$1`, owner.TenantID); err != nil {
		t.Fatal(err)
	}
	usage, err := ReadTenantLicenseUsage(ctx, repo.db, owner.TenantID)
	if err != nil || usage.MaxWorkerNodes != 2 || usage.WorkerNodesOverLimit || usage.WorkerNodes != 1 {
		t.Fatalf("one node should be free: %+v %v", usage, err)
	}
	if _, err := repo.db.ExecContext(ctx, `update clusters set node_count=1 where tenant_id=$1`, owner.TenantID); err != nil {
		t.Fatal(err)
	}
	usage, err = ReadTenantLicenseUsage(ctx, repo.db, owner.TenantID)
	if err != nil || usage.WorkerNodes != 2 || usage.WorkerNodesOverLimit {
		t.Fatalf("two-node free boundary: %+v %v", usage, err)
	}
	if _, err := repo.db.ExecContext(ctx, `update tenant_worker_entitlement_state set overage_started_at=$2 where tenant_id=$1`, owner.TenantID, now.Add(-31*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	boundary, err := repo.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer boundary.Rollback()
	for _, taskType := range []string{"backup", "drill", "restore", "takeover", "failback"} {
		if err := CheckWorkerTaskAdmission(ctx, boundary, owner.TenantID, taskType, now); err != nil {
			t.Fatalf("two-node Free admission denied: %s %v", taskType, err)
		}
	}
	if err := boundary.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.db.ExecContext(ctx, `update clusters set node_count=2 where id=(select id from clusters where tenant_id=$1 limit 1)`, owner.TenantID); err != nil {
		t.Fatal(err)
	}
	usage, err = ReadTenantLicenseUsage(ctx, repo.db, owner.TenantID)
	if err != nil || usage.WorkerNodes != 3 || !usage.WorkerNodesOverLimit {
		t.Fatalf("three nodes must exceed Free quota: %+v %v", usage, err)
	}
	if _, err := repo.db.ExecContext(ctx, `update clusters set node_count=3 where tenant_id=$1`, owner.TenantID); err != nil {
		t.Fatal(err)
	}
	admit := func(taskType string, at time.Time) error {
		tx, err := repo.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err := CheckWorkerTaskAdmission(ctx, tx, owner.TenantID, taskType, at); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err := admit("backup", now); err != nil {
		t.Fatalf("first overage must start grace: %v", err)
	}
	if err := admit("backup", now.Add(29*24*time.Hour)); err != nil {
		t.Fatalf("grace denied: %v", err)
	}
	if err := admit("backup", now.Add(31*24*time.Hour)); !errors.Is(err, ErrWorkerNodeCapacity) {
		t.Fatalf("expired grace allowed: %v", err)
	}
	if err := admit("drill", now.Add(31*24*time.Hour)); !errors.Is(err, ErrWorkerNodeCapacity) {
		t.Fatalf("expired grace allowed Drill: %v", err)
	}
	for _, taskType := range []string{"restore", "takeover", "failback"} {
		if err := admit(taskType, now.Add(29*24*time.Hour)); err != nil {
			t.Fatalf("recovery denied during grace: %s %v", taskType, err)
		}
		if err := admit(taskType, now.Add(31*24*time.Hour)); !errors.Is(err, ErrWorkerNodeCapacity) {
			t.Fatalf("expired grace allowed recovery: %s %v", taskType, err)
		}
	}
	for _, taskType := range []string{"protection-cleanup", "storage-sync", "schedule-sync", "cache-settings", "task-abort", "cluster-registration", "agent-upgrade", "velero-upgrade"} {
		if err := admit(taskType, now.Add(31*24*time.Hour)); err != nil {
			t.Fatalf("unrestricted operation blocked: %s %v", taskType, err)
		}
	}
	token, err := repo.CreateAgentToken(owner.TenantID, owner.ID, "over-quota registration", time.Hour)
	if err != nil {
		t.Fatalf("over-quota registration token rejected: %v", err)
	}
	if _, _, err := repo.RegisterCluster(RegisterClusterInput{Token: token.Token, ClusterName: "over-quota-extra"}); err != nil {
		t.Fatalf("over-quota registration rejected: %v", err)
	}
	snapshot := subscriptionFixture()
	snapshot.TenantID = owner.TenantID
	snapshot.Plan = billing.WorkerPlans()[2]
	if _, err := ApplyTenantSubscription(ctx, repo.db, snapshot); err != nil {
		t.Fatal(err)
	}
	if err := admit("backup", now); err != nil {
		t.Fatalf("Business must clear overage: %v", err)
	}
	usage, err = ReadTenantLicenseUsage(ctx, repo.db, owner.TenantID)
	if err != nil || !usage.Unlimited || usage.WorkerNodesOverLimit || usage.WorkerTasksBlocked || usage.WorkerOverageStartedAt != nil {
		t.Fatalf("unlimited usage: %+v %v", usage, err)
	}
	snapshot.Plan, err = billing.WorkerPlans()[0].WithQuantity(7)
	snapshot.Revision++
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyTenantSubscription(ctx, repo.db, snapshot); err != nil {
		t.Fatal(err)
	}
	usage, err = ReadTenantLicenseUsage(ctx, repo.db, owner.TenantID)
	if err != nil || usage.MaxWorkerNodes != 7 || usage.WorkerNodes != 6 || usage.WorkerNodesOverLimit {
		t.Fatalf("Flex quota: %+v %v", usage, err)
	}
	if _, err := repo.db.ExecContext(ctx, `update tenant_subscriptions set period_start=$2,period_end=$3,paid_until=$3 where tenant_id=$1`, owner.TenantID, now.Add(24*time.Hour), now.Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.db.ExecContext(ctx, `update tenant_worker_entitlement_state set overage_started_at=$2 where tenant_id=$1`, owner.TenantID, now.Add(-31*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := admit("backup", now); !errors.Is(err, ErrWorkerNodeCapacity) {
		t.Fatalf("future subscription must not grant capacity: %v", err)
	}
}

func TestProtectedWorkerQuotaLifecycleAndConcurrency(t *testing.T) {
	repo := newTestStore(t)
	repo.EnableCommunityEntitlements()
	repo.EnableWorkerNodeEntitlements()
	ctx := context.Background()

	first, firstApp := seedPlanApplication(t, repo)
	second, secondApp := seedPlanApplication(t, repo)
	if _, err := repo.db.Exec("update clusters set node_count=2 where id in ($1,$2)", first.ID, second.ID); err != nil {
		t.Fatal(err)
	}
	wantUsage := func(want int) {
		t.Helper()
		usage, err := ReadTenantLicenseUsage(ctx, repo.db, DefaultTenantID)
		if err != nil || usage.WorkerNodes != want {
			t.Fatalf("worker usage %+v error %v, expected %d", usage, err, want)
		}
	}
	wantUsage(0)
	quota, err := repo.ProtectionWorkerQuota(ctx, DefaultTenantID, first.ID)
	if err != nil || quota["addedWorkers"] != 2 || quota["remainingWorkers"] != 2 || quota["allowed"] != true {
		t.Fatalf("first protection preview: %+v %v", quota, err)
	}

	type result struct {
		plan ProtectionPlan
		err  error
	}
	inputs := []ProtectionPlanInput{
		{SourceClusterID: first.ID, AppID: firstApp.ID, TargetClusterID: second.ID},
		{SourceClusterID: second.ID, AppID: secondApp.ID, TargetClusterID: first.ID},
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for _, input := range inputs {
		go func() {
			<-start
			plan, err := repo.CreateProtectionPlan(input)
			results <- result{plan, err}
		}()
	}
	close(start)
	var winner ProtectionPlan
	rejected := 0
	for range inputs {
		out := <-results
		switch {
		case out.err == nil:
			winner = out.plan
		case errors.Is(out.err, ErrWorkerNodeCapacity):
			rejected++
		default:
			t.Fatal(out.err)
		}
	}
	if winner.ID == "" || rejected != 1 {
		t.Fatalf("expected one save and one quota rejection, got %q and %d", winner.ID, rejected)
	}
	wantUsage(2)
	quota, err = repo.ProtectionWorkerQuota(ctx, DefaultTenantID, winner.TargetClusterID)
	if err != nil || quota["protected"] != false || quota["shortfall"] != 2 || quota["allowed"] != false {
		t.Fatalf("target-only preview: %+v %v", quota, err)
	}
	checkLabels := func(sourceProtected, targetReferenced bool) {
		t.Helper()
		records, err := repo.ListClusters()
		if err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, cluster := range records {
			if cluster.ID == winner.SourceClusterID {
				found++
				if cluster.Protected != sourceProtected || cluster.RecoveryTarget {
					t.Fatalf("source labels: %+v", cluster)
				}
			}
			if cluster.ID == winner.TargetClusterID {
				found++
				if cluster.Protected || cluster.RecoveryTarget != targetReferenced {
					t.Fatalf("target labels: %+v", cluster)
				}
			}
		}
		if found != 2 {
			t.Fatalf("expected both clusters, found %d", found)
		}
	}
	checkLabels(true, true)
	if _, _, err := repo.ApplyInventory(InventoryInput{ClusterID: winner.SourceClusterID, NodeCount: 2, Apps: []Application{{Namespace: "demo", Name: "demo"}, {Namespace: "second", Name: "second"}}}); err != nil {
		t.Fatal(err)
	}
	apps, err := repo.ListApplications(winner.SourceClusterID)
	if err != nil {
		t.Fatal(err)
	}
	var additional ProtectionPlan
	for _, app := range apps {
		if app.Namespace == "second" {
			additional, err = repo.CreateProtectionPlan(ProtectionPlanInput{SourceClusterID: winner.SourceClusterID, AppID: app.ID, TargetClusterID: winner.SourceClusterID})
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if additional.ID == "" {
		t.Fatal("second protection missing")
	}
	wantUsage(2)
	if _, ok, err := repo.DeleteProtectionPlan(additional.ID); err != nil || !ok {
		t.Fatalf("delete second: %v %v", ok, err)
	}
	wantUsage(2)
	checkLabels(true, true)
	if _, ok, err := repo.DeleteProtectionPlan(winner.ID); err != nil || !ok {
		t.Fatalf("delete last: %v %v", ok, err)
	}
	wantUsage(0)
	checkLabels(false, false)
}
