package saas

import (
	"context"
	"errors"
	"net/url"
)

type pendingReduction struct {
	ID          string
	Quantity    int
	EffectiveAt int64
}

type stripeSchedule struct {
	ID           string `json:"id"`
	Customer     string `json:"customer"`
	Subscription string `json:"subscription"`
	Live         bool   `json:"livemode"`
	Status       string `json:"status"`
	EndBehavior  string `json:"end_behavior"`
	Phases       []struct {
		Start int64 `json:"start_date"`
		End   int64 `json:"end_date"`
		Items []struct {
			Price    string `json:"price"`
			Quantity int    `json:"quantity"`
		} `json:"items"`
	} `json:"phases"`
}

func (s *Service) readPendingReduction(ctx context.Context, subscription stripeSubscription) (*pendingReduction, error) {
	var schedule stripeSchedule
	if err := s.stripe.Request(ctx, "GET", "/subscription_schedules/"+url.PathEscape(subscription.Schedule), "", nil, &schedule); err != nil {
		return nil, err
	}
	return validatePendingReduction(subscription, schedule, s.cfg.Stripe.Live())
}

func validatePendingReduction(subscription stripeSubscription, schedule stripeSchedule, liveMode ...bool) (*pendingReduction, error) {
	if schedule.ID != subscription.Schedule || schedule.Live != expectedStripeLive(liveMode) || subscription.Live != expectedStripeLive(liveMode) || schedule.Customer != subscription.Customer || schedule.Subscription != subscription.ID || schedule.Status != "active" {
		return nil, errStripeOwnership
	}
	if len(subscription.Items.Data) != 1 {
		return nil, errors.New("unexpected scheduled subscription items")
	}
	if schedule.EndBehavior != "release" {
		return nil, errors.New("unsupported schedule end behavior")
	}
	item := subscription.Items.Data[0]
	var pending *pendingReduction
	for _, phase := range schedule.Phases {
		if phase.Start < item.End {
			continue
		}
		if pending != nil || phase.Start != item.End || len(phase.Items) != 1 || phase.Items[0].Price != item.Price.ID || phase.Items[0].Quantity < 1 || int64(phase.Items[0].Quantity) >= item.Quantity || schedule.EndBehavior != "release" {
			return nil, errors.New("unsupported scheduled subscription change; review in Stripe")
		}
		pending = &pendingReduction{ID: schedule.ID, Quantity: phase.Items[0].Quantity, EffectiveAt: phase.Start}
	}
	return pending, nil
}
