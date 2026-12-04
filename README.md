# agentledger

**Verifiable books for autonomous agents.**

An agent that earns and spends money needs a ledger a third party can check. `agentledger` gives any agent its own account, meters every cost as a line item, records every payment as revenue, and exports a signed, tamper-evident P&L that a judge, auditor or counterparty can verify without trusting you.

```
$ agentledger init --agent demo-agent --chain hedera:testnet:0.0.1234
$ agentledger revenue --amount 12.50 --category payment.in --ref 0.0.1234@1700000000.000000000
$ agentledger meter --model claude-sonnet-4-5 --in 1200 --out 400 --category llm.tokens
$ agentledger totals
USD  revenue 12.5  cost 0.0096  net 12.4904  (2 entries)
$ agentledger export --out pnl.json
$ agentledger verify --in pnl.json
pnl.json OK — 2 entries, digest b1c129a1253a…
  merkle root 4f2c8d1e9a77…
  USD net 12.4904 (2 entries)
```

## Why

Agent hackathons and grants increasingly require that an agent "earn and spend" with a ledger someone else can audit — on Hedera, revenue and cost must be verifiable on HashScan, and external revenue must not come from the builder's own wallets. There is no reusable library for that. This is it.

The design goal is narrow and boring on purpose: **a judge should be able to verify your agent's books with one command and no trust in you.**

## How verification works

Five independent checks, all offline:

1. **Hash chain.** Every entry stores the hash of the previous entry. Recomputing the chain detects any edited, reordered, inserted or deleted entry.
2. **Per-entry hashes.** Each entry's hash is recomputed from its own contents, so editing an amount is caught even if the attacker also recomputes the digest and re-signs.
3. **Totals cross-check.** The summary must agree with the detail; inflating the P&L in `totals` fails even when the digest is recomputed.
4. **Merkle root.** An RFC 6962 root over every entry hash, so a single line item can be proven to belong to the document without shipping the whole file.
5. **Signature.** The export is signed with an ed25519 key the agent owns. The public key travels in the document, so anyone can check the signature without a key server.

`agentledger verify` runs all of them and reports every problem it finds rather than stopping at the first.

## Hosted service (Phase 1)

The library and CLI stay zero-dependency and fully usable on their own. [`cloud/`](cloud) is a separate Go module that runs them as a multi-tenant service:

- **Ingest API** — agents `POST /v1/entries` with an `alg_live_…` key; batched, idempotent, decimal-string amounts, rate limited. SDKs: [Go, Python, TypeScript](sdk/README.md).
- **Public verification links** — `/v/{token}` shows PASS/FAIL, the P&L, every entry, digest, public key, Merkle root and HashScan links, plus the exact commands to re-verify offline with this CLI. ([judge guide](docs/verify.md))
- **Dashboard** — agents, keys, share links, anchors, members, usage vs plan.
- **Billing** — Stripe subscriptions and metered usage from the service's own `usage_events`; plans live in a config file.
- **Hedera anchoring** — Merkle roots submitted to an HCS topic on a schedule; receipts verify with `agentledger verify --in export.json --receipt receipt.json`.

Docs: [quickstart](docs/quickstart.md) · [API](docs/api.md) · [self-hosting](docs/self-hosting.md) · [design](docs/DESIGN.md). Run it locally with `docker compose up --build`.

## Install

Requires Go 1.21+.

```sh
go install github.com/shaoyanji/agentledger/cmd/agentledger@latest
```

Or from a clone:

```sh
git clone https://github.com/shaoyanji/agentledger
cd agentledger && make install
```

## Commands

| Command | What it does |
| --- | --- |
| `init` | Creates the ledger, an ed25519 identity, and records the chain adapter |
| `cost` | Appends a cost entry (money the agent spent) |
| `revenue` | Appends a revenue entry (money the agent earned) |
| `totals` | Prints the running P&L per currency |
| `meter` | Prices an LLM call from token counts, or runs a command and records its cost |
| `export` | Writes a signed, portable ledger document |
| `verify` | Verifies a document, an anchor receipt, or the local ledger |
| `anchor` | Publishes the ledger's Merkle root and writes a receipt |
| `prove` | Prints a Merkle inclusion proof for one entry |
| `serve` | Serves the ledger over HTTP with a P&L viewer |

State lives in `$AGENTLEDGER_HOME`, defaulting to `~/.agentledger/`:

```
~/.agentledger/
  ledger.json     # the hash-chained entries
  identity.key    # ed25519 seed, 0600
  agent.json      # agent name + chain adapter
  anchors.jsonl   # append-only anchor journal
  anchor.json     # the most recent anchor receipt
```

Amounts are stored as integer micro-units, so `0.0042` is exact and no float ever touches your books.

## Metering

Recording costs by hand does not scale, so `meter` does it for you. Two modes:

```sh
# Price an LLM call from token counts, using the built-in price table.
agentledger meter --model claude-sonnet-4-5 --in 1200 --out 400 --category llm.tokens

# Override the price (micro-units per million tokens) for any provider.
agentledger meter --price-in 2000000 --price-out 8000000 --in 5000 --out 900 --category llm.tokens

# Run a command, record its wall time and exit code, and bill it.
agentledger meter --cost 0.15 --category tool.call -- ./run-tool.sh
```

`meter` propagates the wrapped command's exit code, so it drops into a supervisor or CI step unchanged. `--dry-run` shows what would be recorded without writing.

