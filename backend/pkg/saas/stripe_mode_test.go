package saas

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"hypercdr-platform/platform/backend/internal/store"
	"hypercdr-platform/platform/backend/pkg/billing"
	"hypercdr-platform/platform/backend/pkg/platform"
)

type billingModeProvider struct {
	sandboxProvider
	live bool
}

func (provider *billingModeProvider) Request(ctx context.Context, method, path, key string, values url.Values, result any) error {
	if path == "/billing_portal/configurations" {
		return json.Unmarshal([]byte(fmt.Sprintf(`{"id":"bpc_mode_%t"}`, provider.live)), result)
	}
	if path == "/billing_portal/sessions" {
		return json.Unmarshal([]byte(`{"url":"https://billing.stripe.com/p/session_mode"}`), result)
	}
	var document any
	if err := provider.sandboxProvider.Request(ctx, method, path, key, values, &document); err != nil {
		return err
	}
	var setMode func(any)
	setMode = func(value any) {
		switch node := value.(type) {
		case map[string]any:
			if _, exists := node["livemode"]; exists || node["parent"] != nil {
				node["livemode"] = provider.live
			}
			for _, child := range node {
				setMode(child)
			}
		case []any:
			for _, child := range node {
				setMode(child)
			}
		}
	}
	setMode(document)
	payload, err := json.Marshal(document)
	if err != nil {
		return err
	}
	return json.Unmarshal(payload, result)
}

func TestStripeModesIsolateCheckoutCustomerAndReconciliation(t *testing.T) {
	service, _ := newTestService(t)
	ctx := context.Background()
	tenant, err := store.ReadDefaultOrganizationID(ctx, service.db)
	if err != nil {
		t.Fatal(err)
	}
	ctx = context.WithValue(ctx, sandboxTenantKey{}, tenant)
	keys := map[string]string{}
	service.cfg.SubscriptionPlans = billing.DefaultPlans()
	for _, mode := range []string{"test", "live"} {
		if mode == "live" {
			if err := store.SwitchStripeMode(ctx, service.db, "test", "live"); err != nil {
				t.Fatal(err)
			}
		}
		service.cfg.Stripe.Mode = mode
		service.cfg.Stripe.WebhookSecret = "whsec_modes"
		service.cfg.Stripe.Prices = map[string]string{"standard": "price_standard"}
		provider := &billingModeProvider{live: mode == "live", sandboxProvider: sandboxProvider{start: time.Now().Add(-time.Minute).Unix(), end: time.Now().Add(time.Hour).Unix()}}
		service.stripe = provider
		if _, err := service.createCheckout(ctx, tenant, billing.DefaultPlans()[0]); err != nil {
			t.Fatal(err)
		}
		keys[mode] = provider.customerKey + provider.checkoutKey
		provider.paid = true
		if err := service.reconcileStripe(ctx, tenant); err != nil {
			t.Fatal(err)
		}
		snapshot, err := store.ReadTenantSubscription(ctx, service.db, tenant)
		if err != nil || snapshot == nil || snapshot.PaidUntil == nil || snapshot.BillingMode != mode {
			t.Fatalf("mode %s not reconciled: %+v %v", mode, snapshot, err)
		}
		response := httptest.NewRecorder()
		service.subscriptionPortal(response, httptest.NewRequest("POST", "/", strings.NewReader(`{}`)), platform.Principal{TenantID: tenant, Role: "admin"})
		if response.Code != 200 {
			t.Fatalf("%s portal: %d %s", mode, response.Code, response.Body.String())
		}
		body := fmt.Sprintf(`{"id":"evt_shared_id","type":"invoice.paid","livemode":%t,"data":{"object":{"customer":"cus_sandbox"}}}`, mode == "live")
		for replay := 0; replay < 2; replay++ {
			stamp := time.Now().Unix()
			mac := hmac.New(sha256.New, []byte("whsec_modes"))
			fmt.Fprintf(mac, "%d.%s", stamp, body)
			request := httptest.NewRequest("POST", "/", strings.NewReader(body))
			request.Header.Set("Stripe-Signature", fmt.Sprintf("t=%d,v1=%s", stamp, hex.EncodeToString(mac.Sum(nil))))
			response := httptest.NewRecorder()
			service.stripeWebhook(response, request)
			if response.Code != 200 {
				t.Fatalf("%s webhook: %d %s", mode, response.Code, response.Body.String())
			}
		}
	}
	if keys["test"] == keys["live"] {
		t.Fatal("cross-mode idempotency collision")
	}
	for _, table := range []string{"tenant_stripe_customers", "tenant_stripe_checkouts", "tenant_subscriptions", "tenant_subscription_history", "stripe_billing_settings", "stripe_webhook_inbox"} {
		var count int
		if err := service.db.QueryRow("select count(distinct billing_mode) from " + table).Scan(&count); err != nil || count != 2 {
			t.Fatalf("%s not isolated: %d %v", table, count, err)
		}
	}
}

func TestStripeStaleServiceCannotCreateCheckout(t *testing.T) {
	service, _ := newTestService(t)
	ctx := context.Background()
	tenant, err := store.ReadDefaultOrganizationID(ctx, service.db)
	if err != nil {
		t.Fatal(err)
	}
	provider := &sandboxProvider{}
	service.stripe = provider
	if err := store.SwitchStripeMode(ctx, service.db, "test", "live"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.createCheckout(ctx, tenant, billing.WorkerPlans()[0], 6); err == nil || provider.customers != 0 || provider.checkouts != 0 {
		t.Fatalf("stale service contacted Stripe: customers=%d checkouts=%d err=%v", provider.customers, provider.checkouts, err)
	}
}

func TestStripeWebhookModeMismatchAndMissingMode(t *testing.T) {
	service, _ := newTestService(t)
	service.stripe = &sandboxProvider{}
	service.cfg.Stripe.WebhookSecret = "whsec_modes"
	for _, fragment := range []string{`"livemode":true,`, ""} {
		body := `{"id":"evt_wrong_mode","type":"invoice.paid",` + fragment + `"data":{"object":{"customer":"cus_any"}}}`
		stamp := time.Now().Unix()
		mac := hmac.New(sha256.New, []byte("whsec_modes"))
		fmt.Fprintf(mac, "%d.%s", stamp, body)
		request := httptest.NewRequest("POST", "/", strings.NewReader(body))
		request.Header.Set("Stripe-Signature", fmt.Sprintf("t=%d,v1=%s", stamp, hex.EncodeToString(mac.Sum(nil))))
		response := httptest.NewRecorder()
		service.stripeWebhook(response, request)
		if response.Code != 400 {
			t.Fatalf("invalid event accepted: %d %s", response.Code, response.Body.String())
		}
	}
}
