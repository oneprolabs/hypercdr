package billing

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestStripeExplicitBillingModes(t *testing.T) {
	for _, mode := range []string{"test", "live"} {
		for _, keyMode := range []string{"test", "live"} {
			t.Run(mode+"/"+keyMode, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "stripe.env")
				body := fmt.Sprintf("HCDR_STRIPE_MODE=%s\nHCDR_STRIPE_SECRET_KEY=rk_%s_example\nHCDR_STRIPE_WEBHOOK_SECRET=whsec_example\nHCDR_STRIPE_FLEX_MONTHLY_PRICE_ID=price_month\nHCDR_STRIPE_FLEX_ANNUAL_PRICE_ID=price_year\n", mode, keyMode)
				if err := os.WriteFile(path, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
				config, err := LoadStripeConfig(path)
				if mode != keyMode {
					if err == nil {
						t.Fatal("accepted mismatched key")
					}
					return
				}
				if err != nil || config.BillingMode() != mode || config.Live() != (mode == "live") {
					t.Fatalf("incorrect mode: %s, %v", config.BillingMode(), err)
				}
			})
		}
	}
}

func TestStripeTransportRejectsMixedModes(t *testing.T) {
	for _, live := range []bool{false, true} {
		mode := "test"
		if live {
			mode = "live"
		}
		for _, remoteLive := range []bool{false, true} {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"livemode":%t,"metadata":{"livemode":"custom annotation"},"latest_charge":{"livemode":%t}}`, live, remoteLive)
			}))
			client := NewStripeClient(StripeConfig{Mode: mode, SecretKey: "rk_" + mode + "_example"})
			client.baseURL = server.URL
			var response any
			err := client.Request(context.Background(), "GET", "/payment_intents/pi_example", "", nil, &response)
			server.Close()
			if (err == nil) != (live == remoteLive) {
				t.Fatalf("mode=%s nested live=%t err=%v", mode, remoteLive, err)
			}
		}
	}
}

func TestStripeLivePriceValidation(t *testing.T) {
	live := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"id":"price_flex","active":true,"livemode":%t,"unit_amount":4900,"currency":"usd","type":"recurring","billing_scheme":"per_unit","recurring":{"interval":"month","interval_count":1,"usage_type":"licensed"}}`, live)
	}))
	defer server.Close()
	client := NewStripeClient(StripeConfig{Mode: "live", SecretKey: "rk_live_example", Prices: map[string]string{"flex-monthly": "price_flex"}})
	client.baseURL = server.URL
	if err := client.ValidatePrices(context.Background(), WorkerPlans()[:1]); err != nil {
		t.Fatal(err)
	}
	live = false
	if err := client.ValidatePrices(context.Background(), WorkerPlans()[:1]); err == nil {
		t.Fatal("accepted sandbox price in live mode")
	}
}
