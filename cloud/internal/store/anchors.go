package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/shaoyanji/agentledger/pkg/anchor"
)

// Anchor is a stored receipt.
type Anchor struct {
	ID        string
	OrgID     string
	AgentID   string
	Receipt   anchor.Receipt
	CreatedAt time.Time
}

// InsertAnchor stores the exact receipt.
func (s *Store) InsertAnchor(ctx context.Context, orgID, agentID string, r anchor.Receipt) (Anchor, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return Anchor{}, err
	}
	a := Anchor{OrgID: orgID, AgentID: agentID, Receipt: r}
	err = s.pool.QueryRow(ctx, `INSERT INTO anchors (org_id, agent_id, root, entries, head_hash, chain, network,
		tx_id, explorer_url, receipt, anchored_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING id, created_at`, orgID, agentID, r.Root, r.Entries, r.HeadHash, r.Chain, r.Network, r.TxID,
		r.ExplorerURL, raw, r.AnchoredAt).Scan(&a.ID, &a.CreatedAt)
	return a, err
}

func collectAnchors(rows pgx.Rows) ([]Anchor, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Anchor, error) {
		var a Anchor
		var raw []byte
		if err := r.Scan(&a.ID, &a.OrgID, &a.AgentID, &raw, &a.CreatedAt); err != nil {
			return a, err
		}
		return a, json.Unmarshal(raw, &a.Receipt)
	})
}

// Anchors lists an agent's receipts, newest first.
func (s *Store) Anchors(ctx context.Context, orgID, agentID string, limit int) ([]Anchor, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `SELECT id, org_id, agent_id, receipt, created_at FROM anchors
		WHERE org_id = $1 AND agent_id = $2 ORDER BY entries DESC, created_at DESC LIMIT $3`, orgID, agentID, limit)
	if err != nil {
		return nil, err
	}
	return collectAnchors(rows)
}

// Anchor returns one receipt of an agent.
func (s *Store) Anchor(ctx context.Context, orgID, agentID, anchorID string) (Anchor, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, org_id, agent_id, receipt, created_at FROM anchors
		WHERE org_id = $1 AND agent_id = $2 AND id = $3`, orgID, agentID, anchorID)
	if err != nil {
		return Anchor{}, err
	}
	as, err := collectAnchors(rows)
	if err != nil {
		return Anchor{}, err
	}
	if len(as) == 0 {
		return Anchor{}, ErrNotFound
	}
	return as[0], nil
}

// AnchorCandidate is an agent with entries not yet covered by an anchor.
type AnchorCandidate struct {
	OrgID, AgentID string
	Entries        int64
}

// AgentsNeedingAnchor finds agents whose chain grew since the last anchor.
func (s *Store) AgentsNeedingAnchor(ctx context.Context, limit int) ([]AnchorCandidate, error) {
	rows, err := s.pool.Query(ctx, `SELECT a.org_id, a.id, a.head_seq + 1 FROM agents a
		WHERE a.head_seq >= 0 AND a.head_seq + 1 > coalesce(
			(SELECT max(entries) FROM anchors n WHERE n.org_id = a.org_id AND n.agent_id = a.id), 0)
		ORDER BY a.created_at LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (AnchorCandidate, error) {
		var c AnchorCandidate
		err := r.Scan(&c.OrgID, &c.AgentID, &c.Entries)
		return c, err
	})
}

// UsageThisMonth sums a metric for the org's current UTC month.
func (s *Store) UsageThisMonth(ctx context.Context, orgID, metric string) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `SELECT coalesce(sum(quantity), 0) FROM usage_events
		WHERE org_id = $1 AND metric = $2 AND occurred_at >= $3`, orgID, metric, MonthStart(s.now())).Scan(&n)
	return n, err
}

// UsageEvent is one billable usage row not yet sent to Stripe.
type UsageEvent struct {
	ID               int64
	OrgID            string
	StripeCustomerID string
	Quantity         int64
	OccurredAt       time.Time
}

// PendingUsage returns up to limit billable, unreported events with id
// greater than afterID, oldest first. Each row is reported on its own with its own time and a stable
// identifier, so retries and late-committing rows can never be counted twice
// or skipped, and usage lands in the billing period it happened in.
func (s *Store) PendingUsage(ctx context.Context, metric string, afterID int64, limit int) ([]UsageEvent, error) {
	if limit <= 0 {
		limit = 1000
	}
	rows, err := s.pool.Query(ctx, `SELECT u.id, u.org_id, o.stripe_customer_id, u.quantity, u.occurred_at
		FROM usage_events u JOIN organizations o ON o.id = u.org_id
		WHERE u.billable AND u.reported_at IS NULL AND u.metric = $1 AND o.stripe_customer_id IS NOT NULL AND u.id > $3
		ORDER BY u.id LIMIT $2`, metric, limit, afterID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (UsageEvent, error) {
		var u UsageEvent
		err := r.Scan(&u.ID, &u.OrgID, &u.StripeCustomerID, &u.Quantity, &u.OccurredAt)
		return u, err
	})
}

