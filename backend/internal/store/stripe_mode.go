package store

import (
	"context"
	"database/sql"
	"errors"
)

var ErrStripeModeMismatch = errors.New("Stripe configuration does not match the active billing mode; stop billing services and explicitly switch the database billing mode before restarting")

func CheckStripeMode(ctx context.Context, reader TenantLicenseReader, mode string) error {
	if mode == "" {
		mode = "test"
	}
	var active string
	if err := reader.QueryRowContext(ctx, `select stripe_active_mode()`).Scan(&active); err != nil {
		return err
	}
	if mode != active {
		return ErrStripeModeMismatch
	}
	return nil
}

func SwitchStripeMode(ctx context.Context, db *sql.DB, from, to string) error {
	if (from != "test" && from != "live") || (to != "test" && to != "live") || from == to {
		return errors.New("explicit, different test/live source and destination modes are required")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var locked bool
	if err = tx.QueryRowContext(ctx, `select pg_try_advisory_xact_lock(hashtext('stripe-billing-mode'))`).Scan(&locked); err != nil {
		return err
	}
	if !locked {
		return errors.New("billing operations are running; stop billing services before switching mode")
	}
	result, err := tx.ExecContext(ctx, `update stripe_billing_runtime set mode=$2,updated_at=now() where singleton and mode=$1`, from, to)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return ErrStripeModeMismatch
	}
	return tx.Commit()
}
