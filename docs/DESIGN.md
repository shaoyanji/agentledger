# agentledger cloud — Phase 1 design

Status: proposed, Phase 1. This document is the reviewable direction for turning
the `agentledger` library and CLI into a hosted, multi-tenant product without
weakening the thing that makes it worth trusting: anyone can verify an agent's
books offline with one command.

## 1. Goals and non-goals

**Goals**

- Agents push cost/revenue entries to a hosted API with an API key.
- Every agent keeps its own hash chain, built by the same `pkg/ledger` code the CLI uses.
- Any agent's books can be shared as a public link (`/v/<token>`) that a judge or
  counterparty can check, and whose raw document (`/v/<token>/export.json`)
  passes `agentledger verify --in` unchanged.
- Merkle roots are anchored on Hedera on a schedule, so history cannot be
  rewritten quietly even by the operator.
- Tenants pay through Stripe; the product meters its own usage from an
  append-only `usage_events` table.

**Non-goals (Phase 1)**: EVM adapter, mobile, SAML/SSO, SOC 2, white-labelling,
client-side (agent-held) signing keys, multi-region. See `ROADMAP.md`.

## 2. Repository layout

```
go.mod                 module github.com/shaoyanji/agentledger   (Go 1.23, zero deps — unchanged)
pkg/…                  library, public API unchanged; small additive helpers only
cmd/agentledger        CLI, unchanged behaviour; `verify --in X --receipt Y` added
cloud/go.mod           module github.com/shaoyanji/agentledger/cloud (Go 1.26, has deps)
cloud/cmd/agentledger-cloud   server binary: serve | migrate | anchor-once | report-usage-once
cloud/migrations/*.sql plain, numbered, forward-only SQL
cloud/internal/…       config, db, store, auth, ratelimit, ingest, web, billing, anchoring, hedera
sdk/go → pkg/client    stdlib-only Go client in the root module
sdk/python, sdk/typescript
```

**Decision: a nested Go module for the hosted service.** The library's zero-dependency
property is part of the trust story — an auditor can read every line that touches a
hash. The hosted service needs Postgres, argon2id and the Hedera SDK. Putting those
in a separate module (`cloud/`, wired with a `replace ../` directive) keeps
`go get github.com/shaoyanji/agentledger` dependency-free. Tradeoff: two `go.mod`
files and two CI jobs; `go install …/cloud/...@version` is not supported because of
the `replace` (the service ships as a container).

**Decision: Go 1.26 for `cloud/`, Go 1.23 kept for the library.** Go 1.23 is out of
security support, and current `pgx`, `x/crypto` and the Hiero/Hedera SDK require
≥1.25/1.26. A network-facing, money-adjacent service should run a supported
toolchain; the library keeps its 1.23 floor so existing users are not forced to
upgrade.

## 3. Architecture

```
            agents (SDKs / curl)                       browsers
                   │ Bearer alg_live_…                    │ cookie session + CSRF
                   ▼                                      ▼
   ┌──────────────────────── agentledger-cloud (single Go binary) ─────────────────────┐
   │  /v1/*  ingest API      /app/*  dashboard      /v/:token  public verify   /  landing │
   │      │ rate limit (per key)   │ auth+role            │ no auth, capability URL      │
   │      ▼                        ▼                      ▼                              │
   │  store (pgx, explicit SQL, every query carries org_id)                              │
   │      │  ledger.Seal → hash chain     export.Build/Sign/Verify     merkle/anchor     │
   │  background: anchor scheduler (advisory lock) · usage reporter → Stripe             │
   └──────────────┬───────────────────────────────────────┬──────────────────────────────┘
                  ▼                                       ▼
              Postgres                         Hedera HCS (topic message)   Stripe
```

One binary, stateless except for an in-process rate limiter. Background jobs run in
the same process behind Postgres advisory locks so running N replicas is safe;
they can also be invoked once from cron (`anchor-once`, `report-usage-once`).

## 4. Data model

All money columns are `BIGINT` micro-units. There is no `NUMERIC`, `REAL` or
`DOUBLE` column anywhere in the schema, and a test asserts that.

