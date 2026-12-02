package anchor

import (
	"path/filepath"
	"testing"

	"github.com/shaoyanji/agentledger/pkg/ledger"
)

func newLedger(t *testing.T, n int) *ledger.Ledger {
	t.Helper()
	l, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		kind := ledger.KindCost
		if i%2 == 0 {
			kind = ledger.KindRevenue
		}
		if _, err := l.Append(ledger.Entry{Kind: kind, Amount: 1_000_000, Currency: "USD", Category: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	return l
}

func TestAnchorAndVerify(t *testing.T) {
	l := newLedger(t, 5)
	p := LocalPublisher{Dir: t.TempDir()}
	rec, err := New(l, p)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Root == "" {
		t.Fatal("expected a root")
	}
	if rec.Entries != 5 {
		t.Errorf("entries = %d, want 5", rec.Entries)
	}
	if err := rec.Verify(l); err != nil {
		t.Fatalf("receipt should verify: %v", err)
	}
}

func TestAnchorRejectsEmptyLedger(t *testing.T) {
	l := newLedger(t, 0)
	if _, err := New(l, LocalPublisher{Dir: t.TempDir()}); err == nil {
		t.Fatal("expected an error anchoring an empty ledger")
	}
}

func TestReceiptDetectsAppendedEntry(t *testing.T) {
	l := newLedger(t, 3)
	rec, err := New(l, LocalPublisher{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Append(ledger.Entry{Kind: ledger.KindCost, Amount: 1, Currency: "USD", Category: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := rec.Verify(l); err == nil {
		t.Fatal("expected a receipt to fail after the ledger grew")
	}
}

func TestReceiptDetectsTamperedRoot(t *testing.T) {
	l := newLedger(t, 4)
	rec, err := New(l, LocalPublisher{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	rec.Root = "deadbeef"
	if err := rec.Verify(l); err == nil {
		t.Fatal("expected a tampered root to fail")
	}
}

func TestReceiptDetectsTamperedHead(t *testing.T) {
	l := newLedger(t, 4)
	rec, err := New(l, LocalPublisher{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	rec.HeadHash = "deadbeef"
	if err := rec.Verify(l); err == nil {
		t.Fatal("expected a tampered head hash to fail")
	}
}

func TestReceiptRoundTrip(t *testing.T) {
	l := newLedger(t, 2)
	rec, err := New(l, LocalPublisher{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	b, err := jsonMarshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := parsed.Verify(l); err != nil {
		t.Fatalf("parsed receipt should verify: %v", err)
	}
}

func TestJournalRecordsEveryAnchor(t *testing.T) {
	dir := t.TempDir()
	l := newLedger(t, 3)
	for i := 0; i < 3; i++ {
		if _, err := New(l, LocalPublisher{Dir: dir}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Journal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("journal has %d receipts, want 3", len(got))
	}
	for _, r := range got {
		if r.Entries != 3 {
			t.Errorf("receipt entries = %d, want 3", r.Entries)
		}
	}
}

func TestJournalMissingIsEmpty(t *testing.T) {
	got, err := Journal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("expected no receipts, got %d", len(got))
	}
}

func TestVerifyPrefix(t *testing.T) {
	l := newLedger(t, 3)
	rec, err := New(l, LocalPublisher{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := l.Append(ledger.Entry{Kind: ledger.KindCost, Amount: 5, Currency: "USD", Category: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	entries := l.Entries()
	if err := rec.VerifyPrefix(entries); err != nil {
		t.Fatalf("old receipt should verify against prefix: %v", err)
	}
	if err := rec.Verify(l); err == nil {
		t.Fatal("exact-head Verify must still reject a grown ledger")
	}
	if err := rec.VerifyPrefix(entries[:2]); err == nil {
		t.Fatal("receipt longer than document must fail")
	}
	tampered := append([]ledger.Entry(nil), entries...)
	tampered[1].Amount = 999
	if err := rec.VerifyPrefix(tampered); err == nil {
		t.Fatal("tampered prefix must fail")
	}
	bad := rec
	bad.Root = "00" + rec.Root[2:]
	if err := bad.VerifyPrefix(entries); err == nil {
		t.Fatal("wrong root must fail")
	}
	zero := rec
	zero.Entries = 0
	if err := zero.VerifyPrefix(entries); err == nil {
		t.Fatal("zero-entry receipt must fail")
	}
}
