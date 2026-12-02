package saas

import (
	"encoding/json"
	"testing"

	"hypercdr-platform/platform/backend/pkg/billing"
)

func TestWorkerQuotesDoNotGrantAccess(t *testing.T) {
	service, mail := newTestService(t)
	owner := signup(t, service, mail, "worker-quote@example.test", "Quote test")
	for _, test := range []struct {
		plan     string
		quantity int
		amount   int64
	}{
		{"flex-monthly", 2, 9800}, {"flex-annual", 2, 98000},
		{"flex-monthly", 5, 24500}, {"flex-annual", 5, 245000},
		{"flex-monthly", 6, 29400}, {"flex-annual", 6, 294000},
	} {
		response := call(t, service, "POST", "/api/v1/saas/subscription/quote", map[string]any{"planId": test.plan, "quantity": test.quantity}, principal(owner))
		var result struct {
			AmountMinor       int64
			CheckoutAvailable bool
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != 200 || result.AmountMinor != test.amount || result.CheckoutAvailable {
			t.Fatalf("quote: %d %s", response.Code, response.Body.String())
		}
	}
	for _, body := range []map[string]any{
		{"planId": "flex-monthly", "quantity": 0}, {"planId": "flex-monthly", "quantity": 3.5},
		{"planId": "business-monthly", "quantity": 2}, {"planId": "standard", "quantity": 1},
		{"planId": "business-monthly", "quantity": 1}, {"planId": "business-annual", "quantity": 1}, {"planId": "enterprise", "quantity": 1},
		{"planId": "flex-monthly", "quantity": 5, "amountMinor": 1},
	} {
		if response := call(t, service, "POST", "/api/v1/saas/subscription/quote", body, principal(owner)); response.Code != 400 {
			t.Fatalf("invalid quote accepted: %s", response.Body.String())
		}
	}
	var count int
	if err := service.db.QueryRow(`select count(*) from tenant_subscriptions`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("quote granted subscription: %d %v", count, err)
	}
}

func TestWorkerQuoteCheckoutRequiresConfiguredPrice(t *testing.T) {
	service, mail := newTestService(t)
	owner := signup(t, service, mail, "worker-quote-sandbox@example.test", "Sandbox quote")
	service.stripe = &sandboxProvider{}
	service.cfg.Stripe = billing.StripeConfig{WebhookSecret: "whsec_test", Prices: map[string]string{"flex-monthly": "price_monthly"}}
	for _, test := range []struct {
		plan      string
		available bool
	}{
		{"flex-monthly", true},
		{"flex-annual", false},
	} {
		response := call(t, service, "POST", "/api/v1/saas/subscription/quote", map[string]any{"planId": test.plan, "quantity": 6}, principal(owner))
		var result struct{ CheckoutAvailable bool }
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != 200 || result.CheckoutAvailable != test.available {
			t.Fatalf("checkout availability: %d %s", response.Code, response.Body.String())
		}
	}
}
