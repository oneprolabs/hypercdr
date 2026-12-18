package saas

import (
	"hypercdr-platform/platform/backend/pkg/billing"
	"hypercdr-platform/platform/backend/pkg/platform"
	"testing"
)

func TestEnterprisePricingRequestDoesNotSubscribe(t *testing.T) {
	service, mail := newTestService(t)
	owner := signup(t, service, mail, "enterprise@example.test", "Enterprise test")
	actor := principal(owner)
	body := map[string]any{"email": "buyer@example.test", "company": "Test organization", "nodes": 100, "requirements": "Annual contract"}
	response := call(t, service, "POST", "/api/v1/saas/subscription/sales-request", body, actor)
	if response.Code != 201 {
		t.Fatalf("request: %d %s", response.Code, response.Body.String())
	}
	var tenant, email string
	if err := service.db.QueryRow(`select tenant_id,email from tenant_sales_requests`).Scan(&tenant, &email); err != nil || tenant != owner.TenantID || email != "buyer@example.test" {
		t.Fatalf("incorrect request scope: %s %s %v", tenant, email, err)
	}
	var count int
	if err := service.db.QueryRow(`select count(*) from tenant_subscriptions`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("request granted access: %d %v", count, err)
	}
	actor.Role, actor.SystemAdmin = "operator", false
	if response := call(t, service, "POST", "/api/v1/saas/subscription/sales-request", body, actor); response.Code != 403 {
		t.Fatalf("operator accepted: %d", response.Code)
	}
	for _, invalid := range []map[string]any{
		{"email": "invalid", "company": "Test", "nodes": 10},
		{"email": "buyer@example.test", "company": "", "nodes": 10},
		{"email": "buyer@example.test", "company": "Test", "nodes": 0},
		{"email": "buyer@example.test", "company": "Test", "nodes": 10, "tenantId": "foreign"},
	} {
		if response := call(t, service, "POST", "/api/v1/saas/subscription/sales-request", invalid, principal(owner)); response.Code != 400 {
			t.Fatalf("invalid request: %d", response.Code)
		}
	}
}

func TestPublicContactRequestIsRecordedWithoutSession(t *testing.T) {
	service, _ := newTestService(t)
	body := map[string]any{"inquiryType": "Enterprise plan", "name": "A buyer", "company": "Example Co", "email": "buyer@example.test", "country": "CN", "message": "Need a private deployment."}
	response := call(t, service, "POST", "/api/v1/saas/contact", body, platform.Principal{})
	if response.Code != 201 {
		t.Fatalf("contact request: %d %s", response.Code, response.Body.String())
	}
	var company, email string
	if err := service.db.QueryRow(`select company,email from contact_requests`).Scan(&company, &email); err != nil || company != "Example Co" || email != "buyer@example.test" {
		t.Fatalf("contact request was not recorded: %s %s %v", company, email, err)
	}
}

func TestLegacyBusinessCannotBePurchased(t *testing.T) {
	service, mail := newTestService(t)
	owner := signup(t, service, mail, "legacy-buyer@example.test", "Legacy buyer")
	service.cfg.SubscriptionPlans = billing.WorkerPlans()
	for _, plan := range []string{"business-monthly", "business-annual"} {
		response := call(t, service, "POST", "/api/v1/saas/subscription/checkout", map[string]any{"planId": plan, "quantity": 1}, principal(owner))
		if response.Code != 400 {
			t.Fatalf("retired plan available: %d %s", response.Code, response.Body.String())
		}
	}
}
