package saas

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"hypercdr-platform/platform/backend/internal/store"
	"hypercdr-platform/platform/backend/pkg/platform"
)

func (s *Service) subscriptionChangePortal(w http.ResponseWriter, r *http.Request, principal platform.Principal, customer, instance, action string, quantity int) {
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	current, err := store.ReadTenantSubscription(ctx, s.db, principal.TenantID)
	if err != nil {
		internal(w)
		return
	}
	if current == nil || current.Provider != "stripe" || current.CustomerID != customer || !strings.HasPrefix(current.Plan.ID, "flex-") || current.Status != "active" {
		problem(w, 409, "subscription_not_editable", "An active Stripe Flex subscription is required.")
		return
	}
	usage, err := store.ReadTenantLicenseUsage(ctx, s.db, principal.TenantID)
	if err != nil {
		internal(w)
		return
	}
	if action != "quantity" && action != "cancel" && action != "resume" && action != "cancel_reduction" {
		problem(w, 400, "invalid_action", "Select node adjustment or downgrade.")
		return
	}
	if action == "cancel" && usage.WorkerNodes > store.FreeWorkerNodeLimit {
		problem(w, 409, "free_capacity_exceeded", fmt.Sprintf("Free supports at most %d worker nodes. Reduce usage before downgrading.", store.FreeWorkerNodeLimit))
		return
	}
	if action == "quantity" && (quantity < 1 || quantity == current.Plan.MaxClusters || quantity < usage.WorkerNodes || quantity > 1000000) {
		problem(w, 400, "invalid_quantity", "Enter a different whole-number capacity, no lower than current node usage.")
		return
	}
	var subscription stripeSubscription
	if err = s.stripe.Request(ctx, "GET", "/subscriptions/"+url.PathEscape(current.SubscriptionID), "", nil, &subscription); err != nil {
		billingProblem(w, err)
		return
	}
	if subscription.ID != current.SubscriptionID || (subscription.Live != s.cfg.Stripe.Live()) || subscription.Customer != customer || !stripeMetadataMatches(subscription.Metadata, instance, principal.TenantID, !s.cfg.Stripe.Live()) || subscription.Status != "active" || len(subscription.Items.Data) != 1 || subscription.Items.Data[0].ID == "" || subscription.Items.Data[0].Price.ID != s.cfg.Stripe.Prices[current.Plan.ID] {
		billingProblem(w, errStripeOwnership)
		return
	}
	item := subscription.Items.Data[0]
	if action == "cancel_reduction" {
		if subscription.Schedule == "" {
			if err = s.reconcileStripeLocked(ctx, principal.TenantID); err != nil {
				billingProblem(w, err)
				return
			}
			respond(w, 200, map[string]bool{"reductionCanceled": true})
			return
		}
		pending, pendingErr := s.readPendingReduction(ctx, subscription)
		if pendingErr != nil {
			billingProblem(w, pendingErr)
			return
		}
		if pending == nil {
			problem(w, 409, "subscription_changed", "This change has already taken effect. Refresh your subscription.")
			return
		}
		var released stripeSchedule
		if err = s.stripe.Request(ctx, "POST", "/subscription_schedules/"+url.PathEscape(pending.ID)+"/release", "hcdr-release-"+instance+"-"+pending.ID, url.Values{"preserve_cancel_date": {"true"}}, &released); err != nil {
			billingProblem(w, err)
			return
		}
		if err = s.reconcileStripeLocked(ctx, principal.TenantID); err != nil {
			billingProblem(w, err)
			return
		}
		respond(w, 200, map[string]bool{"reductionCanceled": true})
		return
	}
	if subscription.Schedule != "" {
		problem(w, 409, "scheduled_change_pending", "Cancel the scheduled node change before making another subscription change.")
		return
	}
	if action == "resume" {
		values := url.Values{"cancel_at_period_end": {"false"}, "proration_behavior": {"none"}}
		if subscription.CancelAt != 0 && !subscription.Cancel {
			values.Del("cancel_at_period_end")
			values.Set("cancel_at", "")
		}
		if err = s.stripe.Request(ctx, "POST", "/subscriptions/"+url.PathEscape(subscription.ID), "hcdr-resume-"+instance+"-"+uuid.NewString(), values, &subscription); err != nil {
			billingProblem(w, err)
			return
		}
		if err = s.reconcileStripeLocked(ctx, principal.TenantID); err != nil {
			billingProblem(w, err)
			return
		}
		respond(w, 200, map[string]bool{"resumed": true})
		return
	}
	if action == "quantity" && (subscription.Cancel || subscription.CancelAt != 0 || int64(quantity) == item.Quantity || item.Quantity != int64(current.Plan.MaxClusters)) {
		problem(w, 409, "subscription_changed", "Refresh your subscription before adjusting nodes. Resume a canceled subscription in billing first.")
		return
	}
	config := url.Values{"features[subscription_cancel][enabled]": {"true"}, "features[subscription_cancel][mode]": {"at_period_end"}, "features[invoice_history][enabled]": {"true"}, "features[payment_method_update][enabled]": {"true"}}
	if action == "quantity" {
		var price struct {
			Product string `json:"product"`
			Live    bool   `json:"livemode"`
		}
		if err = s.stripe.Request(ctx, "GET", "/prices/"+url.PathEscape(item.Price.ID), "", nil, &price); err != nil {
			billingProblem(w, err)
			return
		}
		if (price.Live != s.cfg.Stripe.Live()) || price.Product == "" {
			billingProblem(w, fmt.Errorf("invalid billing price"))
			return
		}
		config.Set("features[subscription_update][enabled]", "true")
		config.Set("features[subscription_update][default_allowed_updates][0]", "quantity")
		config.Set("features[subscription_update][proration_behavior]", "always_invoice")
		config.Set("features[subscription_update][schedule_at_period_end][conditions][0][type]", "decreasing_item_amount")
		config.Set("features[subscription_update][products][0][product]", price.Product)
		config.Set("features[subscription_update][products][0][prices][0]", item.Price.ID)
	} else {
		config.Set("features[subscription_update][enabled]", "false")
	}
	var configuration struct {
		ID string `json:"id"`
	}
	if err = s.stripe.Request(ctx, "POST", "/billing_portal/configurations", "hcdr-change-config-"+instance+"-"+action+"-"+item.Price.ID+"-v2", config, &configuration); err != nil {
		billingProblem(w, err)
		return
	}
	values := url.Values{"customer": {customer}, "configuration": {configuration.ID}, "return_url": {s.cfg.Origin + "/?billing=return"}, "flow_data[after_completion][type]": {"redirect"}, "flow_data[after_completion][redirect][return_url]": {s.cfg.Origin + "/?billing=return"}}
	if action == "quantity" {
		values.Set("flow_data[type]", "subscription_update_confirm")
		values.Set("flow_data[subscription_update_confirm][subscription]", subscription.ID)
		values.Set("flow_data[subscription_update_confirm][items][0][id]", item.ID)
		values.Set("flow_data[subscription_update_confirm][items][0][quantity]", strconv.Itoa(quantity))
	} else {
		values.Set("flow_data[type]", "subscription_cancel")
		values.Set("flow_data[subscription_cancel][subscription]", subscription.ID)
	}
	var session struct {
		URL string `json:"url"`
	}
	if err = s.stripe.Request(ctx, "POST", "/billing_portal/sessions", "hcdr-change-"+instance+"-"+uuid.NewString(), values, &session); err != nil {
		billingProblem(w, err)
		return
	}
	redirect, err := checkedStripeURL(session.URL, "billing.stripe.com")
	if err != nil {
		billingProblem(w, err)
		return
	}
	respond(w, 200, map[string]string{"url": redirect})
}
