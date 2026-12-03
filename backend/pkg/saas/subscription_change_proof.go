package saas

import (
	"context"
	"hypercdr-platform/platform/backend/internal/store"
	"hypercdr-platform/platform/backend/pkg/billing"
	"time"
)

func paidNodeIncrease(invoice stripeInvoice, subscription stripeSubscription, current *store.TenantSubscription, planID, currency, price string, liveMode ...bool) bool {
	if current == nil || len(subscription.Items.Data) != 1 {
		return false
	}
	item := subscription.Items.Data[0]
	if current.SubscriptionID != subscription.ID || current.CustomerID != subscription.Customer || current.Plan.ID != planID || current.Plan.MaxClusters >= int(item.Quantity) || current.PaidUntil == nil || !current.PaidUntil.Equal(time.Unix(item.End, 0)) || !current.PeriodStart.Equal(time.Unix(item.Start, 0)) {
		return false
	}
	if invoice.Live != expectedStripeLive(liveMode) || subscription.Live != expectedStripeLive(liveMode) || invoice.ID == "" || invoice.ID != subscription.LatestInvoice || invoice.Reason != "subscription_update" || invoice.Customer != subscription.Customer || invoice.Parent.Subscription.ID != subscription.ID || invoice.Status != "paid" || invoice.Currency != currency || invoice.AmountDue <= 0 || invoice.AmountPaid < invoice.AmountDue || invoice.Lines.More {
		return false
	}
	if len(invoice.Lines.Data) != 2 {
		return false
	}
	for _, line := range invoice.Lines.Data {
		if line.Amount > 0 && line.Quantity == item.Quantity && line.Pricing.Details.Price == price && line.Period.Start >= item.Start && line.Period.Start < item.End && line.Period.End == item.End {
			for _, credit := range invoice.Lines.Data {
				if credit.Amount < 0 && credit.Quantity == int64(current.Plan.MaxClusters) && credit.Pricing.Details.Price == price && credit.Period == line.Period {
					return true
				}
			}
		}
	}
	return false
}

func (s *Service) paidNodeIncreaseChain(ctx context.Context, invoices []stripeInvoice, subscription stripeSubscription, plan billing.Plan, price string) (*time.Time, int, error) {
	item := subscription.Items.Data[0]
	end := time.Unix(item.End, 0).UTC()
	state := store.TenantSubscription{SubscriptionID: subscription.ID, CustomerID: subscription.Customer, Plan: plan, PeriodStart: time.Unix(item.Start, 0).UTC(), PaidUntil: &end}
	state.Plan.MaxClusters = 0
	for _, invoice := range invoices {
		if len(invoice.Lines.Data) != 1 {
			continue
		}
		quantity := int(invoice.Lines.Data[0].Quantity)
		if quantity < 1 || quantity > int(item.Quantity) || quantity <= state.Plan.MaxClusters {
			continue
		}
		unit := plan
		unit.AmountMinor /= item.Quantity
		base, err := unit.WithQuantity(quantity)
		if err != nil {
			continue
		}
		candidate := subscription
		candidate.Items.Data = append(candidate.Items.Data[:0:0], subscription.Items.Data...)
		candidate.Items.Data[0].Quantity = int64(quantity)
		paid, err := paidInvoicePeriod(invoice, candidate, base, price, s.cfg.Stripe.Live())
		if err != nil {
			return nil, 0, err
		}
		if paid == nil {
			continue
		}
		verified, err := s.invoicePaidByCard(ctx, invoice.ID, subscription.Customer, base.AmountMinor, plan.Currency)
		if err != nil {
			return nil, 0, err
		}
		if verified {
			state.Plan.MaxClusters = quantity
		}
	}
	if state.Plan.MaxClusters == 0 {
		return nil, 0, nil
	}
	for step := 0; step < len(invoices) && state.Plan.MaxClusters < int(item.Quantity); step++ {
		advanced := false
		for _, invoice := range invoices {
			for _, line := range invoice.Lines.Data {
				if line.Amount <= 0 || line.Quantity <= int64(state.Plan.MaxClusters) || line.Quantity > item.Quantity {
					continue
				}
				candidate := subscription
				candidate.Items.Data = append(candidate.Items.Data[:0:0], subscription.Items.Data...)
				candidate.Items.Data[0].Quantity = line.Quantity
				candidate.LatestInvoice = invoice.ID
				if !paidNodeIncrease(invoice, candidate, &state, plan.ID, plan.Currency, price, s.cfg.Stripe.Live()) {
					continue
				}
				verified, err := s.invoicePaidByCard(ctx, invoice.ID, subscription.Customer, invoice.AmountDue, plan.Currency)
				if err != nil {
					return nil, state.Plan.MaxClusters, err
				}
				if verified {
					state.Plan.MaxClusters = int(line.Quantity)
					advanced = true
				}
			}
		}
		if !advanced {
			break
		}
	}
	if state.Plan.MaxClusters == int(item.Quantity) {
		return &end, state.Plan.MaxClusters, nil
	}
	return nil, state.Plan.MaxClusters, nil
}
