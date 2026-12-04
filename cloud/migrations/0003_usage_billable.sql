-- Whether a usage event is billable is decided when it happens (the org had
-- a live paid subscription), not when the reporter runs, so a cancellation
-- or resubscription before the next run can neither drop nor wrongly bill it.
ALTER TABLE usage_events ADD COLUMN billable boolean NOT NULL DEFAULT false;

UPDATE usage_events u SET billable = true
FROM subscriptions s
WHERE s.org_id = u.org_id AND u.reported_at IS NULL
  AND s.status IN ('active', 'trialing', 'past_due')
  AND (s.started_at IS NULL OR u.occurred_at >= s.started_at);
UPDATE usage_events SET billable = true
WHERE reported_at IS NOT NULL AND report_id IS DISTINCT FROM 'pre-subscription';

CREATE INDEX usage_events_billable_pending_idx ON usage_events (id) WHERE billable AND reported_at IS NULL;
