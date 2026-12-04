package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/shaoyanji/agentledger/pkg/export"
	"github.com/shaoyanji/agentledger/pkg/ledger"
)

func entry(kind, amt, key string) map[string]any {
	return map[string]any{"kind": kind, "amount": amt, "currency": "USD", "category": "llm.tokens", "memo": "m", "idempotency_key": key}
}

func batch(es ...map[string]any) map[string]any { return map[string]any{"entries": es} }

func TestAPIAuthRequired(t *testing.T) {
	h := newHarness(t, nil)
	tn := h.tenant("a@example.com", "bot")
	for _, key := range []string{"", "nope", "alg_live_" + strings.Repeat("A", 43), tn.Key + "x"} {
		r := h.do(nil, "GET", "/v1/totals", key, nil, nil)
		if r.Status != http.StatusUnauthorized || r.Header.Get("WWW-Authenticate") == "" {
			t.Fatalf("key %q: %d", key, r.Status)
		}
	}
	if r := h.do(nil, "GET", "/v1/totals", tn.Key, nil, nil); r.Status != 200 {
		t.Fatal(r.Status, r.Body)
	}
	if err := h.store.RevokeAPIKey(context.Background(), tn.Org.ID, tn.KeyID); err != nil {
		t.Fatal(err)
	}
	if r := h.do(nil, "POST", "/v1/entries", tn.Key, batch(entry("cost", "1", "k")), nil); r.Status != http.StatusUnauthorized {
		t.Fatalf("revoked key accepted: %d", r.Status)
	}
	if r := h.do(nil, "GET", "/v1/nope", tn.Key, nil, nil); r.Status != 404 {
		t.Fatal(r.Status)
	}
}

func TestAppendIdempotentExactAndVerifiable(t *testing.T) {
	h := newHarness(t, nil)
	tn := h.tenant("a@example.com", "bot")
	b := batch(entry("revenue", "10.000001", "r1"), entry("cost", "0.0042", "c1"), entry("cost", "0.1", "c2"))
	r := h.do(nil, "POST", "/v1/entries", tn.Key, b, nil)
	if r.Status != http.StatusCreated {
		t.Fatal(r.Status, r.Body)
	}
	var out struct {
		Entries            []EntryOutput
		Appended, Replayed int
	}
	r.json(t, &out)
	if out.Appended != 3 || out.Entries[1].AmountMicros != 4200 || out.Entries[1].Amount != "0.0042" || out.Entries[2].PrevHash != out.Entries[1].Hash {
		t.Fatalf("%+v", out)
	}
	// A retry of the same batch (plus one new entry) never double-counts.
	b2 := batch(entry("revenue", "10.000001", "r1"), entry("cost", "0.0042", "c1"), entry("cost", "0.1", "c2"), entry("cost", "1", "c3"))
	r = h.do(nil, "POST", "/v1/entries", tn.Key, b2, nil)
	r.json(t, &out)
	if r.Status != http.StatusCreated || out.Appended != 1 || out.Replayed != 3 || !out.Entries[0].Replayed || out.Entries[3].Seq != 3 {
		t.Fatalf("%d %+v", r.Status, out)
	}
	if r = h.do(nil, "POST", "/v1/entries", tn.Key, batch(entry("cost", "1", "c3")), nil); r.Status != http.StatusOK {
		t.Fatalf("pure replay should be 200, got %d", r.Status)
	}
	if r = h.do(nil, "POST", "/v1/entries", tn.Key, batch(entry("cost", "2", "c3")), nil); r.Status != http.StatusConflict {
		t.Fatalf("changed content under same key: %d", r.Status)
	}

	var tot struct {
		Totals  []TotalsOutput
		Entries int
	}
	h.do(nil, "GET", "/v1/totals", tn.Key, nil, nil).json(t, &tot)
	if tot.Entries != 4 || tot.Totals[0].RevenueMicros != 10_000_001 || tot.Totals[0].CostMicros != 1_104_200 || tot.Totals[0].Net != "8.895801" {
		t.Fatalf("%+v", tot)
	}
	var list struct{ Entries []EntryOutput }
	h.do(nil, "GET", "/v1/entries?kind=cost&order=desc&limit=2", tn.Key, nil, nil).json(t, &list)
	if len(list.Entries) != 2 || list.Entries[0].Seq != 3 {
		t.Fatalf("%+v", list)
	}
	if r := h.do(nil, "GET", "/v1/entries?limit=0", tn.Key, nil, nil); r.Status != 400 {
		t.Fatal(r.Status)
	}

	r = h.do(nil, "GET", "/v1/export", tn.Key, nil, nil)
	doc, err := export.Parse([]byte(r.Body))
	if err != nil {
		t.Fatal(err)
	}
	if p := doc.Verify(); len(p) > 0 || doc.PublicKey != tn.Agent.PublicKey || len(doc.Entries) != 4 {
		t.Fatalf("export does not verify offline: %v", p)
	}
}