| Table | Purpose | Key columns |
| --- | --- | --- |
| `organizations` | tenant | `id`, `name`, `plan` (config id), `stripe_customer_id` |
| `users` | person | `id`, `email` (citext-style lower unique), `password_hash` (argon2id PHC) |
| `memberships` | user ↔ org | `(org_id, user_id)` PK, `role` ∈ {owner, member} |
| `sessions` | browser login | `id_hash` (sha256 of cookie token), `user_id`, `csrf_token`, `expires_at` |
| `agents` | one hash chain | `id`, `org_id`, `name`, `signing_key_enc` (AES-GCM sealed ed25519 seed), `public_key`, `public_token`, `head_seq`, `head_hash`, `chain`, `account` |
| `api_keys` | machine ingest | `id`, `org_id`, `agent_id`, `prefix`, `key_hash` (sha256, unique), `revoked_at`, `last_used_at` |
| `ledger_entries` | the chain | `(agent_id, seq)` PK, `org_id`, `time`, `kind`, `amount_micros BIGINT`, `currency`, `category`, `memo`, `ref`, `prev_hash`, `hash`, `idempotency_key` (unique per agent), `request_fingerprint` |
| `anchors` | receipts | `id`, `org_id`, `agent_id`, `root`, `entries`, `head_hash`, `chain`, `network`, `tx_id`, `explorer_url`, `receipt JSONB` (the exact `anchor.Receipt`) |
| `subscriptions` | Stripe mirror | `org_id` unique, `stripe_subscription_id`, `plan`, `status`, `current_period_end` |
| `usage_events` | own metering | `id`, `org_id`, `agent_id`, `api_key_id`, `metric`, `quantity BIGINT`, `occurred_at`, `reported_at` |
| `webhook_events` | Stripe dedupe | `id` (Stripe event id) PK |

Integrity enforced in the database, not only in Go:

- Composite foreign keys `(org_id, agent_id) → agents(org_id, id)` on
  `ledger_entries`, `api_keys`, `anchors` and `usage_events`, so a row cannot
  point at another tenant's agent even if application code is wrong.
- `ledger_entries` and `anchors` have `BEFORE UPDATE OR DELETE` triggers that
  raise. The ledger is append-only at the storage layer.
- `CHECK (amount_micros > 0)`, `CHECK (kind IN ('cost','revenue'))`, `CHECK (seq >= 0)`.

Migrations are numbered `.sql` files embedded in the binary and applied in order
inside a transaction under an advisory lock, recorded in `schema_migrations`.
No ORM. `agentledger-cloud migrate` runs them explicitly; `serve` refuses to start
on an out-of-date schema unless `AGENTLEDGER_AUTO_MIGRATE=1`.

## 5. The hash chain in Postgres

**Decision: the chain is built in Go by `pkg/ledger`, never in SQL.** A new,
additive function `ledger.Seal(e Entry, seq uint64, prevHash string) (Entry, error)`
does exactly what `(*Ledger).Append` does to one entry (validate, set `Seq` and
`PrevHash`, compute `Hash`) without touching a file; `Append` is refactored to call
it, so the CLI and the server share one code path. `ledger.FromEntries` builds an
in-memory `*Ledger` so `export.Build` and `anchor.Receipt.Verify` work unchanged on
rows read from the database.

Append transaction, per batch:

1. `SELECT … FROM agents WHERE id=$1 AND org_id=$2 FOR UPDATE` — serialises writers
   per agent (not per tenant, not globally).
2. Look up every idempotency key in the batch. Known key + same fingerprint →
   return the stored entry (`replayed: true`). Known key + different fingerprint →
   409 for the whole batch.
3. `ledger.Seal` each new entry from `(head_seq, head_hash)`; insert rows; update
   the agent head; insert one `usage_events` row with the count of *new* entries.
4. Commit. Either the whole batch lands or none of it does.

**Gotcha handled:** Postgres `timestamptz` has microsecond precision and the
canonical hash uses RFC 3339 nanoseconds. Times are truncated to the microsecond
*before* sealing so a row read back hashes identically. Entry time is server time
(the moment the ledger accepted it); the client's own timestamp can go in `memo`.

Reads recompute: the public page and `/v1/export` call `export.Build`, which runs
`Verify` over every row. If anyone edits a row in the database, the public page
shows **FAIL**, and the anchored Merkle root on Hedera no longer matches.

## 6. Signing

Each agent gets an ed25519 keypair at creation. The seed is sealed with AES-256-GCM
under `AGENTLEDGER_MASTER_KEY` (32 bytes, base64, from env) with the agent id as
associated data, so a seed copied to another agent's row fails to open.

