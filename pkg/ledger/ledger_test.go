package ledger

import (
	"math"
	"path/filepath"
	"testing"
	"time"
)

func TestAppendChainsHashes(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := l.Append(Entry{Kind: KindCost, Amount: 4200, Currency: "USD", Category: "llm.tokens"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := l.Append(Entry{Kind: KindRevenue, Amount: 12_500_000, Currency: "USD", Category: "payment.in"})
	if err != nil {
		t.Fatal(err)
	}
	if a.PrevHash != "" {
		t.Errorf("genesis prev_hash = %q, want empty", a.PrevHash)
	}
	if b.PrevHash != a.Hash {
		t.Errorf("second entry prev_hash = %q, want %q", b.PrevHash, a.Hash)
	}
	if err := l.Verify(); err != nil {
		t.Fatalf("verify: %v", err)
	}
}

func TestVerifyDetectsTampering(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Append(Entry{Kind: KindCost, Amount: 100, Currency: "USD", Category: "x"}); err != nil {
		t.Fatal(err)
	}
	l.entries[0].Amount = 999
	if err := l.Verify(); err == nil {
		t.Fatal("verify passed on a tampered ledger")
	}
}

func TestTotals(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []Entry{
		{Kind: KindRevenue, Amount: 10_000_000, Currency: "USD", Category: "payment.in"},
		{Kind: KindCost, Amount: 2_500_000, Currency: "USD", Category: "llm.tokens"},
		{Kind: KindCost, Amount: 500_000, Currency: "USD", Category: "tool.call"},
	} {
		if _, err := l.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	got := l.Totals()
	if len(got) != 1 {
		t.Fatalf("got %d currencies, want 1", len(got))
	}
	if got[0].Net != 7_000_000 {
		t.Errorf("net = %d, want 7000000", got[0].Net)
	}
	if got[0].Entries != 3 {
		t.Errorf("entries = %d, want 3", got[0].Entries)
	}
}

func TestAppendRejectsBadInput(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	cases := []Entry{
		{Kind: "sideways", Amount: 1, Currency: "USD", Category: "x"},
		{Kind: KindCost, Amount: 0, Currency: "USD", Category: "x"},
		{Kind: KindCost, Amount: 1, Currency: "", Category: "x"},
	}
	for i, c := range cases {
		if _, err := l.Append(c); err == nil {
			t.Errorf("case %d: expected an error", i)
		}
	}
}

func TestReopenPreservesChain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.json")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Append(Entry{Kind: KindCost, Amount: 1, Currency: "USD", Category: "x", Time: time.Unix(0, 0).UTC()}); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.Verify(); err != nil {
		t.Fatalf("reopened verify: %v", err)
	}
	if len(reopened.Entries()) != 1 {
		t.Fatalf("got %d entries, want 1", len(reopened.Entries()))
	}
}

func TestVerifyEntriesFlagsTotalsOverflow(t *testing.T) {
	var entries []Entry
	prev := ""
	for i := 0; i < 2; i++ {
		e, err := Seal(Entry{Kind: KindCost, Amount: math.MaxInt64/2 + 1, Currency: "USD", Category: "x"}, uint64(i), prev)
		if err != nil {
			t.Fatal(err)
		}
		entries, prev = append(entries, e), e.Hash
	}
	if p := VerifyEntries(entries); len(p) != 1 {
		t.Fatalf("want one overflow problem, got %v", p)
	}
	if p := VerifyEntries(entries[:1]); len(p) != 0 {
		t.Fatal(p)
	}
}
