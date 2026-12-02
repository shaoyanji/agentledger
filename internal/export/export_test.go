package export

import (
	"path/filepath"
	"testing"

	"github.com/shaoyanji/agentledger/internal/ledger"
	"github.com/shaoyanji/agentledger/internal/sign"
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