Tradeoff, stated plainly in the docs: a hosted signature attests "agentledger cloud
received these entries in this order", not "the agent itself signed them". The
operator could in principle sign a fabricated history; the defence is the Hedera
anchor (an independent, timestamped commitment) plus the open-source verifier.
Agent-held keys (client-side signing of each entry, server countersigns) are the
Phase 2 answer.

## 7. Authentication and authorisation

| Surface | Credential | Storage |
| --- | --- | --- |
| Dashboard | email + password → session cookie | argon2id (m=19 MiB, t=2, p=1, OWASP floor; configurable), PHC string |
| Ingest | `Authorization: Bearer alg_live_<43 chars base64url>` | sha256(key) unique index; first 12 chars kept as display prefix |
| Public page | unguessable 128-bit token in the URL | plain (it is a capability for public data); rotatable, revocable |

- Session cookie: `__Host-agentledger_session`, `Secure; HttpOnly; SameSite=Lax; Path=/`,
  random 256-bit token, only its sha256 stored. 14-day absolute expiry. Logout
  deletes the row. (`AGENTLEDGER_INSECURE_COOKIES=1` drops `Secure`/`__Host-` for
  plain-http local dev only.)
- CSRF: every state-changing dashboard form carries a per-session synchroniser
  token compared in constant time; pre-login forms (signup/login) use a
  double-submit cookie. All non-API POSTs also require `Origin` (or `Referer`)
  to match `AGENTLEDGER_BASE_URL`.
- Login: identical work and identical error for unknown email vs wrong password
  (a dummy argon2id hash is verified on the miss path); per-IP and per-email rate limits.
- API keys are bound to **one agent**. A leaked key can append to and read one
  chain, nothing else. Shown once at creation; revocation takes effect on the next
  request (no cache).
- Roles: `owner` manages agents, keys, members, sharing and billing; `member` can
  read everything in the org. Checked in one middleware helper and tested per route.
- Tenant isolation: the org id comes from the session or the API key row, never from
  the request. Every store function takes `orgID` and every SQL statement filters
  on it; cross-tenant access returns 404 (not 403) so ids cannot be probed.
  Integration tests attempt cross-tenant reads/writes on every route.
- SQL injection: pgx placeholders only; no string-built SQL.
- Security headers on every response: strict CSP (`default-src 'none'` plus
  self-hosted styles; no inline script on public pages), `X-Frame-Options: DENY`,
  `Referrer-Policy: no-referrer` on `/v/…` (the token is in the URL),
  `X-Content-Type-Options: nosniff`, HSTS when `BASE_URL` is https.

## 8. Ingest API

```
POST /v1/entries      {"entries":[{"kind":"cost","amount":"0.0042","currency":"USD",
                       "category":"llm.tokens","memo":"…","ref":"…","idempotency_key":"…"}]}
GET  /v1/entries?limit=&offset=&kind=&category=
GET  /v1/totals
GET  /v1/export       signed export.Document (same schema as the CLI)
```

- `amount` is a **decimal string** (`^[0-9]+(\.[0-9]{1,6})?$`), parsed with integer
  arithmetic and overflow checks into micro-units. A JSON number is rejected with
  422, so a float can never enter the books by accident. Responses carry both
  `amount_micros` (integer) and `amount` (string).
- Batch ≤ 500 entries, body ≤ 1 MiB, all-or-nothing validation with per-index errors.
- `idempotency_key` is required per entry (1–200 printable chars) and unique per agent.
- Rate limiting: token bucket per API key (default 20 req/s, burst 40, env-tunable),
  `429` with `Retry-After` and `RateLimit-*` headers. In-process: with N replicas the
  effective limit is N×; acceptable for Phase 1, Redis/PG-backed limiter on the roadmap.
- Plan gating: before appending, count this month's `usage_events` for the org; a
  free-tier org over its cap gets `402 Payment Required` with a JSON error naming the
  limit. Agent-count caps are enforced at agent creation.

## 9. Public verification (the growth loop)

`GET /v/<token>` is server-rendered, has no JavaScript, and prints cleanly. It shows:

- a large **PASS / FAIL** computed by `export.Document.Verify()` on a freshly built,
  freshly signed document — the same five checks as the CLI, with every problem listed;
