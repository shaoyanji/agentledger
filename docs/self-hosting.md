# Self-hosting

The hosted service is one stateless Go binary (`agentledger-cloud`) plus Postgres ≥ 14. Everything is configured by environment variables; see [`.env.example`](../.env.example).

## Docker Compose (single host)

```sh
cp .env.example .env
sed -i "s|^AGENTLEDGER_MASTER_KEY=.*|AGENTLEDGER_MASTER_KEY=$(openssl rand -base64 32)|" .env
docker compose up --build        # http://localhost:8080
```

Compose runs `migrate` once, then `serve`. Back up the `pgdata` volume **and** `AGENTLEDGER_MASTER_KEY` — without the key, agents' signing keys cannot be decrypted.

## Production checklist

- Terminate TLS in front (Caddy, nginx, a managed load balancer, Fly.io, Render, Cloud Run…). Set `AGENTLEDGER_BASE_URL=https://…` and **unset** `AGENTLEDGER_INSECURE_COOKIES`; cookies become `__Host-` + `Secure` and HSTS is sent. Set `AGENTLEDGER_TRUST_PROXY=1` only if the proxy sets `X-Forwarded-For`.
- Run `agentledger-cloud migrate` as a release step (or `AGENTLEDGER_AUTO_MIGRATE=1`). `serve` refuses to start against a schema with pending migrations.
- Use a managed Postgres with backups and PITR. The ledger tables are append-only by trigger; the application role needs no `UPDATE`/`DELETE` on them.
- Rate limits are per replica (in memory). With N replicas the effective limit is N×; put a global limit at the edge if that matters.
- Schedulers (anchoring, usage reporting) take Postgres advisory locks, so running several replicas is safe. They can also be run as cron jobs: `agentledger-cloud anchor-once`, `agentledger-cloud report-usage-once`.

## Stripe

1. Create a Product with a recurring Price (base fee) and, for usage billing, a **Billing Meter** with event name matching `stripe_meter_event_name` in the plans file plus a metered Price attached to it.
2. Put the price ids in your plans file (`AGENTLEDGER_PLANS_FILE`, format: `cloud/config/plans.example.json`). Prices and caps change by editing this file and restarting — no deploy.
3. Add a webhook endpoint `https://…/stripe/webhook` for `customer.subscription.created|updated|deleted`; set `STRIPE_SECRET_KEY` and `STRIPE_WEBHOOK_SECRET`.

Usage reporting reads `usage_events` (one row per append batch, never for replays; marked billable when the org had a live subscription), sends one meter event per row with the row's own timestamp and the identifier `agentledger-usage-<org>-<row>`, and marks that row reported. A crash between send and mark resends the same identifier, which Stripe deduplicates.

## Hedera anchoring

Set `HEDERA_NETWORK` (`testnet`|`mainnet`|`previewnet`), `HEDERA_OPERATOR_ID` (`0.0.x`), `HEDERA_OPERATOR_KEY` (DER or hex private key of that account) and `HEDERA_TOPIC_ID` (an HCS topic the operator can submit to; create one with the Hedera SDK or portal). Every `AGENTLEDGER_ANCHOR_INTERVAL`, each agent whose chain grew is verified and its Merkle root is submitted as a topic message:

```json
{"v":1,"type":"agentledger.anchor","root":"<hex>","entries":42,"agent":"<agent id>"}
```

The resulting transaction id and HashScan URL are stored as a receipt and shown on the public page. For development without Hedera, `AGENTLEDGER_LOCAL_ANCHOR_DIR` anchors to a local journal.
