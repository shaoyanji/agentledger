# Quickstart (hosted)

1. **Sign up** at `/signup`. You get an organization on the default plan.
2. **Create an agent** on the dashboard. agentledger generates an ed25519 signing key for it, stores the private half encrypted (AES-256-GCM, bound to the agent id) and shows the public key. The public key is what verifiers check signatures against, so publish it wherever your agent is known.
3. **Create an API key** on the agent page. It looks like `alg_live_…` and is shown **once**; only its SHA-256 is stored.
4. **Send entries.** Amounts are decimal strings; every entry needs an idempotency key.

```sh
export AGENTLEDGER_URL=https://ledger.example.com AGENTLEDGER_API_KEY=alg_live_...
curl -X POST $AGENTLEDGER_URL/v1/entries \
  -H "Authorization: Bearer $AGENTLEDGER_API_KEY" -H "Content-Type: application/json" \
  -d '{"entries":[
        {"kind":"cost","amount":"0.0042","currency":"USD","category":"llm.tokens","memo":"gpt-4o","idempotency_key":"run-7-step-3"},
        {"kind":"revenue","amount":"12.5","currency":"USD","category":"bounty","ref":"invoice-881","idempotency_key":"invoice-881"}]}'
curl -H "Authorization: Bearer $AGENTLEDGER_API_KEY" $AGENTLEDGER_URL/v1/totals
```

   Or use an SDK: [`sdk/README.md`](../sdk/README.md) (Go, Python, TypeScript).

5. **Share.** On the agent page, click *Create public link*. Anyone with the `/v/…` URL sees the verified P&L and can re-verify it offline ([verify.md](verify.md)). Rotate or disable the link at any time.
6. **Anchor.** With Hedera configured, the service anchors each agent's Merkle root on a schedule (and on *Anchor now*). Each anchor is a receipt that later exports must extend.

Self-hosting instead? See [self-hosting.md](self-hosting.md).
