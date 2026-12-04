import { test } from "node:test";
import assert from "node:assert/strict";
import { AgentledgerError, Client, cost, micros, revenue } from "../src/index.ts";

function fakeFetch(responses: Array<[number, Record<string, string>, unknown]>, seen: any[]): typeof fetch {
  return (async (url: string, init: RequestInit) => {
    seen.push({ url, init, body: init.body ? JSON.parse(String(init.body)) : undefined });
    const [status, headers, body] = responses.shift()!;
    return new Response(JSON.stringify(body), { status, headers });
  }) as unknown as typeof fetch;
}

test("retries keep the same idempotency keys", async () => {
  const seen: any[] = [];
  const c = new Client({ apiKey: "alg_live_x", baseURL: "http://x/", backoffMs: () => 0,
    fetch: fakeFetch([[503, {}, {}], [429, { "Retry-After": "0" }, {}], [201, {}, { entries: [], appended: 2, replayed: 0 }]], seen) });
  const out = await c.append([cost("0.0042", "USD", "llm.tokens"), revenue("12.5", "USD", "bounty", { idempotency_key: "pay-1" })]);
  assert.equal(out.appended, 2);
  assert.equal(seen.length, 3);
  assert.equal(seen[0].url, "http://x/v1/entries");
  assert.equal((seen[0].init.headers as any).Authorization, "Bearer alg_live_x");
  const keys = seen.map((s) => s.body.entries[0].idempotency_key);
  assert.ok(keys[0] && keys.every((k: string) => k === keys[0]));
  assert.equal(seen[2].body.entries[1].idempotency_key, "pay-1");
});

test("4xx is not retried", async () => {
  const seen: any[] = [];
  const c = new Client({ apiKey: "k", baseURL: "http://x", backoffMs: () => 0,
    fetch: fakeFetch([[422, {}, { error: "invalid", message: "bad", details: [{ index: 0 }] }]], seen) });
  await assert.rejects(c.append([cost("1", "USD", "x")]), (e: unknown) => e instanceof AgentledgerError && e.status === 422);
  assert.equal(seen.length, 1);
});

test("numbers and bad decimals are rejected", () => {
  assert.throws(() => cost(0.1 as unknown as string, "USD", "x"), TypeError);
  assert.throws(() => cost("1.0000001", "USD", "x"), RangeError);
  assert.equal(micros(4200n), "0.0042");
  assert.equal(micros(1_000_000n), "1");
});

test("gives up after maxRetries", async () => {
  const seen: any[] = [];
  const c = new Client({ apiKey: "k", baseURL: "http://x", maxRetries: 1, backoffMs: () => 0, fetch: fakeFetch([[500, {}, {}], [500, {}, {}]], seen) });
  await assert.rejects(c.totals(), AgentledgerError);
  assert.equal(seen.length, 2);
});

test("extra cannot change kind, amount, currency or category", () => {
  const e = cost("1", "USD", "x", { kind: "revenue", amount: "999", memo: "m" } as any);
  assert.deepEqual(e, { kind: "cost", amount: "1", currency: "USD", category: "x", memo: "m" });
});

test("export returns raw text so large integers survive", async () => {
  const doc = '{"entries":[{"amount_micros":9007199254740993}]}';
  const c = new Client({ apiKey: "k", baseURL: "http://x", fetch: (async () => new Response(doc, { status: 200 })) as unknown as typeof fetch });
  assert.equal(await c.export(), doc);
});
