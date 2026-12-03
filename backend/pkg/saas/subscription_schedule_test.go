package saas

import (
	"encoding/json"
	"testing"
)

func TestPendingReductionValidation(t *testing.T) {
	var subscription stripeSubscription
	if err := json.Unmarshal([]byte(`{"id":"sub_owned","customer":"cus_owned","schedule":"sub_sched_owned","items":{"data":[{"quantity":10,"current_period_start":100,"current_period_end":200,"price":{"id":"price_month"}}]}}`), &subscription); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, patch    string
		valid, pending bool
	}{
		{"valid", `{}`, true, true},
		{"foreign customer", `{"customer":"cus_other"}`, false, false},
		{"foreign subscription", `{"subscription":"sub_other"}`, false, false},
		{"foreign schedule", `{"id":"sub_sched_other"}`, false, false},
		{"live", `{"livemode":true}`, false, false},
		{"released", `{"status":"released"}`, false, false},
		{"cancelling schedule", `{"end_behavior":"cancel"}`, false, false},
		{"price change", `{"phases":[{"start_date":200,"items":[{"price":"price_year","quantity":6}]}]}`, false, false},
		{"increase", `{"phases":[{"start_date":200,"items":[{"price":"price_month","quantity":12}]}]}`, false, false},
		{"zero", `{"phases":[{"start_date":200,"items":[{"price":"price_month","quantity":0}]}]}`, false, false},
		{"wrong date", `{"phases":[{"start_date":201,"items":[{"price":"price_month","quantity":6}]}]}`, false, false},
		{"multiple future phases", `{"phases":[{"start_date":200,"items":[{"price":"price_month","quantity":6}]},{"start_date":300,"items":[{"price":"price_month","quantity":4}]}]}`, false, false},
		{"no future phase", `{"phases":[{"start_date":100,"items":[{"price":"price_month","quantity":10}]}]}`, true, false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var schedule stripeSchedule
			if err := json.Unmarshal([]byte(`{"id":"sub_sched_owned","customer":"cus_owned","subscription":"sub_owned","status":"active","end_behavior":"release","phases":[{"start_date":100,"end_date":200,"items":[{"price":"price_month","quantity":10}]},{"start_date":200,"items":[{"price":"price_month","quantity":6}]}]}`), &schedule); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(test.patch), &schedule); err != nil {
				t.Fatal(err)
			}
			pending, err := validatePendingReduction(subscription, schedule)
			if (err == nil) != test.valid || (pending != nil) != test.pending {
				t.Fatalf("pending=%+v err=%v", pending, err)
			}
			if pending != nil && (pending.Quantity != 6 || pending.EffectiveAt != 200 || pending.ID != schedule.ID) {
				t.Fatalf("unexpected pending: %+v", pending)
			}
		})
	}
}
