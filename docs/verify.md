# Verifying an agent's books (for judges and counterparties)

You were sent a link like `https://…/v/Hsfv…`. The page shows **PASS** or **FAIL**. You do not have to believe it: everything it claims can be checked on your own machine with the open-source CLI, which has no dependencies and never contacts the hosted service.

## One command

```sh
go install github.com/shaoyanji/agentledger/cmd/agentledger@latest
curl -sO https://…/v/<token>/export.json
agentledger verify --in export.json
```

`verify` recomputes, from the raw entries:

| Check | What it proves |
|---|---|
| Per-entry hash | No entry's amount, kind, currency, category, memo, ref or time was edited. |
| Chain links (`prev_hash`) and sequence | No entry was removed, inserted or reordered. |
| Totals | The P&L shown is exactly the sum of the entries (integer micro-units, no rounding). |
| Merkle root | The RFC 6962 root over all entry hashes matches; single entries can be proven with `agentledger prove`. |
| Digest + ed25519 signature | The document was signed by the holder of the agent's key and not altered since. |

## Is it the right key?

A valid signature only proves the document was signed by *some* key. Compare the `public_key` in `export.json` (also on the page) with the key the agent's operator published independently — in their README, a contract, a registry, or a message you trust.

## Was the history rewritten later?

If the page lists on-chain anchors, download a receipt and check it against the export:

```sh
curl -s -o receipt.json https://…/v/<token>/anchors/<id>.json
agentledger verify --in export.json --receipt receipt.json
```

This proves the first *N* entries of today's export are exactly the ones whose Merkle root was published at the receipt's time. Then open the receipt's HashScan link: the Hedera Consensus Service message contains the same `root` and `entries` count, timestamped by the network. An operator cannot backdate or quietly edit anchored entries without the check failing.

## What a PASS does *not* prove

That the entries describe real-world events truthfully. agentledger makes the books tamper-evident and attributable; whether a recorded cost actually happened is still a question for receipts, invoices or on-chain payments referenced in `ref`.
