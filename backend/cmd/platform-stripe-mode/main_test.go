package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTargetConfig(t *testing.T) {
	for _, mode := range []string{"test", "live"} {
		t.Run(mode, func(t *testing.T) {
			body := fmt.Sprintf("HCDR_STRIPE_MODE=%s\nHCDR_STRIPE_SECRET_KEY=rk_%s_example\nHCDR_STRIPE_WEBHOOK_SECRET=whsec_example\nHCDR_STRIPE_FLEX_MONTHLY_PRICE_ID=price_month\nHCDR_STRIPE_FLEX_ANNUAL_PRICE_ID=price_year\n", mode, mode)
			for _, test := range []struct {
				name, body, target string
				valid              bool
			}{
				{"valid", body, mode, true},
				{"wrong target", body, "other", false},
				{"missing webhook", strings.ReplaceAll(body, "whsec_example", ""), mode, false},
				{"missing monthly", strings.ReplaceAll(body, "price_month", ""), mode, false},
				{"missing annual", strings.ReplaceAll(body, "price_year", ""), mode, false},
				{"wrong key mode", strings.ReplaceAll(body, "rk_"+mode, "rk_wrong"), mode, false},
			} {
				t.Run(test.name, func(t *testing.T) {
					path := filepath.Join(t.TempDir(), "stripe.env")
					if err := os.WriteFile(path, []byte(test.body), 0600); err != nil {
						t.Fatal(err)
					}
					_, err := targetConfig(path, test.target)
					if (err == nil) != test.valid {
						t.Fatalf("valid=%t error=%v", test.valid, err)
					}
				})
			}
		})
	}
}

func TestEmbeddedSwitchScript(t *testing.T) {
	body, err := os.ReadFile("switch-stripe-mode.sh")
	if err != nil || string(body) != switchScript || !strings.HasPrefix(switchScript, "#!/usr/bin/env bash\n") {
		t.Fatalf("switch script must be embedded without changes: %v", err)
	}
}
