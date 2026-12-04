// Thin, dependency-free client for the agentledger ingest API (server-side:
// never ship an API key to a browser). `*_micros` fields are JS numbers and are
// exact only up to 2^53 micros (~9 billion units); the decimal-string fields
// (`amount`, `net`, ...) are always exact.
// Amounts are decimal strings (or bigint micro-units via `micros`); JS numbers
// are rejected so floats never reach the books. Each entry's idempotency key
// is fixed before the first attempt, so retries never double-count.

export type Kind = "cost" | "revenue";

export interface Entry {
  kind: Kind;
  amount: string;
  currency: string;
  category: string;
  memo?: string;
  ref?: string;
  idempotency_key?: string;
}

export interface Recorded extends Required<Omit<Entry, "memo" | "ref">> {
  seq: number;
  time: string;
  amount_micros: number;
  prev_hash: string;
  hash: string;
  memo?: string;
  ref?: string;
  replayed?: boolean;
}

export interface AppendResult {
  entries: Recorded[];
  appended: number;
  replayed: number;
}

export interface Totals {
  currency: string;
  revenue: string;
  cost: string;
  net: string;
  revenue_micros: number;
  cost_micros: number;
  net_micros: number;
  entries: number;
}

export class AgentledgerError extends Error {
  readonly status: number;
  readonly code: string;
  readonly details: unknown[];
  constructor(status: number, code: string, message: string, details: unknown[] = []) {
    super(`agentledger: ${status} ${code}: ${message}`);
    this.status = status;
    this.code = code;
    this.details = details;
  }
}

const AMOUNT = /^[0-9]+(\.[0-9]{1,6})?$/;

function checkAmount(a: unknown): string {
  if (typeof a !== "string") throw new TypeError("amount must be a decimal string such as \"0.0042\" (never a number)");
  if (!AMOUNT.test(a)) throw new RangeError(`invalid amount ${JSON.stringify(a)}`);
  return a;
}

/** micros formats integer micro-units (bigint) as a decimal string. */
export function micros(m: bigint): string {
  if (m < 0n) throw new RangeError("amount must be positive");
  const whole = m / 1_000_000n;
  const frac = (m % 1_000_000n).toString().padStart(6, "0").replace(/0+$/, "");
  return frac ? `${whole}.${frac}` : `${whole}`;
}

export type EntryExtra = Pick<Entry, "memo" | "ref" | "idempotency_key">;

const build = (kind: Kind, amount: string, currency: string, category: string, extra: EntryExtra): Entry => {
  const e: Entry = { kind, amount: checkAmount(amount), currency, category };
  if (extra.memo !== undefined) e.memo = extra.memo;
  if (extra.ref !== undefined) e.ref = extra.ref;
  if (extra.idempotency_key !== undefined) e.idempotency_key = extra.idempotency_key;
  return e;
};

export const cost = (amount: string, currency: string, category: string, extra: EntryExtra = {}): Entry =>
  build("cost", amount, currency, category, extra);

export const revenue = (amount: string, currency: string, category: string, extra: EntryExtra = {}): Entry =>
  build("revenue", amount, currency, category, extra);

export interface ClientOptions {
  apiKey: string;
  /** Base URL of your agentledger deployment, e.g. https://ledger.example.com */
  baseURL: string;
  maxRetries?: number;
  backoffMs?: (attempt: number) => number;
  fetch?: typeof fetch;
}

export class Client {
  private readonly apiKey: string;
  private readonly baseURL: string;
  private readonly maxRetries: number;
  private readonly backoffMs: (attempt: number) => number;
  private readonly fetchImpl: typeof fetch;

  constructor(opts: ClientOptions) {
    this.apiKey = opts.apiKey;
    this.baseURL = opts.baseURL.replace(/\/+$/, "");
    this.maxRetries = opts.maxRetries ?? 4;
    this.backoffMs = opts.backoffMs ?? ((n) => 250 * 2 ** n);
    this.fetchImpl = opts.fetch ?? fetch;
  }

  append(entries: Entry[]): Promise<AppendResult> {
    const batch = entries.map((e) => ({ ...e, amount: checkAmount(e.amount), idempotency_key: e.idempotency_key ?? crypto.randomUUID() }));
    return this.request<AppendResult>("POST", "/v1/entries", { entries: batch });
  }

  async totals(): Promise<Totals[]> {
    return (await this.request<{ totals: Totals[] }>("GET", "/v1/totals")).totals;
  }

  async entries(limit = 100, offset = 0): Promise<Recorded[]> {
    return (await this.request<{ entries: Recorded[] }>("GET", `/v1/entries?limit=${limit}&offset=${offset}`)).entries;
  }

  /**
   * Raw signed export document as JSON text. It is returned unparsed because
   * JSON.parse rounds integers beyond 2^53, which would break the signature;
   * verify it with `agentledger verify`.
   */
  export(): Promise<string> {
    return this.request<string>("GET", "/v1/export", undefined, true);
  }

  private async request<T>(method: string, path: string, body?: unknown, raw = false): Promise<T> {
    const payload = body === undefined ? undefined : JSON.stringify(body);
    let last: unknown;
    for (let attempt = 0; ; attempt++) {
      let wait = this.backoffMs(attempt);
      try {
        const res = await this.fetchImpl(this.baseURL + path, {
          method,
          body: payload,
          headers: { Authorization: `Bearer ${this.apiKey}`, ...(payload ? { "Content-Type": "application/json" } : {}) },
        });
        const text = await res.text();
        if (res.ok) return (raw ? text : JSON.parse(text)) as T;
        let j: { error?: string; message?: string; details?: unknown[] } = {};
        try { j = JSON.parse(text); } catch { /* non-JSON error body */ }
        const err = new AgentledgerError(res.status, j.error ?? "", j.message ?? "", j.details);
        if (res.status !== 429 && res.status < 500) throw err;
        last = err;
        const ra = Number(res.headers.get("Retry-After"));
        if (res.headers.has("Retry-After") && Number.isFinite(ra)) wait = ra * 1000;
      } catch (e) {
        if (e instanceof AgentledgerError && e.status !== 429 && e.status < 500) throw e;
        last = e;
      }
      if (attempt >= this.maxRetries) throw last;
      await new Promise((r) => setTimeout(r, wait));
    }
  }
}
