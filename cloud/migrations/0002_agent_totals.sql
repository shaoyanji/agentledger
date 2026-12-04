-- Running per-agent totals, so an append that would push a currency's
-- revenue or cost past int64 micro-units is rejected instead of wrapping.
CREATE TABLE agent_totals (
  org_id        uuid NOT NULL,
  agent_id      uuid NOT NULL,
  currency      text NOT NULL,
  kind          text NOT NULL CHECK (kind IN ('cost', 'revenue')),
  amount_micros bigint NOT NULL CHECK (amount_micros >= 0),
  PRIMARY KEY (agent_id, currency, kind),
  FOREIGN KEY (org_id, agent_id) REFERENCES agents (org_id, id)
);

INSERT INTO agent_totals (org_id, agent_id, currency, kind, amount_micros)
SELECT org_id, agent_id, currency, kind, sum(amount_micros)::bigint
FROM ledger_entries GROUP BY org_id, agent_id, currency, kind;