func TestAppendValidation(t *testing.T) {
	h := newHarness(t, nil)
	tn := h.tenant("a@example.com", "bot")
	bad := []map[string]any{
		{"kind": "cost", "amount": 0.5, "currency": "USD", "category": "x", "idempotency_key": "k"},         // JSON number
		{"kind": "cost", "amount": "1.0000001", "currency": "USD", "category": "x", "idempotency_key": "k"}, // 7 dp
		{"kind": "cost", "amount": "-1", "currency": "USD", "category": "x", "idempotency_key": "k"},
		{"kind": "cost", "amount": "0", "currency": "USD", "category": "x", "idempotency_key": "k"},
		{"kind": "cost", "amount": "1e3", "currency": "USD", "category": "x", "idempotency_key": "k"},
		{"kind": "cost", "amount": "99999999999999.999999", "currency": "USD", "category": "x", "idempotency_key": "k"},
		{"kind": "refund", "amount": "1", "currency": "USD", "category": "x", "idempotency_key": "k"},
		{"kind": "cost", "amount": "1", "currency": "usd", "category": "x", "idempotency_key": "k"},
		{"kind": "cost", "amount": "1", "currency": "USD", "category": "Bad Cat", "idempotency_key": "k"},
		{"kind": "cost", "amount": "1", "currency": "USD", "category": "x"},
		{"kind": "cost", "amount": "1", "currency": "USD", "category": "x", "idempotency_key": "k", "memo": "a\x00b"},
	}
	for i, e := range bad {
		r := h.do(nil, "POST", "/v1/entries", tn.Key, batch(entry("cost", "1", "ok"), e), nil)
		if r.Status != http.StatusUnprocessableEntity || !strings.Contains(r.Body, `"index": 1`) {
			t.Errorf("case %d: %d %s", i, r.Status, r.Body)
		}
	}
	if r := h.do(nil, "POST", "/v1/entries", tn.Key, `{"entries":[],"x":1}`, nil); r.Status != 400 {
		t.Errorf("unknown field: %d", r.Status)
	}
	if r := h.do(nil, "POST", "/v1/entries", tn.Key, `{"entries":[]}`, nil); r.Status != 422 {
		t.Errorf("empty batch: %d", r.Status)
	}
	if r := h.do(nil, "POST", "/v1/entries", tn.Key, `{}`, map[string]string{"Content-Type": "text/plain"}); r.Status != 415 {
		t.Errorf("content type: %d", r.Status)
	}
	big := make([]map[string]any, MaxBatch+1)
	for i := range big {
		big[i] = entry("cost", "1", fmt.Sprint(i))
	}
	if r := h.do(nil, "POST", "/v1/entries", tn.Key, batch(big...), nil); r.Status != 422 {
		t.Errorf("oversized batch: %d", r.Status)
	}
	if r := h.do(nil, "POST", "/v1/entries", tn.Key, `{"entries":["`+strings.Repeat("a", 2<<20)+`"]}`, nil); r.Status != 413 {
		t.Errorf("huge body: %d", r.Status)
	}
	es, _ := h.store.AllEntries(context.Background(), tn.Org.ID, tn.Agent.ID)
	if len(es) != 0 {
		t.Fatalf("invalid batches must append nothing, got %d", len(es))
	}
}

func TestAPITenantIsolation(t *testing.T) {
	h := newHarness(t, nil)
	a := h.tenant("a@example.com", "bot")
	b := h.tenant("b@example.com", "bot")
	h.do(nil, "POST", "/v1/entries", a.Key, batch(entry("revenue", "5", "x")), nil)
	h.do(nil, "POST", "/v1/entries", b.Key, batch(entry("cost", "7", "x")), nil) // same idempotency key, other tenant
	var list struct{ Entries []EntryOutput }
	h.do(nil, "GET", "/v1/entries", b.Key, nil, nil).json(t, &list)
	if len(list.Entries) != 1 || list.Entries[0].Kind != "cost" || list.Entries[0].Seq != 0 {
		t.Fatalf("tenant b sees %+v", list)
	}
	r := h.do(nil, "GET", "/v1/export", b.Key, nil, nil)
	if strings.Contains(r.Body, a.Agent.PublicKey) {
		t.Fatal("export leaked another tenant's agent")
	}
}

func TestRateLimit429(t *testing.T) {
	h := newHarness(t, map[string]string{"AGENTLEDGER_RATE_LIMIT_RPS": "1", "AGENTLEDGER_RATE_LIMIT_BURST": "3"})
	a := h.tenant("a@example.com", "bot")
	for i := 0; i < 3; i++ {
		if r := h.do(nil, "GET", "/v1/totals", a.Key, nil, nil); r.Status != 200 {
			t.Fatal(i, r.Status)
		}
	}
	r := h.do(nil, "GET", "/v1/totals", a.Key, nil, nil)
	if r.Status != http.StatusTooManyRequests || r.Header.Get("Retry-After") == "" || !strings.Contains(r.Body, "rate_limited") {
		t.Fatalf("%d %v", r.Status, r.Header)
	}
}

func TestQuota402(t *testing.T) {
	h := newHarness(t, nil)
	a := h.tenant("a@example.com", "bot")
	es := make([]map[string]any, 50)
	for i := range es {
		es[i] = entry("cost", "1", fmt.Sprint(i))
	}
	if r := h.do(nil, "POST", "/v1/entries", a.Key, batch(es...), nil); r.Status != 201 {
		t.Fatal(r.Status, r.Body)
	}
	if r := h.do(nil, "POST", "/v1/entries", a.Key, batch(entry("cost", "1", "over")), nil); r.Status != http.StatusPaymentRequired {
		t.Fatalf("free cap: %d", r.Status)
	}
	if r := h.do(nil, "POST", "/v1/entries", a.Key, batch(entry("cost", "1", "3")), nil); r.Status != http.StatusOK {
		t.Fatalf("replays must still succeed over quota: %d", r.Status)
	}
	if err := h.store.SetOrgPlan(context.Background(), a.Org.ID, "pro"); err != nil {
		t.Fatal(err)
	}
	if r := h.do(nil, "POST", "/v1/entries", a.Key, batch(entry("cost", "1", "over")), nil); r.Status != 201 {
		t.Fatalf("pro plan uncapped: %d", r.Status)
	}
	_ = ledger.KindCost
}
