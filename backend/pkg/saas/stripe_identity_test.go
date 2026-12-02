package saas

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"hypercdr-platform/platform/backend/internal/store"
	"hypercdr-platform/platform/backend/pkg/billing"
)

func TestStripeInstanceMetadataRules(t *testing.T) {
	for _, test := range []struct {
		name     string
		metadata map[string]string
		legacy   bool
		want     bool
	}{
		{"own", map[string]string{"instance_id": "own", "organization_id": "org"}, false, true},
		{"foreign", map[string]string{"instance_id": "other", "organization_id": "org"}, true, false},
		{"wrong organization", map[string]string{"instance_id": "own", "organization_id": "other"}, true, false},
		{"missing organization", map[string]string{"instance_id": "own"}, true, false},
		{"legacy linked", nil, true, true},
		{"legacy unlinked", nil, false, false},
		{"legacy wrong tenant", map[string]string{"hypercdr_tenant_id": "other"}, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := stripeMetadataMatches(test.metadata, "own", "org", test.legacy); got != test.want {
				t.Fatalf("ownership=%v want %v", got, test.want)
			}
		})
	}
}

func TestStripeInstancesIsolateIdenticalOrganizations(t *testing.T) {
	ctx := context.Background()
	previousInstance, previousKey := "", ""
	for index := 0; index < 2; index++ {
		service, _ := newTestService(t)
		tenant, err := store.ReadDefaultOrganizationID(ctx, service.db)
		if err != nil {
			t.Fatal(err)
		}
		instance, err := service.billingInstanceID(ctx)
		if err != nil || instance == previousInstance {
			t.Fatalf("independent instance: %s %v", instance, err)
		}
		provider := &sandboxProvider{}
		service.stripe = provider
		service.cfg.Stripe.Prices = map[string]string{"flex-monthly": "price_flex"}
		if _, err := service.createCheckout(ctx, tenant, billing.WorkerPlans()[0], 6); err != nil {
			t.Fatal(err)
		}
		if provider.customerKey == previousKey || !strings.Contains(provider.customerKey, instance+"-"+tenant) {
			t.Fatal("customer idempotency is not instance scoped")
		}
		for _, prefix := range []string{"metadata", "subscription_data[metadata]"} {
			if provider.checkoutValues.Get(prefix+"[instance_id]") != instance || provider.checkoutValues.Get(prefix+"[organization_id]") != tenant {
				t.Fatal("checkout/subscription metadata missing")
			}
		}
		previousInstance, previousKey = instance, provider.customerKey
		provider.metadata = map[string]string{"instance_id": "foreign", "organization_id": tenant}
		if _, err := service.createCheckout(ctx, tenant, billing.WorkerPlans()[0], 6); err == nil {
			t.Fatal("foreign customer accepted")
		}
		if err := service.reconcileStripe(ctx, tenant); err == nil {
			t.Fatal("foreign customer reconciled")
		}
	}
}

