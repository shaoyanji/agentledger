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
//
// Stripe neither orders events nor timestamps them finer than a second, so
// when c is non-nil the subscription is re-fetched and its current state is
// applied, stamped with the fetch time; a stale snapshot can then never
// overwrite a newer one.
func ApplyEvent(ctx context.Context, s *store.Store, c Client, plans *config.Plans, ev Event) error {
	switch ev.Type {
	case "customer.subscription.created", "customer.subscription.updated", "customer.subscription.deleted":
	default:
		return nil
	}
	var sub SubscriptionObject
	if err := json.Unmarshal(ev.Data.Object, &sub); err != nil {
		return fmt.Errorf("billing: decode subscription: %w", err)
	}
	at := time.Unix(ev.Created, 0).UTC()
	if c != nil {
		at = s.Now().UTC()
		obj, err := c.Subscription(ctx, sub.ID)
		if err != nil {
			return fmt.Errorf("billing: fetch subscription: %w", err)
		}
		var cur SubscriptionObject
		if err := json.Unmarshal(obj, &cur); err != nil {
			return fmt.Errorf("billing: decode subscription: %w", err)
		}
		if cur.ID != sub.ID || cur.Customer != sub.Customer {
			return fmt.Errorf("billing: fetched subscription %q does not match event", cur.ID)
		}
		sub = cur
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
		EventAt: at,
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

// usagePage is how many usage rows are read per query.
var usagePage = 1000

// ReportUsage sends billable, unreported usage_events to Stripe, one meter
// event per row, timestamped when the usage happened. The identifier is
// derived from the org and row ids alone, so a crash between send and mark resends
// the same identifier and Stripe drops the duplicate.
func ReportUsage(ctx context.Context, s *store.Store, c Client, eventName string) (int, error) {
	if eventName == "" {
		return 0, nil
	}
	sent := 0
	_, err := s.TryAdvisoryLock(ctx, usageLock, func(ctx context.Context) error {
		// Walk every pending row each run, in pages, so a backlog drains in
		// one run and a row Stripe keeps rejecting cannot block later ones.
		var errs []error
		var after int64
		for {
			pending, err := s.PendingUsage(ctx, store.MetricEntries, after, usagePage)
			if err != nil {
				return errors.Join(append(errs, err)...)
			}
			for _, u := range pending {
				after = u.ID
				// The org id is a random UUID, so identifiers stay unique even
				// when several installations share one Stripe account.
				id := fmt.Sprintf("agentledger-usage-%s-%d", u.OrgID, u.ID)
				if err := c.ReportUsage(ctx, eventName, u.StripeCustomerID, u.Quantity, id, u.OccurredAt); err != nil {
					errs = append(errs, fmt.Errorf("usage event %d: %w", u.ID, err))
					continue
				}
				if err := s.MarkUsageReported(ctx, u.ID, id); err != nil {
					errs = append(errs, err)
					continue
				}
				sent++
			}
			if len(pending) < usagePage || ctx.Err() != nil {
				break
			}
		}
		return errors.Join(errs...)
	})
	return sent, err
}
