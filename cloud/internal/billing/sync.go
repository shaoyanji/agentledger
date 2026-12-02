package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/shaoyanji/agentledger/cloud/internal/config"
	"github.com/shaoyanji/agentledger/cloud/internal/store"
)

// ApplyEvent mirrors a verified Stripe event into the database. Unknown
// event types are ignored. It is safe to call twice with the same event.
func ApplyEvent(ctx context.Context, s *store.Store, plans *config.Plans, ev Event) error {
	switch ev.Type {
	case "customer.subscription.created", "customer.subscription.updated", "customer.subscription.deleted":
	default:
		return nil
	}
	var sub SubscriptionObject
	if err := json.Unmarshal(ev.Data.Object, &sub); err != nil {
		return fmt.Errorf("billing: decode subscription: %w", err)
	}
	org, err := s.OrgByStripeCustomer(ctx, sub.Customer)
	if errors.Is(err, store.ErrNotFound) {
		return nil // not ours (shared Stripe account) — acknowledge and drop
	}
	if err != nil {
		return err
	}
	planID := plans.Default().ID
	for _, pid := range sub.PriceIDs() {
		if p, ok := plans.ByPriceID(pid); ok {
			planID = p.ID
			break
		}
	}
	status := sub.Status
	if ev.Type == "customer.subscription.deleted" {
		status = "canceled"
	}
	rec := store.Subscription{
		OrgID: org.ID, StripeSubscriptionID: sub.ID, StripeCustomerID: sub.Customer,
		Plan: planID, Status: status, CancelAtPeriodEnd: sub.CancelAtPeriodEnd,
		EventAt: time.Unix(ev.Created, 0).UTC(),
	}
	if pe := sub.PeriodEnd(); pe != 0 {
		t := time.Unix(pe, 0).UTC()
		rec.CurrentPeriodEnd = &t
	}
	if sub.StartDate != 0 {
		t := time.Unix(sub.StartDate, 0).UTC()
		rec.StartedAt = &t
	}
	return s.ApplySubscription(ctx, rec, plans.Default().ID)
}

// usageLock is the advisory lock key for the usage reporter.
const usageLock = 0x61676c75 // "aglu"

// ReportUsage sends unreported usage_events to Stripe, one meter event per
// org, and marks them reported. The identifier is derived from the org and
// the newest event id, so a crash between send and mark resends the same
// identifier and Stripe drops the duplicate.
func ReportUsage(ctx context.Context, s *store.Store, c Client, eventName string) (int, error) {
	if eventName == "" {
		return 0, nil
	}
	sent := 0
	_, err := s.TryAdvisoryLock(ctx, usageLock, func(ctx context.Context) error {
		pending, err := s.PendingUsage(ctx, store.MetricEntries)
		if err != nil {
			return err
		}
		var errs []error
		for _, u := range pending {
			id := fmt.Sprintf("agentledger-%s-%d", u.OrgID, u.MaxID)
			if err := c.ReportUsage(ctx, eventName, u.StripeCustomerID, u.Quantity, id, s.Now()); err != nil {
				errs = append(errs, err)
				continue
			}
			if err := s.MarkUsageReported(ctx, u.OrgID, store.MetricEntries, u.MaxID, id); err != nil {
				errs = append(errs, err)
				continue
			}
			sent++
		}
		return errors.Join(errs...)
	})
	return sent, err
}
