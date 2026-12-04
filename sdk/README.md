# agentledger ingest SDKs

Three thin clients for `POST /v1/entries`, `/v1/totals`, `/v1/entries` and `/v1/export`.
All three share the same rules:

- **Amounts are decimal strings** (`"0.0042"`, up to 6 decimal places). Numbers/floats are rejected client-side; the server stores integer micro-units.
- **Idempotency is automatic.** An entry without `idempotency_key` gets a random one *before* the first attempt, so a retried call can never double-count. Pass your own key (e.g. `run-42-step-3`) to make retries across process restarts safe too.
- **Retries** on network errors, `429` (honouring `Retry-After`) and `5xx`, with exponential backoff. `4xx` errors are returned immediately with the server's `error`, `message` and per-entry `details`.

`BASE_URL` is your deployment, e.g. `https://ledger.example.com` or `http://localhost:8080` for `docker compose up`.

## Go — `github.com/shaoyanji/agentledger/pkg/client`

Lives in the root module, standard library only.

```go
c := client.New(os.Getenv("AGENTLEDGER_URL"), os.Getenv("AGENTLEDGER_API_KEY"))
res, err := c.Append(ctx,
	client.Cost("0.0042", "USD", "llm.tokens"),
	client.Revenue(client.Micros(12_500_000), "USD", "bounty"), // 12.5
)
totals, _ := c.Totals(ctx)
raw, _ := c.Export(ctx) // signed document; verify with pkg/export or `agentledger verify`
```

## Python — [`sdk/python`](python) (`pip install ./sdk/python`)

Standard library only, Python ≥ 3.9.

```python
from decimal import Decimal
from agentledger_client import Client, cost, revenue

c = Client(api_key=os.environ["AGENTLEDGER_API_KEY"], base_url=os.environ["AGENTLEDGER_URL"])
c.append([
    cost("0.0042", "USD", "llm.tokens", memo="gpt-4o 1k in / 200 out"),
    revenue(Decimal("12.50"), "USD", "bounty", idempotency_key="invoice-881"),
])
print(c.totals())
```

Tests: `cd sdk/python && python3 -m unittest discover -s tests`.

## TypeScript — [`sdk/typescript`](typescript)

No runtime dependencies; uses global `fetch` and `crypto.randomUUID` (Node ≥ 20, Deno, Bun, server-side workers). Server-side only: an API key must never be shipped to a browser, and the API does not serve CORS.

```ts
import { Client, cost, revenue, micros } from "@agentledger/client";

const c = new Client({ apiKey: process.env.AGENTLEDGER_API_KEY!, baseURL: process.env.AGENTLEDGER_URL! });
await c.append([
  cost("0.0042", "USD", "llm.tokens"),
  revenue(micros(12_500_000n), "USD", "bounty", { idempotency_key: "invoice-881" }),
]);
console.log(await c.totals());
```

Tests: `cd sdk/typescript && npm test` (Node ≥ 22.6). Build: `npm run build`.
