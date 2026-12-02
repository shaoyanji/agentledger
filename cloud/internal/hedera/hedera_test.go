package hedera

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shaoyanji/agentledger/pkg/anchor"
	"github.com/shaoyanji/agentledger/pkg/ledger"
)

type fake struct {
	msgs [][]byte
	err  error
}

func (f *fake) Submit(_ context.Context, m []byte) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	f.msgs = append(f.msgs, m)
	return "0.0.1234@1700000000.000000001", nil
}

var _ anchor.Publisher = (*Publisher)(nil)

func TestPublishProducesVerifiableReceipt(t *testing.T) {
	l := ledger.FromEntries(nil)
	for i := 0; i < 3; i++ {
		if _, err := l.Append(ledger.Entry{Kind: ledger.KindCost, Amount: 10, Currency: "USD", Category: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	f := &fake{}
	p := (&Publisher{Submitter: f, Network: "testnet", TopicID: "0.0.99"}).WithAgent("agent-1")
	rec, err := anchor.New(l, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Verify(l); err != nil {
		t.Fatalf("receipt must verify against the ledger: %v", err)
	}
	if rec.Chain != "hedera" || rec.Network != "hedera-testnet" || rec.TxID == "" ||
		rec.ExplorerURL != "https://hashscan.io/testnet/transaction/0.0.1234@1700000000.000000001" {
		t.Fatalf("receipt %+v", rec)
	}
	var m Message
	if err := json.Unmarshal(f.msgs[0], &m); err != nil {
		t.Fatal(err)
	}
	if m.V != 1 || m.Type != "agentledger.anchor" || m.Root != rec.Root || m.Entries != 3 || m.Agent != "agent-1" {
		t.Fatalf("message %+v", m)
	}
}

func TestPublishErrors(t *testing.T) {
	root := strings.Repeat("ab", 32)
	if _, err := (&Publisher{}).Publish(root, 1); err == nil {
		t.Fatal("unconfigured publisher")
	}
	p := &Publisher{Submitter: &fake{}, Network: "testnet"}
	if _, err := p.Publish("nothex", 1); err == nil {
		t.Fatal("bad root accepted")
	}
	if _, err := p.Publish(root, 0); err == nil {
		t.Fatal("zero entries accepted")
	}
	p.Submitter = &fake{err: errors.New("boom")}
	if _, err := p.Publish(root, 1); err == nil {
		t.Fatal("submit error swallowed")
	}
}

type slow struct{}

func (slow) Submit(ctx context.Context, _ []byte) (string, error) { <-ctx.Done(); return "", ctx.Err() }

func TestPublishTimeout(t *testing.T) {
	p := &Publisher{Submitter: slow{}, Network: "testnet", Timeout: 10 * time.Millisecond}
	if _, err := p.Publish(strings.Repeat("ab", 32), 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want deadline, got %v", err)
	}
}

func TestNewSDKSubmitterValidatesConfig(t *testing.T) {
	if _, err := NewSDKSubmitter("testnet", "not-an-account", "x", "0.0.1"); err == nil {
		t.Fatal("bad operator id accepted")
	}
	if _, err := NewSDKSubmitter("testnet", "0.0.2", "not-a-key", "0.0.1"); err == nil {
		t.Fatal("bad key accepted")
	}
}
