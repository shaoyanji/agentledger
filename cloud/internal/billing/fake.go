package billing

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Fake is an in-memory Client for tests and for running without Stripe.
type Fake struct {
	mu        sync.Mutex
	Customers []string
	Checkouts []CheckoutParams
	Reports   []Report
	seen      map[string]bool
	Err       error
}

// Report is one recorded usage report.
type Report struct {
	Event, Customer, Identifier string
	Quantity                    int64
}

// CreateCustomer implements Client.
func (f *Fake) CreateCustomer(_ context.Context, _, orgID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Err != nil {
		return "", f.Err
	}
	id := "cus_fake_" + orgID[:8]
	f.Customers = append(f.Customers, id)
	return id, nil
}

// CheckoutURL implements Client.
func (f *Fake) CheckoutURL(_ context.Context, p CheckoutParams) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Checkouts = append(f.Checkouts, p)
	return "https://checkout.stripe.test/" + p.PriceID, f.Err
}

// PortalURL implements Client.
func (f *Fake) PortalURL(_ context.Context, c, _ string) (string, error) {
	return "https://billing.stripe.test/" + c, f.Err
}

// ReportUsage implements Client, deduplicating on identifier like Stripe.
func (f *Fake) ReportUsage(_ context.Context, ev, c string, q int64, id string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Err != nil {
		return f.Err
	}
	if f.seen == nil {
		f.seen = map[string]bool{}
	}
	if f.seen[id] {
		return nil
	}
	if q <= 0 {
		return fmt.Errorf("fake: non-positive quantity")
	}
	f.seen[id] = true
	f.Reports = append(f.Reports, Report{ev, c, id, q})
	return nil
}
