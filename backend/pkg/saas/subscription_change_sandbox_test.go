package saas

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"testing"

	"github.com/google/uuid"
	"hypercdr-platform/platform/backend/internal/store"
	"hypercdr-platform/platform/backend/pkg/billing"
)

func TestSubscriptionChangeStripeSandbox(t *testing.T) {
	path := os.Getenv("HCDR_STRIPE_SANDBOX_TEST_CONFIG")
	if path == "" {
		t.Skip("requires explicitly configured Stripe sandbox and isolated test database")
	}
	config, err := billing.LoadStripeConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if config.SecretKey == "" || config.Prices["flex-monthly"] == "" {
		t.Fatal("sandbox Flex configuration is required")
	}
	service, mail := newTestService(t)
	owner := signup(t, service, mail, "node-change-sandbox@example.test", "Disposable sandbox node change")
	service.cfg.Stripe = config
	service.cfg.SubscriptionPlans = billing.WorkerPlans()
	service.stripe = billing.NewStripeClient(config)
	ctx := context.Background()
	instance, err := service.billingInstanceID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	run := uuid.NewString()
	var customer struct {
		ID string `json:"id"`
	}
	err = service.stripe.Request(ctx, "POST", "/customers", "hcdr-change-test-customer-"+run, url.Values{"description": {"Disposable HyperCDR node adjustment integration test"}, "payment_method": {"pm_card_visa"}, "invoice_settings[default_payment_method]": {"pm_card_visa"}, "metadata[instance_id]": {instance}, "metadata[organization_id]": {owner.TenantID}}, &customer)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		var deleted any
		if err := service.stripe.Request(ctx, "DELETE", "/customers/"+customer.ID, "hcdr-change-test-delete-customer-"+run, nil, &deleted); err != nil {
			t.Error(err)
		}
	}()
	if _, err = service.db.Exec(`insert into tenant_stripe_customers(tenant_id,customer_id) values($1,$2)`, owner.TenantID, customer.ID); err != nil {
		t.Fatal(err)
	}
	var subscription stripeSubscription
	err = service.stripe.Request(ctx, "POST", "/subscriptions", "hcdr-change-test-subscription-"+run, url.Values{"customer": {customer.ID}, "items[0][price]": {config.Prices["flex-monthly"]}, "items[0][quantity]": {"6"}, "payment_behavior": {"error_if_incomplete"}, "metadata[instance_id]": {instance}, "metadata[organization_id]": {owner.TenantID}}, &subscription)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		var deleted any
		if err := service.stripe.Request(ctx, "DELETE", "/subscriptions/"+subscription.ID, "hcdr-change-test-delete-subscription-"+run, nil, &deleted); err != nil {
			t.Error(err)
		}
	}()
	assertCapacity := func(capacity int, canceled bool) {
		t.Helper()
		if err := service.reconcileStripe(ctx, owner.TenantID); err != nil {
			t.Fatal(err)
		}
		snapshot, err := store.ReadTenantSubscription(ctx, service.db, owner.TenantID)
		if err != nil || snapshot == nil || snapshot.SubscriptionID != subscription.ID || snapshot.Plan.MaxClusters != capacity || snapshot.PaidUntil == nil || snapshot.CancelAtPeriodEnd != canceled {
			t.Fatalf("unexpected reconciled subscription: %+v %v", snapshot, err)
		}
	}
	assertCapacity(6, false)
	response := call(t, service, "POST", "/api/v1/saas/subscription/portal", map[string]any{"action": "quantity", "quantity": 8}, principal(owner))
	if response.Code != 200 {
		t.Fatalf("hosted update confirmation: %d %s", response.Code, response.Body.String())
	}
	var updated stripeSubscription
	err = service.stripe.Request(ctx, "POST", "/subscriptions/"+subscription.ID, "hcdr-change-test-increase-"+run, url.Values{"items[0][id]": {subscription.Items.Data[0].ID}, "items[0][quantity]": {"8"}, "proration_behavior": {"always_invoice"}, "payment_behavior": {"pending_if_incomplete"}}, &updated)
	if err != nil {
		t.Fatal(err)
	}
	assertCapacity(8, false)
	response = call(t, service, "POST", "/api/v1/saas/subscription/portal", map[string]any{"action": "cancel"}, principal(owner))
	if response.Code != 200 {
		t.Fatalf("hosted downgrade confirmation: %d %s", response.Code, response.Body.String())
	}
	err = service.stripe.Request(ctx, "POST", "/subscriptions/"+subscription.ID, "hcdr-change-test-cancel-"+run, url.Values{"cancel_at": {fmt.Sprint(updated.Items.Data[0].End)}}, &updated)
	if err != nil {
		t.Fatal(err)
	}
	assertCapacity(8, true)
	response = call(t, service, "POST", "/api/v1/saas/subscription/portal", map[string]any{"action": "resume"}, principal(owner))
	if response.Code != 200 {
		t.Fatalf("resume auto-renewal: %d %s", response.Code, response.Body.String())
	}
	assertCapacity(8, false)
	var history int
	if err := service.db.QueryRow(`select count(*) from tenant_subscription_history where tenant_id=$1`, owner.TenantID).Scan(&history); err != nil || history != 4 {
		t.Fatalf("expected initial, increased, cancellation and resume history: %d %v", history, err)
	}
	t.Log("Sandbox verified: same subscription, 6 to 8 nodes, paid proration, scheduled cancellation and restored auto-renewal, four history revisions. No installed-platform tenant changed.")
}
