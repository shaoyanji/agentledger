package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
)

// Plan is one billing tier. Prices live in Stripe and in this file, never in
// Go source, so they can change without a deploy.
type Plan struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	PriceDisplay string `json:"price_display"`
	Description  string `json:"description,omitempty"`
	// StripePriceID is the recurring base price. Empty means the plan is free
	// and cannot be bought.
	StripePriceID string `json:"stripe_price_id,omitempty"`
	// StripeMeteredPriceID, when set, is added to checkout so entries are
	// billed through the Stripe meter.
	StripeMeteredPriceID string `json:"stripe_metered_price_id,omitempty"`
	// MaxAgents caps agents per organization. 0 means unlimited.
	MaxAgents int `json:"max_agents"`
	// EntriesPerMonth hard-caps appended entries per calendar month (UTC).
	// 0 means unlimited (usage is metered instead).
	EntriesPerMonth int64 `json:"entries_per_month"`
}

// Paid reports whether the plan is sold through Stripe.
func (p Plan) Paid() bool { return p.StripePriceID != "" }

// Plans is the parsed plans file.
type Plans struct {
	DefaultPlan          string `json:"default_plan"`
	Plans                []Plan `json:"plans"`
	StripeMeterEventName string `json:"stripe_meter_event_name,omitempty"`
}

var planID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// Get returns a plan by id.
func (ps *Plans) Get(id string) (Plan, bool) {
	for _, p := range ps.Plans {
		if p.ID == id {
			return p, true
		}
	}
	return Plan{}, false
}

// Default returns the plan new organizations start on.
func (ps *Plans) Default() Plan {
	p, _ := ps.Get(ps.DefaultPlan)
	return p
}

// ByPriceID finds the plan whose base Stripe price is id.
func (ps *Plans) ByPriceID(id string) (Plan, bool) {
	for _, p := range ps.Plans {
		if id != "" && p.StripePriceID == id {
			return p, true
		}
	}
	return Plan{}, false
}

// Validate checks the file is internally consistent.
func (ps *Plans) Validate() error {
	if len(ps.Plans) == 0 {
		return errors.New("plans: at least one plan is required")
	}
	seen := map[string]bool{}
	for _, p := range ps.Plans {
		if !planID.MatchString(p.ID) {
			return fmt.Errorf("plans: invalid id %q", p.ID)
		}
		if seen[p.ID] {
			return fmt.Errorf("plans: duplicate id %q", p.ID)
		}
		seen[p.ID] = true
		if p.Name == "" {
			return fmt.Errorf("plans: %s: name is required", p.ID)
		}
		if p.MaxAgents < 0 || p.EntriesPerMonth < 0 {
			return fmt.Errorf("plans: %s: limits must be >= 0", p.ID)
		}
		if p.StripeMeteredPriceID != "" && p.StripePriceID == "" {
			return fmt.Errorf("plans: %s: metered price requires a base price", p.ID)
		}
	}
	def, ok := ps.Get(ps.DefaultPlan)
	if !ok {
		return fmt.Errorf("plans: default_plan %q is not defined", ps.DefaultPlan)
	}
	if def.Paid() {
		return errors.New("plans: default plan must be free (no stripe_price_id)")
	}
	return nil
}

// ParsePlans decodes and validates a plans document.
func ParsePlans(b []byte) (*Plans, error) {
	var ps Plans
	dec := json.NewDecoder(bytesReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ps); err != nil {
		return nil, fmt.Errorf("plans: %w", err)
	}
	if err := ps.Validate(); err != nil {
		return nil, err
	}
	return &ps, nil
}

// LoadPlans reads a plans file from disk.
func LoadPlans(path string) (*Plans, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParsePlans(b)
}

func planFieldNames() string {
	b, _ := json.Marshal(Plan{})
	return string(b)
}
