package export

import (
	"path/filepath"
	"testing"

	"github.com/shaoyanji/agentledger/pkg/ledger"
	"github.com/shaoyanji/agentledger/pkg/sign"
)

func build(t *testing.T) (*Document, *sign.Keypair) {
	t.Helper()
	l, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []ledger.Entry{
		{Kind: ledger.KindRevenue, Amount: 10_000_000, Currency: "USD", Category: "payment.in"},
		{Kind: ledger.KindCost, Amount: 3_000_000, Currency: "USD", Category: "llm.tokens"},
	} {
		if _, err := l.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	doc, err := Build("test-agent", "hedera", "0.0.1234", l)
	if err != nil {
		t.Fatal(err)
	}
	kp, err := sign.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return doc, kp
}

func TestSignedExportVerifies(t *testing.T) {
	doc, kp := build(t)
	if err := doc.Sign(kp); err != nil {
		t.Fatal(err)
	}
	if problems := doc.Verify(); len(problems) != 0 {
		t.Fatalf("expected no problems, got %v", problems)
	}
}

func TestUnsignedExportVerifies(t *testing.T) {
	doc, _ := build(t)
	if problems := doc.Verify(); len(problems) != 0 {
		t.Fatalf("expected no problems, got %v", problems)
	}
}

func TestTamperedAmountFailsDigest(t *testing.T) {
	doc, kp := build(t)
	if err := doc.Sign(kp); err != nil {
		t.Fatal(err)
	}
	doc.Entries[0].Amount = 999_000_000
	problems := doc.Verify()
	if len(problems) == 0 {
		t.Fatal("expected problems after tampering")
	}
}

// A clever forger edits an amount and recomputes the digest and signature.
// The per-entry hash check must still catch it.
func TestTamperedAmountWithRecomputedDigestStillFails(t *testing.T) {
	doc, kp := build(t)
	doc.Entries[0].Amount = 999_000_000
	d, err := doc.computeDigest()
	if err != nil {
		t.Fatal(err)
	}
	doc.Digest = d
	if err := doc.Sign(kp); err != nil {
		t.Fatal(err)
	}
	problems := doc.Verify()
	if len(problems) == 0 {
		t.Fatal("expected the entry hash check to catch a re-digested forgery")
	}
	found := false
	for _, p := range problems {
		if p == "entry 0: hash does not match its contents" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected an entry hash mismatch, got %v", problems)
	}
}

// Editing the totals to inflate the P&L must be caught even if the digest is
// recomputed, because the totals no longer agree with the entries.
func TestTamperedTotalsFail(t *testing.T) {
	doc, kp := build(t)
	doc.Totals[0].Revenue = 999_000_000
	d, err := doc.computeDigest()
	if err != nil {
		t.Fatal(err)
	}
	doc.Digest = d
	if err := doc.Sign(kp); err != nil {
		t.Fatal(err)
	}
	problems := doc.Verify()
	if len(problems) == 0 {
		t.Fatal("expected tampered totals to fail")
	}
}

func TestWrongKeyFailsSignature(t *testing.T) {
	doc, kp := build(t)
	if err := doc.Sign(kp); err != nil {
		t.Fatal(err)
	}
	other, err := sign.Generate()
	if err != nil {
		t.Fatal(err)
	}
	doc.PublicKey = other.PublicHex()
	if problems := doc.Verify(); len(problems) == 0 {
		t.Fatal("expected a signature failure")
	}
}

func TestRoundTripThroughJSON(t *testing.T) {
	doc, kp := build(t)
	if err := doc.Sign(kp); err != nil {
		t.Fatal(err)
	}
	b, err := jsonMarshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if problems := parsed.Verify(); len(problems) != 0 {
		t.Fatalf("expected no problems after round trip, got %v", problems)
	}
}

func TestMerkleRootPresentAndVerifies(t *testing.T) {
	doc, _ := build(t)
	if doc.MerkleRoot == "" {
		t.Fatal("expected a merkle root on the document")
	}
	if problems := doc.Verify(); len(problems) != 0 {
		t.Fatalf("expected no problems, got %v", problems)
	}
}

func TestTamperedMerkleRootFails(t *testing.T) {
	doc, _ := build(t)
	doc.MerkleRoot = "00"
	if problems := doc.Verify(); len(problems) == 0 {
		t.Fatal("expected a bad merkle root to fail")
	}
}

func TestProofForEntryVerifiesAgainstRoot(t *testing.T) {
	doc, _ := build(t)
	for i := range doc.Entries {
		p, err := doc.Proof(i)
		if err != nil {
			t.Fatal(err)
		}
		if p.Root != doc.MerkleRoot {
			t.Fatalf("proof root %s != document root %s", p.Root, doc.MerkleRoot)
		}
		if err := p.Verify(); err != nil {
			t.Fatalf("entry %d proof: %v", i, err)
		}
	}
}

func TestEmptyLedgerExports(t *testing.T) {
	l, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := Build("empty", "local", "a", l)
	if err != nil {
		t.Fatal(err)
	}
	if doc.MerkleRoot != "" {
		t.Error("expected no merkle root for an empty ledger")
	}
	if problems := doc.Verify(); len(problems) != 0 {
		t.Fatalf("expected no problems, got %v", problems)
	}
}
