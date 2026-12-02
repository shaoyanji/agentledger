# agentledger

**Verifiable books for autonomous agents.**

An agent that earns and spends money needs a ledger a third party can check. `agentledger` gives any agent its own account, meters every cost as a line item, records every payment as revenue, and exports a signed, tamper-evident P&L that a judge, auditor or counterparty can verify without trusting you.

```
$ agentledger init --agent demo-agent --chain hedera:testnet:0.0.1234
$ agentledger revenue --amount 12.50 --category payment.in --ref 0.0.1234@1700000000.000000000
$ agentledger cost    --amount 0.0042 --category llm.tokens --memo "inference call"
$ agentledger totals
USD  revenue 12.5  cost 0.1542  net 12.3458  (3 entries)
$ agentledger export --out pnl.json
$ agentledger verify --in pnl.json
pnl.json OK — 3 entries, digest b1c129a1253a…
```

## Why

Agent hackathons and grants increasingly require that an agent "earn and spend" with a ledger someone else can audit — on Hedera, revenue and cost must be verifiable on HashScan, and external revenue must not come from the builder's own wallets. There is no reusable library for that. This is it.

The design goal is narrow and boring on purpose: **a judge should be able to verify your agent's books with one command and no trust in you.**

## How verification works

Three independent checks, all offline:

1. **Hash chain.** Every entry stores the hash of the previous entry. Recomputing the chain detects any edited, reordered, inserted or deleted entry.
2. **Digest.** The export carries a SHA-256 over the canonical `entries + totals` payload, so the summary cannot disagree with the detail.
3. **Signature.** The export is signed with an ed25519 key the agent owns. The public key travels in the document, so anyone can check the signature without a key server.

`agentledger verify` runs all three and reports every problem it finds rather than stopping at the first.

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
| `export` | Writes a signed, portable ledger document |
| `verify` | Verifies a document, or the local ledger |

State lives in `$AGENTLEDGER_HOME`, defaulting to `~/.agentledger/`:

```
~/.agentledger/
  ledger.json     # the hash-chained entries
  identity.key    # ed25519 seed, 0600
  agent.json      # agent name + chain adapter
```

Amounts are stored as integer micro-units, so `0.0042` is exact and no float ever touches your books.

## Chain adapters

The adapter is the seam between the ledger and settlement. v0.0.1 ships two:

- **`local`** — development only, records nothing on chain. `local:my-agent`
- **`hedera`** — builds HashScan explorer links from a transaction id, so every entry can carry a link a judge can click. `hedera:testnet:0.0.1234`

The Hedera adapter deliberately does **not** submit transactions in v0.0.1. It holds no keys and signs nothing on chain. It maps `(network, tx id)` to a verifiable URL, which is all the ledger needs to make a payment independently checkable. A real submitter drops in behind the same `chain.Adapter` interface without touching the ledger.

## Library use

The CLI is a thin shell over importable packages:

```go
import (
    "github.com/shaoyanji/agentledger/internal/ledger"
    "github.com/shaoyanji/agentledger/internal/export"
    "github.com/shaoyanji/agentledger/internal/sign"
)

l, _ := ledger.Open("ledger.json")
l.Append(ledger.Entry{
    Kind: ledger.KindCost, Amount: 4200, Currency: "USD", Category: "llm.tokens",
})
doc, _ := export.Build("my-agent", "hedera", "0.0.1234", l)
kp, _ := sign.Load("identity.key")
doc.Sign(kp)
```

> Note: `internal/` packages are importable only from within this module. v0.1.0 will move them to `pkg/` once the API settles.

## Status: v0.0.1

Working today:

- hash-chained append-only ledger with tamper detection
- integer micro-unit amounts, multi-currency totals
- ed25519 identity generation, save, load
- signed exports with digest + signature verification
- `local` and `hedera` adapters
- 13 tests across ledger, export and chain

Not in v0.0.1 (see [ROADMAP.md](ROADMAP.md)):

- automatic cost metering hooks for LLM and tool calls
- on-chain transaction submission
- HTTP API and a web viewer
- Merkle anchoring of the ledger head

## Development

```sh
make test     # go test ./...
make vet      # go vet ./...
make build    # binary in ./bin/agentledger
make demo     # end-to-end smoke run in a temp dir
```

## License

MIT — see [LICENSE](LICENSE).
