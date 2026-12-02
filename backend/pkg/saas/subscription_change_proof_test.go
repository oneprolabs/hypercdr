package saas

import (
	"context"
	"encoding/json"
	"hypercdr-platform/platform/backend/internal/store"
	"hypercdr-platform/platform/backend/pkg/billing"
	"net/url"
	"strings"
	"testing"
	"time"
)

type nodeChainProvider struct{ refunded map[string]bool }

func (provider *nodeChainProvider) ValidatePrices(context.Context, []billing.Plan) error { return nil }
func (provider *nodeChainProvider) Request(ctx context.Context, method, path, key string, values url.Values, result any) error {
	var response any
	if path == "/invoice_payments" {
		response = map[string]any{"data": []any{map[string]any{"amount_paid": 100000, "status": "paid", "payment": map[string]any{"type": "payment_intent", "payment_intent": values.Get("invoice")}}}}
	} else {
		refunded := 0
		if provider.refunded[strings.TrimPrefix(path, "/payment_intents/")] {
			refunded = 100000
		}
		response = map[string]any{"customer": "cus_test", "status": "succeeded", "currency": "usd", "latest_charge": map[string]any{"customer": "cus_test", "paid": true, "amount": 100000, "amount_refunded": refunded, "currency": "usd"}}
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, result)
}

func TestPaidNodeIncreaseChainRequiresOriginalPayment(t *testing.T) {
	var subscription stripeSubscription
	if err := json.Unmarshal([]byte(`{"id":"sub_test","customer":"cus_test","latest_invoice":"in_increase","items":{"data":[{"quantity":8,"current_period_start":1000,"current_period_end":2000,"price":{"id":"price_test"}}]}}`), &subscription); err != nil {
		t.Fatal(err)
	}
	var invoices []stripeInvoice
	if err := json.Unmarshal([]byte(`[
 {"id":"in_increase","billing_reason":"subscription_update","customer":"cus_test","status":"paid","currency":"usd","amount_paid":9800,"amount_due":9800,"parent":{"subscription_details":{"subscription":"sub_test"}},"lines":{"data":[{"amount":39200,"quantity":8,"period":{"start":1500,"end":2000},"pricing":{"price_details":{"price":"price_test"}}},{"amount":-29400,"quantity":6,"period":{"start":1500,"end":2000},"pricing":{"price_details":{"price":"price_test"}}}]}},
 {"id":"in_base","customer":"cus_test","status":"paid","currency":"usd","amount_paid":29400,"amount_due":29400,"parent":{"subscription_details":{"subscription":"sub_test"}},"lines":{"data":[{"amount":29400,"quantity":6,"period":{"start":1000,"end":2000},"pricing":{"price_details":{"price":"price_test"}}}]}}
 ]`), &invoices); err != nil {
		t.Fatal(err)
	}
	plan, err := billing.WorkerPlans()[0].WithQuantity(8)
	if err != nil {
		t.Fatal(err)
	}
	for _, refunded := range []string{"", "in_base", "in_increase"} {
		service := Service{stripe: &nodeChainProvider{refunded: map[string]bool{refunded: true}}}
		paid, capacity, err := service.paidNodeIncreaseChain(context.Background(), invoices, subscription, plan, "price_test")
		if err != nil {
			t.Fatal(err)
		}
		if refunded == "" && (paid == nil || capacity != 8) {
			t.Fatalf("valid chain: %v %d", paid, capacity)
		}
		if refunded != "" && paid != nil {
			t.Fatalf("refunded %s must not grant increased capacity", refunded)
		}
		if refunded == "in_increase" && capacity != 6 {
			t.Fatalf("base capacity lost: %d", capacity)
		}
	}
}

func TestPaidNodeIncrease(t *testing.T) {
	end := time.Unix(2000, 0).UTC()
	current := &store.TenantSubscription{SubscriptionID: "sub_test", CustomerID: "cus_test", Plan: billing.Plan{ID: "flex-monthly", MaxClusters: 6}, PeriodStart: time.Unix(1000, 0).UTC(), PaidUntil: &end}
	var subscription stripeSubscription
	if err := json.Unmarshal([]byte(`{"id":"sub_test","customer":"cus_test","latest_invoice":"in_increase","items":{"data":[{"id":"si_test","quantity":8,"current_period_start":1000,"current_period_end":2000,"price":{"id":"price_test"}}]}}`), &subscription); err != nil {
		t.Fatal(err)
	}
	payload := `{"id":"in_increase","billing_reason":"subscription_update","customer":"cus_test","status":"paid","currency":"usd","amount_paid":2500,"amount_due":2500,"parent":{"subscription_details":{"subscription":"sub_test"}},"lines":{"data":[{"amount":2500,"quantity":8,"period":{"start":1500,"end":2000},"pricing":{"price_details":{"price":"price_test"}}},{"amount":-2000,"quantity":6,"period":{"start":1500,"end":2000},"pricing":{"price_details":{"price":"price_test"}}}]}}`
	for _, test := range []struct {
		name   string
		change func(*stripeInvoice)
	}{
		{"valid", func(invoice *stripeInvoice) {}},
		{"unpaid", func(invoice *stripeInvoice) { invoice.Status = "open" }},
		{"foreign customer", func(invoice *stripeInvoice) { invoice.Customer = "cus_other" }},
		{"foreign subscription", func(invoice *stripeInvoice) { invoice.Parent.Subscription.ID = "sub_other" }},
		{"old invoice", func(invoice *stripeInvoice) { invoice.ID = "in_old" }},
		{"live", func(invoice *stripeInvoice) { invoice.Live = true }},
		{"wrong quantity", func(invoice *stripeInvoice) { invoice.Lines.Data[0].Quantity = 6 }},
		{"wrong price", func(invoice *stripeInvoice) { invoice.Lines.Data[0].Pricing.Details.Price = "price_other" }},
		{"short period", func(invoice *stripeInvoice) { invoice.Lines.Data[0].Period.End = 1999 }},
		{"zero payment", func(invoice *stripeInvoice) { invoice.AmountDue = 0 }},
		{"missing credit", func(invoice *stripeInvoice) { invoice.Lines.Data = invoice.Lines.Data[:1] }},
		{"unpaid base quantity", func(invoice *stripeInvoice) { invoice.Lines.Data[1].Quantity = 7 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			var invoice stripeInvoice
			if err := json.Unmarshal([]byte(payload), &invoice); err != nil {
				t.Fatal(err)
			}
			test.change(&invoice)
			if got := paidNodeIncrease(invoice, subscription, current, "flex-monthly", "usd", "price_test"); got != (test.name == "valid") {
				t.Fatalf("proof=%v", got)
			}
		})
	}
}
