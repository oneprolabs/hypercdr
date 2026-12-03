package main

import (
	"context"
	"database/sql"
	_ "embed"
	"flag"
	"fmt"
	"os"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"hypercdr-platform/platform/backend/internal/store"
	"hypercdr-platform/platform/backend/pkg/billing"
)

//go:embed switch-stripe-mode.sh
var switchScript string

func targetConfig(path, mode string) (billing.StripeConfig, error) {
	config, err := billing.LoadStripeConfig(path)
	if err == nil && ((mode != "test" && mode != "live") || config.BillingMode() != mode || config.SecretKey == "" || config.WebhookSecret == "" || config.Prices["flex-monthly"] == "" || config.Prices["flex-annual"] == "") {
		err = fmt.Errorf("target mode, restricted key, webhook secret and both Flex prices are required")
	}
	return config, err
}

func main() {
	from := flag.String("from", "", "current billing mode: test or live")
	to := flag.String("to", "", "destination billing mode: test or live")
	confirm := flag.Bool("confirm", false, "confirm the local billing mode change; this does not cancel Stripe subscriptions")
	status := flag.Bool("status", false, "print the active database billing mode")
	checkConfig := flag.String("check-config", "", "validate a target configuration and Stripe prices without changing billing")
	printScript := flag.Bool("print-script", false, "print the installation switching script")
	flag.Parse()
	if *printScript {
		fmt.Print(switchScript)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if *checkConfig != "" {
		config, err := targetConfig(*checkConfig, *to)
		if err == nil {
			plans := []billing.Plan{}
			for _, plan := range billing.WorkerPlans() {
				if plan.PerNode() {
					plans = append(plans, plan)
				}
			}
			err = billing.NewStripeClient(config).ValidatePrices(ctx, plans)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "Stripe preflight failed:", err)
			os.Exit(1)
		}
		fmt.Println("Target configuration and Stripe prices verified. Webhook delivery must still be verified separately. No payment was initiated.")
		return
	}
	if (!*confirm && !*status) || os.Getenv("HCDR_DATABASE_URL") == "" {
		fmt.Fprintln(os.Stderr, "Requires HCDR_DATABASE_URL and --from test|live --to test|live --confirm. Stop API/billing services first. Existing subscriptions are retained in their original mode; this command does not contact Stripe.")
		os.Exit(1)
	}
	db, err := sql.Open("pgx", os.Getenv("HCDR_DATABASE_URL"))
	if err == nil {
		defer db.Close()
		if *status {
			var mode string
			err = db.QueryRowContext(ctx, `select stripe_active_mode()`).Scan(&mode)
			if err == nil {
				fmt.Println(mode)
				return
			}
		} else {
			err = store.SwitchStripeMode(ctx, db, *from, *to)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Billing mode change failed:", err)
		os.Exit(1)
	}
	fmt.Printf("Billing mode changed from %s to %s. Restart with matching Stripe configuration. No Stripe subscriptions were canceled or created.\n", *from, *to)
}
