package ledger

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSealMatchesAppend(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2026, 1, 2, 3, 4, 5, 6000, time.UTC)
	in := []Entry{
		{Time: ts, Kind: KindRevenue, Amount: 12_500_000, Currency: "USD", Category: "payment.in"},
		{Time: ts.Add(time.Second), Kind: KindCost, Amount: 4200, Currency: "USD", Category: "llm.tokens", Memo: "m", Ref: "r"},
	}
	var sealed []Entry
	prev := ""
	for i, e := range in {
		got, err := l.Append(e)
		if err != nil {
			t.Fatal(err)
		}
		s, err := Seal(e, uint64(i), prev)
		if err != nil {
			t.Fatal(err)
		}
		if s != got {
			t.Fatalf("entry %d: Seal %+v != Append %+v", i, s, got)
		}
		sealed = append(sealed, s)
		prev = s.Hash
	}
	if p := VerifyEntries(sealed); len(p) != 0 {
		t.Fatalf("sealed chain does not verify: %v", p)
	}
}

func TestSealRejectsBadInput(t *testing.T) {
	ok := Entry{Kind: KindCost, Amount: 1, Currency: "USD"}
	cases := map[string]struct {
		e    Entry
		seq  uint64
		prev string
	}{
		"kind":         {Entry{Kind: "gift", Amount: 1, Currency: "USD"}, 0, ""},
		"zero amount":  {Entry{Kind: KindCost, Amount: 0, Currency: "USD"}, 0, ""},
		"neg amount":   {Entry{Kind: KindCost, Amount: -5, Currency: "USD"}, 0, ""},
		"no currency":  {Entry{Kind: KindCost, Amount: 1}, 0, ""},
		"genesis prev": {ok, 0, "abc"},
		"missing prev": {ok, 3, ""},
	}
	for name, c := range cases {
		if _, err := Seal(c.e, c.seq, c.prev); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestFromEntriesIsInMemory(t *testing.T) {
	a, _ := Seal(Entry{Kind: KindCost, Amount: 10, Currency: "USD", Category: "x"}, 0, "")
	l := FromEntries([]Entry{a})
	if err := l.Verify(); err != nil {
		t.Fatal(err)
	}
	b, err := l.Append(Entry{Kind: KindRevenue, Amount: 30, Currency: "USD", Category: "y"})
	if err != nil {
		t.Fatalf("append to in-memory ledger: %v", err)
	}
	if b.Seq != 1 || b.PrevHash != a.Hash {
		t.Fatalf("bad link: %+v", b)
	}
	if got := l.Totals(); len(got) != 1 || got[0].Net != 20 {
		t.Fatalf("totals: %+v", got)
	}
	if err := l.SetSignature(0, "sig"); err != nil {
		t.Fatal(err)
	}
}
