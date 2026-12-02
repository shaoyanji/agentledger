# Roadmap

## v0.0.1 — the verifiable core

A ledger you can hand to a judge.

- [x] hash-chained append-only ledger
- [x] tamper detection on every entry
- [x] integer micro-unit amounts, no float
- [x] multi-currency totals
- [x] ed25519 identity, save/load
- [x] signed export with digest + signature verification
- [x] `local` and `hedera` chain adapters
- [x] CLI: init, cost, revenue, totals, export, verify

## v0.1.0 — metering, anchoring, surfaces

- [x] `agentledger meter` — price an LLM call from token counts
- [x] built-in price table plus `--price-in`/`--price-out` overrides
- [x] `agentledger meter -- <command>` — run and meter a child process
- [x] `agentledger anchor` — Merkle root over all entries, anchor receipt
- [x] `agentledger prove --seq N` — Merkle inclusion proof for one entry
- [x] verify an anchor receipt offline (`verify --receipt`)
- [x] HTTP API (`/entries`, `/totals`, `/export`, `/verify`, `/healthz`)
- [x] static, dependency-free HTML P&L viewer
- [x] JSON Schema for the export document, kept in sync by a test
- [x] move `internal/` to `pkg/` for external import
- [x] per-entry hash and totals cross-check in export verification

## Phase 1 — hosted, multi-tenant (current)

- [x] `cloud/` module: Postgres schema + versioned SQL migrations, per-agent chains sealed by `pkg/ledger`
- [x] strict tenant isolation (org-scoped queries, composite FKs, append-only triggers)
- [x] email/password (argon2id) + sessions, CSRF, owner/member roles
- [x] `alg_live_` API keys: hashed, shown once, revocable
- [x] `/v1/entries` batched idempotent ingest, `/v1/totals`, `/v1/entries`, `/v1/export`, per-key rate limits
- [x] public verification pages `/v/{token}` + raw export + receipts
- [x] server-rendered dashboard
- [x] Stripe subscriptions, metered usage from `usage_events`, plans in config
- [x] Hedera HCS `anchor.Publisher` + scheduled anchoring (fake-tested; needs live operator credentials)
- [x] `verify --in export.json --receipt receipt.json` (receipt against a grown ledger)
- [x] Go, Python, TypeScript ingest SDKs
- [x] Dockerfile, docker-compose, `.env.example`, CI with Postgres

### Phase 1 non-goals (deferred)

- EVM adapter
- Mobile apps
- SAML / SSO
- SOC 2
- White-labeling
- Email verification, password reset and invitations by email (needs an email provider; members are added by existing-account email for now)
- Distributed (cross-replica) rate limiting

## v0.2.0 — settlement

Actually move money, not just record it.

- [ ] Hedera submitter: create the agent account, submit a transfer, return the tx id
- [x] `anchor.Publisher` implementation that submits the root on chain (Hedera HCS, in `cloud/`)
- [ ] EVM adapter (viem-style ABI calls, USDC transfers)
- [ ] reconcile: given a tx id, confirm the amount and counterparty on chain
- [ ] reject entries whose on-chain reference does not match

## v0.3.0 — deeper metering

- [ ] OpenAI / Anthropic response hooks: capture tokens automatically per call
- [ ] `agentledger run` — a supervisor that meters every child process
- [ ] price table loaded from a config file, with a `prices` subcommand
- [ ] budget alerts: fail a command when a category exceeds a threshold

## v0.4.0 — surfaces

- [ ] GitHub Action that verifies an exported ledger on every PR
- [ ] Nix-built, reproducible viewer build
- [ ] `agentledger verify --batch` for a directory of exports

## Explicitly out of scope

- Custody. This tool never holds funds and never signs transfers in v0.x.
- Price feeds. Entries carry the amount and currency the caller states; conversion is the caller's problem.
- Being a general accounting system. Double-entry, invoices and tax are someone else's project.