// MarkUsageReported stamps one event with the identifier it was sent under.
// usage_events.quantity is never changed; only report bookkeeping is.
func (s *Store) MarkUsageReported(ctx context.Context, id int64, reportID string) error {
	_, err := s.pool.Exec(ctx, `UPDATE usage_events SET reported_at = $3, report_id = $2
		WHERE id = $1 AND reported_at IS NULL`, id, reportID, s.now())
	return err
}

// Subscription mirrors a Stripe subscription.
type Subscription struct {
	OrgID                string
	StripeSubscriptionID string
	StripeCustomerID     string
	Plan                 string
	Status               string
	CurrentPeriodEnd     *time.Time
	CancelAtPeriodEnd    bool
	StartedAt            *time.Time
	EventAt              time.Time
}

// Active reports whether the subscription entitles the org to its plan.
func (s Subscription) Active() bool {
	switch s.Status {
	case "active", "trialing", "past_due":
		return true
	}
	return false
}

// ApplySubscription upserts the mirror and the org plan, ignoring events
// older than the last one applied (Stripe does not guarantee ordering).
func (s *Store) ApplySubscription(ctx context.Context, sub Subscription, fallbackPlan string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO subscriptions (org_id, stripe_subscription_id, stripe_customer_id, plan, status,
			current_period_end, cancel_at_period_end, last_event_at, updated_at, started_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (org_id) DO UPDATE SET stripe_subscription_id = excluded.stripe_subscription_id,
				stripe_customer_id = excluded.stripe_customer_id, plan = excluded.plan, status = excluded.status,
				current_period_end = excluded.current_period_end, cancel_at_period_end = excluded.cancel_at_period_end,
				last_event_at = excluded.last_event_at, updated_at = excluded.updated_at,
				started_at = excluded.started_at
			WHERE subscriptions.last_event_at <= excluded.last_event_at
				-- A late event for a replaced subscription must not end the live one.
				AND (subscriptions.stripe_subscription_id = excluded.stripe_subscription_id
					OR subscriptions.status NOT IN ('active', 'trialing', 'past_due')
					OR excluded.status IN ('active', 'trialing', 'past_due'))`,
			sub.OrgID, sub.StripeSubscriptionID, sub.StripeCustomerID, sub.Plan, sub.Status,
			sub.CurrentPeriodEnd, sub.CancelAtPeriodEnd, sub.EventAt, s.now(), sub.StartedAt)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		plan := fallbackPlan
		if sub.Active() {
			plan = sub.Plan
		}
		if _, err := tx.Exec(ctx, `UPDATE organizations SET plan = $2 WHERE id = $1`, sub.OrgID, plan); err != nil {
			return err
		}
		if sub.Active() && sub.StartedAt != nil {
			// Usage ingested after the subscription started but before its
			// webhook arrived belongs to the paid period. Stripe's start time
			// has whole-second resolution, so the start second itself is
			// ambiguous and is left free rather than risk billing free usage.
			_, err = tx.Exec(ctx, `UPDATE usage_events SET billable = true
				WHERE org_id = $1 AND NOT billable AND reported_at IS NULL AND occurred_at >= $2`,
				sub.OrgID, sub.StartedAt.Truncate(time.Second).Add(time.Second))
		}
		return err
	})
}

// SubscriptionFor returns the org's subscription mirror.
func (s *Store) SubscriptionFor(ctx context.Context, orgID string) (Subscription, error) {
	var sub Subscription
	err := s.pool.QueryRow(ctx, `SELECT org_id, stripe_subscription_id, stripe_customer_id, plan, status,
		current_period_end, cancel_at_period_end, last_event_at FROM subscriptions WHERE org_id = $1`, orgID).
		Scan(&sub.OrgID, &sub.StripeSubscriptionID, &sub.StripeCustomerID, &sub.Plan, &sub.Status,
			&sub.CurrentPeriodEnd, &sub.CancelAtPeriodEnd, &sub.EventAt)
	return sub, notFound(err)
}

// RecordWebhookEvent returns false if the event id was already processed.
func (s *Store) RecordWebhookEvent(ctx context.Context, id, typ string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `INSERT INTO webhook_events (id, type) VALUES ($1, $2) ON CONFLICT DO NOTHING`, id, typ)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ForgetWebhookEvent removes a dedupe row so Stripe's retry is processed
// after a handler failure.
func (s *Store) ForgetWebhookEvent(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM webhook_events WHERE id = $1`, id)
	return err
}

// TryAdvisoryLock runs fn only if this process wins the named lock.
func (s *Store) TryAdvisoryLock(ctx context.Context, key int64, fn func(context.Context) error) (bool, error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Release()
	var ok bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&ok); err != nil || !ok {
		return false, err
	}
	defer conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, key) //nolint:errcheck
	return true, fn(ctx)
}
