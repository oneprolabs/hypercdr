package store

import (
	"context"
	"errors"
	"testing"
)

func TestStripeModeSwitchIsolatesEntitlementsAndHistory(t *testing.T) {
	repo := newTestStore(t)
	repo.EnableCommunityEntitlements()
	ctx := context.Background()
	snapshot := subscriptionFixture()
	if _, err := ApplyTenantSubscription(ctx, repo.db, snapshot); err != nil {
		t.Fatal(err)
	}
	if err := SwitchStripeMode(ctx, repo.db, "test", "live"); err != nil {
		t.Fatal(err)
	}
	if err := CheckStripeMode(ctx, repo.db, "test"); !errors.Is(err, ErrStripeModeMismatch) {
		t.Fatalf("old process accepted: %v", err)
	}
	current, err := ReadTenantSubscription(ctx, repo.db, snapshot.TenantID)
	if err != nil || current != nil {
		t.Fatalf("sandbox subscription leaked: %+v %v", current, err)
	}
	usage, err := ReadTenantLicenseUsage(ctx, repo.db, snapshot.TenantID)
	if err != nil || usage.Plan != "free" || usage.MaxWorkerNodes != 2 {
		t.Fatalf("sandbox entitlement leaked: %+v %v", usage, err)
	}
	if _, err := ApplyTenantSubscription(ctx, repo.db, snapshot); !errors.Is(err, ErrStripeModeMismatch) {
		t.Fatalf("stale test writer accepted: %v", err)
	}
	live := snapshot
	live.BillingMode = "live"
	live.CustomerID = "cus_live"
	live.SubscriptionID = "sub_live"
	live.Plan.MaxClusters = 12
	if _, err := ApplyTenantSubscription(ctx, repo.db, live); err != nil {
		t.Fatal(err)
	}
	usage, err = ReadTenantLicenseUsage(ctx, repo.db, snapshot.TenantID)
	if err != nil || usage.MaxWorkerNodes != 12 {
		t.Fatalf("live entitlement missing: %+v %v", usage, err)
	}
	if err := SwitchStripeMode(ctx, repo.db, "live", "test"); err != nil {
		t.Fatal(err)
	}
	current, err = ReadTenantSubscription(ctx, repo.db, snapshot.TenantID)
	if err != nil || current == nil || current.SubscriptionID != snapshot.SubscriptionID {
		t.Fatalf("sandbox history lost: %+v %v", current, err)
	}
	var count int
	if err := repo.db.QueryRow(`select count(*) from tenant_subscription_history where tenant_id=$1`, snapshot.TenantID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("history not preserved: %d %v", count, err)
	}
}

func TestStripeModeSwitchRequiresIdleBillingAndExplicitSource(t *testing.T) {
	repo := newTestStore(t)
	ctx := context.Background()
	connection, err := repo.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if _, err := connection.ExecContext(ctx, `select pg_advisory_lock_shared(hashtext('stripe-billing-mode'))`); err != nil {
		t.Fatal(err)
	}
	if err := SwitchStripeMode(ctx, repo.db, "test", "live"); err == nil {
		t.Fatal("mode changed during in-flight billing")
	}
	if _, err := connection.ExecContext(ctx, `select pg_advisory_unlock_shared(hashtext('stripe-billing-mode'))`); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{"", "live"}, {"test", "test"}, {"live", "test"}} {
		if err := SwitchStripeMode(ctx, repo.db, pair[0], pair[1]); err == nil {
			t.Fatalf("invalid switch accepted: %v", pair)
		}
	}
}