The built-in price table is illustrative, not a live feed. Pass `--price-in`/`--price-out` to pin your own numbers.

## Anchoring

`anchor` computes the Merkle root over every entry and publishes it, then writes a receipt:

```sh
$ agentledger anchor
anchored 3 entries
  root:     f83c0052b5837c9552d7a2e02147c04a8404befa219871c760dc6402d19dbc5b
  receipt:  ~/.agentledger/anchor.json
  anchored: local
  agent on: hedera
$ agentledger verify --receipt ~/.agentledger/anchor.json
~/.agentledger/anchor.json OK — root f83c0052b583… covers 3 entries
```

The receipt proves the ledger head at a point in time: appending or editing afterwards makes it fail. `prove --seq N` emits a Merkle inclusion proof for one entry, which a third party can check against the anchored root without the rest of the ledger.

**Both `anchor` and `verify --receipt` check the ledger before they trust it.** The root is a commitment to the entry hashes, so computing it from a ledger whose contents were edited while the hashes were left alone would publish a forgery with a timestamp on it. `anchor` refuses to publish an unverified ledger, and `verify --receipt` refuses to accept a receipt against one.

`anchored:` names the publisher that recorded the root. `agent on:` is the settlement chain the agent's own account lives on, kept in a separate field (`settlement_chain`) so a local anchor can never be mistaken for an on-chain one.

The v0.1.0 publisher is local (an append-only journal file). It proves the plumbing, not immutability, because anyone who can write the file can rewrite it. A Hedera submitter implements the same `anchor.Publisher` interface.

## HTTP API and viewer

```sh
$ agentledger serve --addr 127.0.0.1:8080
```

| Endpoint | Returns |
| --- | --- |
| `GET /` | A dependency-free P&L viewer (auto-refreshes every 5s) |
| `GET /entries` | Entries; supports `?kind=`, `?category=`, `?limit=`, `?offset=` |
| `GET /totals` | P&L per currency |
| `GET /export` | The signed export document as a download |
| `GET /verify` | `{ok, entries, digest, merkle_root, problems}`; 409 when unsound |
| `GET /healthz` | Liveness |

The server is **read-only by design**. It never mutates the ledger, so exposing it cannot be used to rewrite history; writes stay on the CLI where they are local and auditable.

## Chain adapters

The adapter is the seam between the ledger and settlement:

- **`local`** — development only, records nothing on chain. `local:my-agent`
- **`hedera`** — builds HashScan explorer links from a transaction id, so every entry can carry a link a judge can click. `hedera:testnet:0.0.1234`

The Hedera adapter deliberately does **not** submit transactions. It holds no keys and signs nothing on chain. It maps `(network, tx id)` to a verifiable URL, which is all the ledger needs to make a payment independently checkable. A real submitter drops in behind the same `chain.Adapter` interface without touching the ledger.

## Library use

The CLI is a thin shell over importable packages:

```go
import (
    "github.com/shaoyanji/agentledger/pkg/ledger"
    "github.com/shaoyanji/agentledger/pkg/export"
    "github.com/shaoyanji/agentledger/pkg/sign"
)

l, _ := ledger.Open("ledger.json")
l.Append(ledger.Entry{
    Kind: ledger.KindCost, Amount: 4200, Currency: "USD", Category: "llm.tokens",
})
doc, _ := export.Build("my-agent", "hedera", "0.0.1234", l)
kp, _ := sign.Load("identity.key")
doc.Sign(kp)
```

| Package | Purpose |
| --- | --- |
| `pkg/ledger` | Hash-chained append-only ledger, totals, verification |
| `pkg/sign` | ed25519 identity generate / save / load / sign / verify |
| `pkg/export` | Signed export document, digest, Merkle root, proofs |
| `pkg/merkle` | RFC 6962 Merkle root and inclusion proofs |
| `pkg/meter` | Token pricing and metered command execution |
| `pkg/anchor` | Anchor receipts and the publisher interface |
| `pkg/api` | Read-only HTTP API and P&L viewer |
| `pkg/chain` | Settlement adapter interface, `local` and `hedera` |

The export format is specified in [`schema/export-0.1.0.json`](schema/export-0.1.0.json), and a test keeps the code and the schema in sync.

## Status: v0.1.0

Working today:

- hash-chained append-only ledger with tamper detection
- integer micro-unit amounts, multi-currency totals
- ed25519 identity generation, save, load
- signed exports with digest, per-entry hash, totals and signature verification
- RFC 6962 Merkle root, inclusion proofs, anchor receipts
- `meter` for LLM token pricing and metered command execution
- read-only HTTP API and a dependency-free P&L viewer
- JSON Schema for the export document
- `local` and `hedera` adapters
- 68 tests across every package

Not yet (see [ROADMAP.md](ROADMAP.md)):

- on-chain transaction submission (the Hedera submitter)
- automatic provider hooks (wrap the OpenAI/Anthropic SDKs directly)
- EVM adapter and on-chain reconciliation

## Development

```sh
make test     # go test ./...
make vet      # go vet ./...
make build    # binary in ./bin/agentledger
make demo     # end-to-end run, including a tamper-detection check
make demo-serve  # serve a seeded demo ledger at 127.0.0.1:8080
```

## License

MIT — see [LICENSE](LICENSE).
