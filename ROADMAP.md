# Roadmap

## v0.0.1 — current

The verifiable core. A ledger you can hand to a judge.

- [x] hash-chained append-only ledger
- [x] tamper detection on every entry
- [x] integer micro-unit amounts, no float
- [x] multi-currency totals
- [x] ed25519 identity, save/load
- [x] signed export with digest + signature verification
- [x] `local` and `hedera` chain adapters
- [x] CLI: init, cost, revenue, totals, export, verify

## v0.1.0 — metering

Make recording costs automatic instead of manual.

- [ ] `agentledger meter` — wrap a command, record its wall time and exit code
- [ ] OpenAI / Anthropic response hooks: tokens in, tokens out, cost per call
- [ ] generic `--cost-per-1k-tokens` config so any provider works
- [ ] `agentledger run` — a supervisor that meters every child process
- [ ] move `internal/` to `pkg/` for external import
- [ ] JSON Schema for the export document

## v0.2.0 — settlement

Actually move money, not just record it.

- [ ] Hedera submitter: create the agent account, submit a transfer, return the tx id
- [ ] EVM adapter (viem-style ABI calls, USDC transfers)
- [ ] reconcile: given a tx id, confirm the amount and counterparty on chain
- [ ] reject entries whose on-chain reference does not match

## v0.3.0 — anchoring

Make the ledger head impossible to rewrite after the fact.

- [ ] Merkle root over all entries, anchored on chain at a configurable cadence
- [ ] `agentledger anchor` — publish the root, store the receipt
- [ ] `agentledger prove --seq N` — Merkle inclusion proof for one entry
- [ ] verify an anchor receipt offline

## v0.4.0 — surfaces

- [ ] HTTP API (`/entries`, `/totals`, `/export`, `/verify`)
- [ ] static HTML P&L viewer, Nix-built and reproducible
- [ ] GitHub Action that verifies an exported ledger on every PR

## Explicitly out of scope

- Custody. This tool never holds funds and never signs transfers in v0.x.
- Price feeds. Entries carry the amount and currency the caller states; conversion is the caller's problem.
- Being a general accounting system. Double-entry, invoices and tax are someone else's project.
