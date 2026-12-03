package saas

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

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
	if config.Live() || config.SecretKey == "" || config.Prices["flex-monthly"] == "" {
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
	var clock struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err = service.stripe.Request(ctx, "POST", "/test_helpers/test_clocks", "hcdr-change-clock-"+run, url.Values{"frozen_time": {fmt.Sprint(time.Now().Unix())}, "name": {"HyperCDR disposable reduction renewal test"}}, &clock); err != nil {
		t.Fatal(err)
	}
	defer func() {
		var deleted any
		if err := service.stripe.Request(ctx, "DELETE", "/test_helpers/test_clocks/"+clock.ID, "hcdr-change-delete-clock-"+run, nil, &deleted); err != nil {
			t.Error(err)
		}
	}()
	var customer struct {
		ID string `json:"id"`
	}
	err = service.stripe.Request(ctx, "POST", "/customers", "hcdr-change-test-customer-"+run, url.Values{"test_clock": {clock.ID}, "description": {"Disposable HyperCDR node adjustment integration test"}, "payment_method": {"pm_card_visa"}, "invoice_settings[default_payment_method]": {"pm_card_visa"}, "metadata[instance_id]": {instance}, "metadata[organization_id]": {owner.TenantID}}, &customer)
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
			var invoices struct {
				Data []stripeInvoice `json:"data"`
			}
			if readErr := service.stripe.Request(ctx, "GET", "/invoices", "", url.Values{"customer": {customer.ID}, "subscription": {subscription.ID}, "status": {"paid"}}, &invoices); readErr == nil {
				t.Logf("paid invoices: %+v", invoices.Data)
			}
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
	response = call(t, service, "POST", "/api/v1/saas/subscription/portal", map[string]any{"action": "quantity", "quantity": 5}, principal(owner))
	if response.Code != 200 {
		t.Fatalf("hosted reduction confirmation: %d %s", response.Code, response.Body.String())
	}
	var schedule stripeSchedule
	if err = service.stripe.Request(ctx, "POST", "/subscription_schedules", "hcdr-change-test-schedule-"+run, url.Values{"from_subscription": {subscription.ID}}, &schedule); err != nil {
		t.Fatal(err)
	}
	values := url.Values{
		"end_behavior": {"release"}, "proration_behavior": {"none"},
		"phases[0][start_date]":               {fmt.Sprint(updated.Items.Data[0].Start)},
		"phases[0][end_date]":                 {fmt.Sprint(updated.Items.Data[0].End)},
		"phases[0][items][0][price]":          {config.Prices["flex-monthly"]},
		"phases[0][items][0][quantity]":       {"8"},
		"phases[1][items][0][price]":          {config.Prices["flex-monthly"]},
		"phases[1][items][0][quantity]":       {"5"},
		"phases[1][duration][interval]":       {"month"},
		"phases[1][duration][interval_count]": {"1"},
		"phases[1][proration_behavior]":       {"none"},
	}
	if err = service.stripe.Request(ctx, "POST", "/subscription_schedules/"+schedule.ID, "hcdr-change-test-reduce-"+run, values, &schedule); err != nil {
		t.Fatal(err)
	}
	assertCapacity(8, false)
	pending, err := store.ReadTenantSubscription(ctx, service.db, owner.TenantID)
	if err != nil || pending.PendingQuantity != 5 || pending.PendingEffectiveAt == nil || pending.PendingEffectiveAt.Unix() != updated.Items.Data[0].End {
		t.Fatalf("pending reduction: %+v %v", pending, err)
	}
	for _, action := range []string{"quantity", "cancel", "resume"} {
		response = call(t, service, "POST", "/api/v1/saas/subscription/portal", map[string]any{"action": action, "quantity": 9}, principal(owner))
		if response.Code != 409 {
			t.Fatalf("pending change must block %s: %d", action, response.Code)
		}
	}
	response = call(t, service, "POST", "/api/v1/saas/subscription/portal", map[string]any{"action": "cancel_reduction"}, principal(owner))
	if response.Code != 200 {
		t.Fatalf("cancel reduction: %d %s", response.Code, response.Body.String())
	}
	assertCapacity(8, false)
	pending, err = store.ReadTenantSubscription(ctx, service.db, owner.TenantID)
	if err != nil || pending.PendingQuantity != 0 || pending.PendingEffectiveAt != nil || pending.PendingScheduleID != "" {
		t.Fatalf("reduction not cleared: %+v %v", pending, err)
	}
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
	if err := service.db.QueryRow(`select count(*) from tenant_subscription_history where tenant_id=$1`, owner.TenantID).Scan(&history); err != nil || history != 6 {
		t.Fatalf("expected initial, increased, scheduled reduction, release, cancellation and resume history: %d %v", history, err)
	}
	if err = service.stripe.Request(ctx, "POST", "/subscription_schedules", "hcdr-change-test-reschedule-"+run, url.Values{"from_subscription": {subscription.ID}}, &schedule); err != nil {
		t.Fatal(err)
	}
	if err = service.stripe.Request(ctx, "POST", "/subscription_schedules/"+schedule.ID, "hcdr-change-test-rereduce-"+run, values, &schedule); err != nil {
		t.Fatal(err)
	}
	assertCapacity(8, false)
	if err = service.stripe.Request(ctx, "POST", "/test_helpers/test_clocks/"+clock.ID+"/advance", "hcdr-change-test-renew-"+run, url.Values{"frozen_time": {fmt.Sprint(updated.Items.Data[0].End + 1)}}, &clock); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 120 && clock.Status != "ready"; attempt++ {
		time.Sleep(500 * time.Millisecond)
		if err = service.stripe.Request(ctx, "GET", "/test_helpers/test_clocks/"+clock.ID, "", nil, &clock); err != nil {
			t.Fatal(err)
		}
	}
	if clock.Status != "ready" {
		t.Fatal("test clock did not reach renewal")
	}
	if err = service.stripe.Request(ctx, "GET", "/subscriptions/"+subscription.ID, "", nil, &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Items.Data[0].Quantity != 5 {
		t.Fatalf("renewal did not reduce capacity: %+v", updated)
	}
	var invoice stripeInvoice
	if err = service.stripe.Request(ctx, "GET", "/invoices/"+updated.LatestInvoice, "", nil, &invoice); err != nil {
		t.Fatal(err)
	}
	if invoice.Status == "draft" {
		if err = service.stripe.Request(ctx, "POST", "/invoices/"+invoice.ID+"/finalize", "hcdr-change-test-finalize-"+run, nil, &invoice); err != nil {
			t.Fatal(err)
		}
	}
	if invoice.Status == "open" {
		if err = service.stripe.Request(ctx, "POST", "/invoices/"+invoice.ID+"/pay", "hcdr-change-test-pay-"+run, nil, &invoice); err != nil {
			t.Fatal(err)
		}
	}
	if invoice.Status != "paid" || invoice.AmountDue != 5*4900 || invoice.AmountPaid != 5*4900 {
		t.Fatalf("unexpected reduced renewal invoice: %+v", invoice)
	}
	assertCapacity(5, false)
	pending, err = store.ReadTenantSubscription(ctx, service.db, owner.TenantID)
	if err != nil || pending.PendingQuantity != 0 || pending.PendingEffectiveAt != nil {
		t.Fatalf("effective reduction must clear pending status: %+v %v", pending, err)
	}
	t.Log("Sandbox verified with test clock: same subscription, paid increase, scheduled reduction, conflict guards, release and reschedule, cancellation and resume, then actual renewal at 5 nodes / $245 and cleared pending state. No installed-platform tenant changed.")
}
