package saas

import (
	"context"
	"database/sql"
	"errors"
	"net/url"

	"hypercdr-platform/platform/backend/internal/store"
)

var errStripeOwnership = errors.New("Stripe billing instance ownership mismatch")

func (s *Service) billingInstanceID(ctx context.Context) (string, error) {
	tenant, err := store.ReadDefaultOrganizationID(ctx, s.db)
	if err != nil {
		return "", err
	}
	var instance string
	err = s.db.QueryRowContext(ctx, `select platform_instance_id from platform_settings where tenant_id=$1`, tenant).Scan(&instance)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := s.db.ExecContext(ctx, `insert into platform_settings(tenant_id) values($1) on conflict do nothing`, tenant); err != nil {
			return "", err
		}
		err = s.db.QueryRowContext(ctx, `select platform_instance_id from platform_settings where tenant_id=$1`, tenant).Scan(&instance)
	}
	if err == nil && instance == "" {
		err = errors.New("platform instance identity is missing")
	}
	return instance, err
}

func stripeMetadataMatches(metadata map[string]string, instance, tenant string, legacy bool) bool {
	if metadata["instance_id"] == "" {
		return legacy && (metadata["organization_id"] == "" || metadata["organization_id"] == tenant) && (metadata["hypercdr_tenant_id"] == "" || metadata["hypercdr_tenant_id"] == tenant)
	}
	return metadata["instance_id"] == instance && metadata["organization_id"] == tenant && (metadata["hypercdr_tenant_id"] == "" || metadata["hypercdr_tenant_id"] == tenant)
}

func (s *Service) verifyStripeCustomer(ctx context.Context, customer, instance, tenant string) error {
	var remote struct {
		ID       string            `json:"id"`
		Live     bool              `json:"livemode"`
		Deleted  bool              `json:"deleted"`
		Metadata map[string]string `json:"metadata"`
	}
	if err := s.stripe.Request(ctx, "GET", "/customers/"+url.PathEscape(customer), "", nil, &remote); err != nil {
		return err
	}
	if remote.ID != customer || (remote.Live != s.cfg.Stripe.Live()) || remote.Deleted || !stripeMetadataMatches(remote.Metadata, instance, tenant, !s.cfg.Stripe.Live()) {
		return errStripeOwnership
	}
	return nil
}

func (s *Service) legacyCheckoutOwnsSubscription(ctx context.Context, tenant, customer, subscription, instance string) (bool, error) {
	rows, err := s.db.QueryContext(ctx, `select session_id from tenant_stripe_checkouts where tenant_stripe_checkouts.billing_mode=stripe_active_mode() and tenant_id=$1 and customer_id=$2 and session_id is not null and state in ('open','complete') order by created_at desc limit 100`, tenant, customer)
	if err != nil {
		return false, err
	}
	var sessions []string
	for rows.Next() {
		var session string
		if err := rows.Scan(&session); err != nil {
			rows.Close()
			return false, err
		}
		sessions = append(sessions, session)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return false, err
	}
	for _, id := range sessions {
		var session stripeSession
		if err := s.stripe.Request(ctx, "GET", "/checkout/sessions/"+url.PathEscape(id), "", nil, &session); err != nil {
			return false, err
		}
		if session.ID == id && session.Live == s.cfg.Stripe.Live() && session.Customer == customer && session.Reference == tenant && session.Status == "complete" && session.Subscription == subscription && stripeMetadataMatches(session.Metadata, instance, tenant, !s.cfg.Stripe.Live()) {
			return true, nil
		}
	}
	return false, nil
}
