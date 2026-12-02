# API reference

Base URL: your deployment. All `/v1` endpoints take `Authorization: Bearer alg_live_…`; the key determines the organization **and agent**, so there is no agent id in the path. Responses are JSON; errors are `{"error": code, "message": text, "details": [{index, field, error}]}`.

Money is never a JSON number. Requests send decimal strings (`^[0-9]+(\.[0-9]{1,6})?$`, positive); responses carry both `amount` (string) and `amount_micros` (integer, 1 unit = 1 000 000 micros).

## `POST /v1/entries`

```json
{"entries": [{"kind": "cost", "amount": "0.0042", "currency": "USD", "category": "llm.tokens",
              "memo": "optional ≤500", "ref": "optional ≤200", "idempotency_key": "required ≤200"}]}
```

- 1–500 entries per batch, body ≤ 1 MiB. `kind` is `cost` or `revenue`; `currency` is 3–8 uppercase letters; `category` matches `[a-z0-9][a-z0-9._:/-]{0,63}`.
- The batch is atomic: if any entry is invalid, nothing is appended (`422` with per-entry `details`).
- **Idempotency:** an `idempotency_key` already used *for this agent* with identical content returns the stored entry with `"replayed": true` and is not appended or metered again. The same key with different content → `409 idempotency_conflict` (nothing appended).
- `201` when anything was appended, `200` when every entry was a replay.

```json
{"entries": [{"seq": 0, "time": "…", "kind": "cost", "amount": "0.0042", "amount_micros": 4200, "currency": "USD",
              "category": "llm.tokens", "prev_hash": "", "hash": "…", "idempotency_key": "run-7-step-3"}],
 "appended": 1, "replayed": 0}
```

## `GET /v1/entries`

Query: `limit` (1–1000, default 100), `offset`, `kind`, `category`, `order=asc|desc`.

## `GET /v1/totals`

`{"totals": [{"currency", "revenue", "cost", "net", "revenue_micros", "cost_micros", "net_micros", "entries"}], "entries": n}`

## `GET /v1/export`

The signed export document (`schema/export-0.1.0.json`), built from the stored rows and signed with the agent's key. `409` if the stored chain fails verification — the service never signs a broken chain.

## Public (no auth)

| Endpoint | |
|---|---|
| `GET /v/{token}` | Verification page (HTML, printable). |
| `GET /v/{token}/export.json` | Same signed document as `/v1/export`. |
| `GET /v/{token}/anchors/{id}.json` | One anchor receipt. |
| `GET /healthz` | `200` when the database is reachable. |

## Status codes

| Code | Meaning |
|---|---|
| 401 | Missing, malformed, unknown or revoked key (indistinguishable on purpose). |
| 402 | Plan cap reached (`quota_exceeded`): monthly entries. Replays still succeed. |
| 409 | Idempotency conflict, or export of a chain that fails verification. |
| 413 / 415 / 422 | Body too large / not JSON / validation failed. |
| 429 | Rate limited, per key and per client IP. `Retry-After` and `RateLimit-*` headers are set. |

## Webhook

`POST /stripe/webhook` — Stripe only; requires a valid `Stripe-Signature` (5-minute tolerance), deduplicated by event id.
