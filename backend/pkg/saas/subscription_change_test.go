package saas

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"hypercdr-platform/platform/backend/internal/store"
	"hypercdr-platform/platform/backend/pkg/billing"
)

type changeProvider struct {
	sandboxProvider
	values        url.Values
	configuration url.Values
	foreign       bool
	resume        url.Values
}

func (provider *changeProvider) Request(ctx context.Context, method, path, key string, values url.Values, result any) error {
	var response any
	switch path {
	case "/subscriptions/sub_change":
		if method == "POST" {
			provider.resume = values
			return fmt.Errorf("simulated Stripe update failure")
		}
		customer := "cus_sandbox"
		if provider.foreign {
			customer = "cus_foreign"
		}
		response = map[string]any{"id": "sub_change", "customer": customer, "status": "active", "metadata": provider.metadata, "items": map[string]any{"data": []any{map[string]any{"id": "si_change", "quantity": 6, "price": map[string]any{"id": "price_flex"}}}}}
	case "/prices/price_flex":
		response = map[string]any{"product": "prod_flex", "livemode": false}
	case "/billing_portal/configurations":
		provider.configuration = values
		response = map[string]any{"id": "bpc_change"}
	case "/billing_portal/sessions":
		provider.values = values
		response = map[string]any{"url": "https://billing.stripe.com/p/session/test_change"}
	default:
		return provider.sandboxProvider.Request(ctx, method, path, key, values, result)
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, result)
}

func TestSubscriptionChangePortal(t *testing.T) {
	service, mail := newTestService(t)
	owner := signup(t, service, mail, "change@example.test", "Change test")
	instance, err := service.billingInstanceID(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	provider := &changeProvider{sandboxProvider: sandboxProvider{metadata: map[string]string{"instance_id": instance, "organization_id": owner.TenantID}}}
	service.stripe = provider
	service.cfg.Stripe = billing.StripeConfig{SecretKey: "rk_test_mock", WebhookSecret: "whsec_mock", Prices: map[string]string{"flex-monthly": "price_flex"}}
	_, err = service.db.Exec(`insert into tenant_stripe_customers(tenant_id,customer_id) values($1,'cus_sandbox')`, owner.TenantID)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := billing.WorkerPlans()[0].WithQuantity(6)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	end := now.Add(30 * 24 * time.Hour)
	_, err = store.ApplyTenantSubscription(context.Background(), service.db, store.TenantSubscription{TenantID: owner.TenantID, Provider: "stripe", CustomerID: "cus_sandbox", SubscriptionID: "sub_change", Plan: plan, Status: "active", PeriodStart: now, PeriodEnd: end, PaidUntil: &end, Revision: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, quantity := range []int{0, -1, 6, 1000001} {
		response := call(t, service, "POST", "/api/v1/saas/subscription/portal", map[string]any{"action": "quantity", "quantity": quantity}, principal(owner))
		if response.Code != 400 {
			t.Fatalf("quantity %d: %d %s", quantity, response.Code, response.Body.String())
		}
	}
	response := call(t, service, "POST", "/api/v1/saas/subscription/portal", map[string]any{"action": "quantity", "quantity": 8}, principal(owner))
	if response.Code != 200 {
		t.Fatalf("change: %d %s", response.Code, response.Body.String())
	}
	if provider.values.Get("flow_data[type]") != "subscription_update_confirm" || provider.values.Get("flow_data[subscription_update_confirm][items][0][quantity]") != "8" || provider.values.Get("flow_data[subscription_update_confirm][subscription]") != "sub_change" || provider.configuration.Get("features[subscription_update][proration_behavior]") != "always_invoice" {
		t.Fatalf("invalid update flow: %v %v", provider.values, provider.configuration)
	}
	unchanged, err := store.ReadTenantSubscription(context.Background(), service.db, owner.TenantID)
	if err != nil || unchanged.Plan.MaxClusters != 6 {
		t.Fatal(fmt.Sprint("opening portal must not change capacity: ", err))
	}
	response = call(t, service, "POST", "/api/v1/saas/subscription/portal", map[string]any{"action": "quantity", "quantity": 4}, principal(owner))
	if response.Code != 200 || provider.values.Get("flow_data[subscription_update_confirm][items][0][quantity]") != "4" || provider.configuration.Get("features[subscription_update][schedule_at_period_end][conditions][0][type]") != "decreasing_item_amount" {
		t.Fatalf("scheduled reduction: %d %s %v", response.Code, response.Body.String(), provider.configuration)
	}
	clusterID := store.NewPublicID()
	if _, err := service.db.Exec(`insert into clusters(id,tenant_id,name,node_count) values($1,$2,'quota-boundary',3)`, clusterID, owner.TenantID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.db.Exec(`
		with app as (
			insert into applications(id,tenant_id,cluster_id,namespace,name,status)
			values($1,$2,$3,'demo','demo','active') returning id
		)
		insert into protection_plans(id,tenant_id,source_cluster_id,app_id,scope_type)
		select $4,$2,$3,id,'all' from app
	`, store.NewPublicID(), owner.TenantID, clusterID, store.NewPublicID()); err != nil {
		t.Fatal(err)
	}
	response = call(t, service, "POST", "/api/v1/saas/subscription/portal", map[string]any{"action": "cancel"}, principal(owner))
	if response.Code != 409 || !strings.Contains(response.Body.String(), "at most 2 worker nodes") {
		t.Fatalf("three-node downgrade accepted: %d %s", response.Code, response.Body.String())
	}
	if _, err := service.db.Exec(`update clusters set node_count=2 where tenant_id=$1`, owner.TenantID); err != nil {
		t.Fatal(err)
	}
	response = call(t, service, "POST", "/api/v1/saas/subscription/portal", map[string]any{"action": "cancel"}, principal(owner))
	if response.Code != 200 || provider.values.Get("flow_data[type]") != "subscription_cancel" || provider.configuration.Get("features[subscription_cancel][mode]") != "at_period_end" {
		t.Fatalf("cancel: %d %s", response.Code, response.Body.String())
	}
	response = call(t, service, "POST", "/api/v1/saas/subscription/portal", map[string]any{"action": "resume"}, principal(owner))
	if response.Code == 200 || provider.resume.Get("cancel_at_period_end") != "false" || provider.resume.Get("proration_behavior") != "none" || provider.resume.Get("items[0][quantity]") != "" {
		t.Fatalf("resume must clear cancellation without changing quantity or charging: %d %v", response.Code, provider.resume)
	}
	provider.resume = nil
	provider.foreign = true
	response = call(t, service, "POST", "/api/v1/saas/subscription/portal", map[string]any{"action": "resume"}, principal(owner))
	if response.Code != 409 || provider.resume != nil {
		t.Fatalf("foreign resume: %d %v", response.Code, provider.resume)
	}
	response = call(t, service, "POST", "/api/v1/saas/subscription/portal", map[string]any{"action": "quantity", "quantity": 8}, principal(owner))
	if response.Code != 409 {
		t.Fatalf("foreign: %d %s", response.Code, response.Body.String())
	}
}
