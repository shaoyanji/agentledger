-- agentledger cloud: initial multi-tenant schema.
-- Money is always BIGINT micro-units. No NUMERIC/REAL/DOUBLE columns.

CREATE FUNCTION agentledger_append_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'agentledger: % is append-only', TG_TABLE_NAME
    USING ERRCODE = 'restrict_violation';
END
$$;

CREATE TABLE organizations (
  id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name               text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
  plan               text NOT NULL,
  stripe_customer_id text UNIQUE,
  created_at         timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE users (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  email         text NOT NULL CHECK (length(email) BETWEEN 3 AND 254),
  password_hash text NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX users_email_key ON users (lower(email));

CREATE TABLE memberships (
  org_id     uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  role       text NOT NULL CHECK (role IN ('owner', 'member')),
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (org_id, user_id)
);
CREATE INDEX memberships_user_idx ON memberships (user_id);

CREATE TABLE sessions (
  id_hash    bytea PRIMARY KEY CHECK (length(id_hash) = 32),
  user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  csrf_token text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL
);
CREATE INDEX sessions_user_idx ON sessions (user_id);
CREATE INDEX sessions_expiry_idx ON sessions (expires_at);

CREATE TABLE agents (
  id              uuid PRIMARY KEY,
  org_id          uuid NOT NULL REFERENCES organizations (id),
  name            text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  chain           text NOT NULL DEFAULT '',
  account         text NOT NULL DEFAULT '',
  public_key      text NOT NULL CHECK (public_key ~ '^[0-9a-f]{64}$'),
  signing_key_enc bytea NOT NULL,
  public_token    text UNIQUE,
  head_seq        bigint NOT NULL DEFAULT -1 CHECK (head_seq >= -1),
  head_hash       text NOT NULL DEFAULT '',
  created_at      timestamptz NOT NULL DEFAULT now(),
  UNIQUE (org_id, id),
  UNIQUE (org_id, name)
);

CREATE TABLE api_keys (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id       uuid NOT NULL,
  agent_id     uuid NOT NULL,
  name         text NOT NULL DEFAULT '' CHECK (length(name) <= 100),
  prefix       text NOT NULL,
  key_hash     bytea NOT NULL UNIQUE CHECK (length(key_hash) = 32),
  created_by   uuid REFERENCES users (id) ON DELETE SET NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  last_used_at timestamptz,
  revoked_at   timestamptz,
  FOREIGN KEY (org_id, agent_id) REFERENCES agents (org_id, id)
);
CREATE INDEX api_keys_agent_idx ON api_keys (org_id, agent_id);

CREATE TABLE ledger_entries (
  org_id              uuid NOT NULL,
  agent_id            uuid NOT NULL,
  seq                 bigint NOT NULL CHECK (seq >= 0),
  time                timestamptz NOT NULL,
  kind                text NOT NULL CHECK (kind IN ('cost', 'revenue')),
  amount_micros       bigint NOT NULL CHECK (amount_micros > 0),
  currency            text NOT NULL CHECK (currency ~ '^[A-Z]{3,8}$'),
  category            text NOT NULL,
  memo                text NOT NULL DEFAULT '',
  ref                 text NOT NULL DEFAULT '',
  prev_hash           text NOT NULL,
  hash                text NOT NULL CHECK (hash ~ '^[0-9a-f]{64}$'),
  idempotency_key     text NOT NULL,
  request_fingerprint bytea NOT NULL,
  api_key_id          uuid REFERENCES api_keys (id),
  created_at          timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (agent_id, seq),
  UNIQUE (agent_id, idempotency_key),
  FOREIGN KEY (org_id, agent_id) REFERENCES agents (org_id, id)
);
CREATE INDEX ledger_entries_org_idx ON ledger_entries (org_id, agent_id, seq);

CREATE TRIGGER ledger_entries_append_only
  BEFORE UPDATE OR DELETE ON ledger_entries
  FOR EACH ROW EXECUTE FUNCTION agentledger_append_only();
CREATE TRIGGER ledger_entries_no_truncate
  BEFORE TRUNCATE ON ledger_entries
  FOR EACH STATEMENT EXECUTE FUNCTION agentledger_append_only();

CREATE TABLE anchors (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id       uuid NOT NULL,
  agent_id     uuid NOT NULL,
  root         text NOT NULL CHECK (root ~ '^[0-9a-f]{64}$'),
  entries      bigint NOT NULL CHECK (entries > 0),
  head_hash    text NOT NULL,
  chain        text NOT NULL,
  network      text NOT NULL DEFAULT '',
  tx_id        text NOT NULL DEFAULT '',
  explorer_url text NOT NULL DEFAULT '',
  receipt      jsonb NOT NULL,
  anchored_at  timestamptz NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (org_id, agent_id) REFERENCES agents (org_id, id)
);
CREATE INDEX anchors_agent_idx ON anchors (org_id, agent_id, entries DESC);

CREATE TRIGGER anchors_append_only
  BEFORE UPDATE OR DELETE ON anchors
  FOR EACH ROW EXECUTE FUNCTION agentledger_append_only();
CREATE TRIGGER anchors_no_truncate
  BEFORE TRUNCATE ON anchors
  FOR EACH STATEMENT EXECUTE FUNCTION agentledger_append_only();

CREATE TABLE subscriptions (
  org_id                 uuid PRIMARY KEY REFERENCES organizations (id) ON DELETE CASCADE,
  stripe_subscription_id text NOT NULL UNIQUE,
  stripe_customer_id     text NOT NULL,
  plan                   text NOT NULL,
  status                 text NOT NULL,
  started_at             timestamptz,
  current_period_end     timestamptz,
  cancel_at_period_end   boolean NOT NULL DEFAULT false,
  last_event_at          timestamptz NOT NULL,
  updated_at             timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE usage_events (
  id          bigserial PRIMARY KEY,
  org_id      uuid NOT NULL REFERENCES organizations (id),
  agent_id    uuid,
  api_key_id  uuid REFERENCES api_keys (id),
  metric      text NOT NULL,
  quantity    bigint NOT NULL CHECK (quantity > 0),
  occurred_at timestamptz NOT NULL DEFAULT now(),
  report_id   text,
  reported_at timestamptz,
  FOREIGN KEY (org_id, agent_id) REFERENCES agents (org_id, id)
);
CREATE INDEX usage_events_org_time_idx ON usage_events (org_id, metric, occurred_at);
CREATE INDEX usage_events_unreported_idx ON usage_events (org_id) WHERE reported_at IS NULL;

CREATE TABLE webhook_events (
  id          text PRIMARY KEY,
  type        text NOT NULL,
  received_at timestamptz NOT NULL DEFAULT now()
);