func TestStripeWebhookIgnoresForeignInstance(t *testing.T) {
	service, _ := newTestService(t)
	ctx := context.Background()
	tenant, err := store.ReadDefaultOrganizationID(ctx, service.db)
	if err != nil {
		t.Fatal(err)
	}
	instance, err := service.billingInstanceID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.db.Exec(`insert into tenant_stripe_customers(tenant_id,customer_id) values($1,'cus_sandbox')`, tenant); err != nil {
		t.Fatal(err)
	}
	provider := &sandboxProvider{metadata: map[string]string{"instance_id": instance, "organization_id": tenant}}
	service.stripe = provider
	service.cfg.Stripe.WebhookSecret = "whsec_test"
	for index, eventInstance := range []string{"foreign", instance, instance} {
		body := fmt.Sprintf(`{"id":"evt_isolation","type":"customer.subscription.updated","livemode":false,"data":{"object":{"customer":"cus_sandbox","metadata":{"instance_id":%q,"organization_id":%q}}}}`, eventInstance, tenant)
		stamp := time.Now().Unix()
		mac := hmac.New(sha256.New, []byte("whsec_test"))
		fmt.Fprintf(mac, "%d.%s", stamp, body)
		request := httptest.NewRequest("POST", "/", strings.NewReader(body))
		request.Header.Set("Stripe-Signature", fmt.Sprintf("t=%d,v1=%s", stamp, hex.EncodeToString(mac.Sum(nil))))
		response := httptest.NewRecorder()
		service.stripeWebhook(response, request)
		if response.Code != 200 {
			t.Fatalf("webhook %d: %s", response.Code, response.Body.String())
		}
		var count int
		if err := service.db.QueryRow(`select count(*) from stripe_webhook_inbox`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		want := 1
		if index == 0 {
			want = 0
		}
		if count != want {
			t.Fatalf("event count=%d want=%d", count, want)
		}
	}
}

func TestStripeUnmarkedUnlinkedSubscriptionRejected(t *testing.T) {
	service, _ := newTestService(t)
	ctx := context.Background()
	tenant, err := store.ReadDefaultOrganizationID(ctx, service.db)
	if err != nil {
		t.Fatal(err)
	}
	service.stripe = &sandboxProvider{paid: true}
	if _, err := service.db.Exec(`insert into tenant_stripe_customers(tenant_id,customer_id) values($1,'cus_sandbox')`, tenant); err != nil {
		t.Fatal(err)
	}
	if err := service.reconcileStripe(ctx, tenant); err == nil {
		t.Fatal("unmarked subscription adopted solely by customer/tenant")
	}
	current, err := store.ReadTenantSubscription(ctx, service.db, tenant)
	if err != nil || current != nil {
		t.Fatalf("unowned subscription changed rights: %+v %v", current, err)
	}
}

func TestStripeLegacyCheckoutAndSubscriptionCompatibility(t *testing.T) {
	service, _ := newTestService(t)
	ctx := context.Background()
	tenant, err := store.ReadDefaultOrganizationID(ctx, service.db)
	if err != nil {
		t.Fatal(err)
	}
	ctx = context.WithValue(ctx, sandboxTenantKey{}, tenant)
	provider := &sandboxProvider{start: time.Now().Add(-time.Minute).Unix(), end: time.Now().Add(time.Hour).Unix()}
	service.stripe = provider
	service.cfg.SubscriptionPlans = billing.DefaultPlans()
	service.cfg.Stripe.Prices = map[string]string{"standard": "price_standard"}
	if _, err := service.createCheckout(ctx, tenant, billing.DefaultPlans()[0]); err != nil {
		t.Fatal(err)
	}
	provider.paid = true
	provider.metadata = nil
	if err := service.reconcileStripe(ctx, tenant); err != nil {
		t.Fatalf("locally recorded completed legacy checkout rejected: %v", err)
	}
	before, err := store.ReadTenantSubscription(ctx, service.db, tenant)
	if err != nil || before == nil || before.SubscriptionID != "sub_sandbox" || before.PaidUntil == nil {
		t.Fatalf("legacy checkout was not reconciled: %+v %v", before, err)
	}
	if _, err := service.db.Exec(`delete from tenant_stripe_checkouts where tenant_id=$1`, tenant); err != nil {
		t.Fatal(err)
	}
	provider.oldHistory = true
	if err := service.reconcileStripe(ctx, tenant); err != nil {
		t.Fatalf("exact legacy subscription binding rejected: %v", err)
	}
	provider.subscriptionMetadata = map[string]string{"instance_id": "foreign", "organization_id": tenant}
	if err := service.reconcileStripe(ctx, tenant); err == nil {
		t.Fatal("foreign subscription accepted despite legacy local binding")
	}
	after, err := store.ReadTenantSubscription(ctx, service.db, tenant)
	if err != nil || after == nil || before.Revision != after.Revision {
		t.Fatalf("foreign reconciliation changed entitlement: %+v %v", after, err)
	}
}

func TestStripeLegacyPendingCreationRetainsIdempotency(t *testing.T) {
	service, _ := newTestService(t)
	ctx := context.Background()
	tenant, err := store.ReadDefaultOrganizationID(ctx, service.db)
	if err != nil {
		t.Fatal(err)
	}
	provider := &sandboxProvider{}
	service.stripe = provider
	service.cfg.Stripe.Prices = map[string]string{"standard": "price_standard"}
	intent := uuid.NewString()
	if _, err := service.db.Exec(`insert into tenant_stripe_customers(tenant_id,creation_key) values($1,$2)`, tenant, "hcdr-sandbox-customer-"+tenant); err != nil {
		t.Fatal(err)
	}
	if _, err := service.db.Exec(`insert into tenant_stripe_checkouts(id,tenant_id,plan_id,price_id,customer_id,return_origin,expires_at,creation_key) values($1,$2,'standard','price_standard','cus_sandbox','https://platform.test',now()+interval '24 hours',$3)`, intent, tenant, "hcdr-sandbox-checkout-"+intent); err != nil {
		t.Fatal(err)
	}
	if _, err := service.createCheckout(ctx, tenant, billing.DefaultPlans()[0]); err != nil {
		t.Fatal(err)
	}
	if provider.customerKey != "hcdr-sandbox-customer-"+tenant || provider.checkoutKey != "hcdr-sandbox-checkout-"+intent {
		t.Fatal("upgrade changed a pending operation's idempotency key")
	}
	if provider.checkoutValues.Has("metadata[instance_id]") || provider.checkoutValues.Has("subscription_data[metadata][instance_id]") {
		t.Fatal("retry changed pending Stripe request parameters")
	}
}