- agent name, public key (full hex), digest, Merkle root, entry count, generated-at;
- totals per currency, the entry table (seq, time, kind, category, amount, ref, hash);
- anchor history: root, entries covered, network, tx id, HashScan link, and whether
  each receipt still verifies against the current chain prefix;
- a "verify it yourself" box with the exact commands:

  ```
  curl -sO https://<host>/v/<token>/export.json
  agentledger verify --in export.json
  agentledger verify --in export.json --receipt receipt.json
  ```

`GET /v/<token>/export.json` returns the raw signed document, and
`/v/<token>/anchors/<id>.json` returns an exact `anchor.Receipt`.

**CLI extension:** `agentledger verify --in doc.json --receipt r.json` checks the
receipt against the first `r.entries` entries of a verified document. A receipt for
an earlier head still commits to that prefix, so older anchors stay checkable as the
ledger grows. `verify --receipt` alone keeps its existing semantics (local ledger,
exact head).

## 10. Anchoring

`hedera.Publisher` implements `anchor.Publisher` with the Hiero/Hedera Go SDK:
it submits a `TopicMessageSubmitTransaction` to an HCS topic whose message is
`{"v":1,"type":"agentledger.anchor","root":…,"entries":N}` and returns the
transaction id and HashScan URL. The SDK call sits behind a small `submitter`
interface so tests use a fake and never touch the network.

Scheduler: every `AGENTLEDGER_ANCHOR_INTERVAL` (default 1h), under an advisory lock,
for each agent whose `head_seq+1` exceeds its last anchored count: compute the root
over stored hashes, verify the chain, publish, store the receipt. If Hedera env vars
are absent the publisher is `local` and receipts are labelled "not on-chain" in the UI.

Required env for live anchoring: `HEDERA_NETWORK`, `HEDERA_OPERATOR_ID`,
`HEDERA_OPERATOR_KEY`, `HEDERA_TOPIC_ID`.

## 11. Billing

- Plans live in a JSON file (`AGENTLEDGER_PLANS_FILE`, example in
  `cloud/config/plans.example.json`): id, display name, display price, Stripe
  price ids, `max_agents`, `entries_per_month`, `metered`. **No price is in Go source.**
- Checkout and Customer Portal via Stripe-hosted pages (no card data touches us).
- `POST /stripe/webhook` verifies `Stripe-Signature` (HMAC-SHA256, 5-minute tolerance,
  constant-time compare), re-fetches the subscription from Stripe (events are
  unordered and only second-resolution), mirrors
  `customer.subscription.{created,updated,deleted}` into `subscriptions` /
  `organizations.plan`, and only then records the event id for dedupe, so a crash
  can cause a harmless re-apply but never a lost change. Orgs with a live
  subscription change plans through the Customer Portal, never a second Checkout.
- Usage: `usage_events` is the source of truth. Each row is marked `billable` at
  ingest (the org had a live subscription then). The reporter sends one Stripe
  Billing Meter event per row, timestamped with the row's `occurred_at` and
  identified by `agentledger-usage-<id>`, so retries are deduped by Stripe, rows that
  commit late are never skipped, usage lands in the period it happened, and a
  cancellation before the next run does not drop paid usage. Replayed (idempotent)
  entries are not counted — the product only bills for entries it actually appended.
- The Stripe client is a ~small interface over `net/http` (form-encoded REST), with a
  fake in tests. No live keys are needed to run the test suite.

## 12. Dashboard

Server-rendered `html/template`, same visual language as the existing viewer
(monospace, restrained, automatic dark/light). Pages: agents list with usage vs
plan, per-agent P&L/entries/anchors, sharing toggle, API keys (create → shown once,
revoke), members (owner adds an existing user by email), billing.

## 13. Deploy

Multi-stage `Dockerfile` → distroless static image running as non-root.
`docker-compose.yml` with Postgres 17. All configuration via env (`.env.example`).
Hosting target is the owner's decision; the doc lists Fly.io/Render/any VM with
managed Postgres as equivalent options.

## 14. Risks and open questions

- **Custodial signing** (section 6) is the biggest trust caveat; it is disclosed on
  the public page itself, and the Hedera anchor is the mitigation.
- **Export size**: Phase 1 builds the whole document in memory. Fine to ~10^5
  entries per agent; streaming exports and periodic checkpoint roots come later.
- **In-process rate limiting** is per replica.
- **Owner decisions**: hosting target, live Stripe keys and price ids, plan
  numbers, Hedera operator account and topic, the public domain.
