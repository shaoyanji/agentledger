package anchoring_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/shaoyanji/agentledger/cloud/internal/anchoring"
	"github.com/shaoyanji/agentledger/cloud/internal/dbtest"
	"github.com/shaoyanji/agentledger/cloud/internal/hedera"
	"github.com/shaoyanji/agentledger/cloud/internal/secure"
	"github.com/shaoyanji/agentledger/cloud/internal/store"
	"github.com/shaoyanji/agentledger/pkg/anchor"
	"github.com/shaoyanji/agentledger/pkg/ledger"
)

type fakeSubmitter struct{ n int }

func (f *fakeSubmitter) Submit(context.Context, []byte) (string, error) {
	f.n++
	return fmt.Sprintf("0.0.5@1700000000.%09d", f.n), nil
}

func TestRunOnceAnchorsGrownAgents(t *testing.T) {
	ctx := context.Background()
	s := store.New(dbtest.Pool(t))
	_, o, _ := s.Signup(ctx, "a@example.com", "h", "A", "free")
	id := secure.UUID()
	ag, err := s.CreateAgent(ctx, o.ID, store.NewAgent{ID: id, Name: "bot", PublicKey: fmt.Sprintf("%064x", 1), SealedKey: []byte{1}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	sub := &fakeSubmitter{}
	base := &hedera.Publisher{Submitter: sub, Network: "testnet"}
	a := &anchoring.Anchorer{Store: s, Publisher: func(agent string) anchor.Publisher { return base.WithAgent(agent) }}

	if n, err := a.RunOnce(ctx); err != nil || n != 0 {
		t.Fatalf("empty: %d %v", n, err)
	}
	add := func(k string) {
		if _, err := s.AppendEntries(ctx, o.ID, ag.ID, "", []store.NewEntry{{Kind: ledger.KindRevenue, Amount: 7, Currency: "USD", Category: "x", IdempotencyKey: k}}, 0); err != nil {
			t.Fatal(err)
		}
	}
	add("1")
	add("2")
	if n, err := a.RunOnce(ctx); err != nil || n != 1 {
		t.Fatalf("first run: %d %v", n, err)
	}
	if n, _ := a.RunOnce(ctx); n != 0 || sub.n != 1 {
		t.Fatal("unchanged chain re-anchored")
	}
	add("3")
	if n, _ := a.RunOnce(ctx); n != 1 {
		t.Fatal("grown chain not anchored")
	}
	list, _ := s.Anchors(ctx, o.ID, ag.ID, 0)
	entries, _ := s.AllEntries(ctx, o.ID, ag.ID)
	if len(list) != 2 || list[0].Receipt.Entries != 3 || list[1].Receipt.Entries != 2 {
		t.Fatalf("%+v", list)
	}
	for _, an := range list {
		if err := an.Receipt.VerifyPrefix(entries); err != nil {
			t.Fatalf("stored receipt does not verify: %v", err)
		}
		if an.Receipt.ExplorerURL == "" || an.Receipt.Chain != "hedera" {
			t.Fatal("receipt missing hedera fields")
		}
	}
}

func TestAnchorAgentManualIsBounded(t *testing.T) {
	ctx := context.Background()
	s := store.New(dbtest.Pool(t))
	_, o, _ := s.Signup(ctx, "a@example.com", "h", "A", "free")
	ag, _ := s.CreateAgent(ctx, o.ID, store.NewAgent{ID: secure.UUID(), Name: "bot", PublicKey: fmt.Sprintf("%064x", 1), SealedKey: []byte{1}}, 0)
	sub := &fakeSubmitter{}
	base := &hedera.Publisher{Submitter: sub, Network: "testnet"}
	a := &anchoring.Anchorer{Store: s, Publisher: func(agent string) anchor.Publisher { return base.WithAgent(agent) }}
	add := func(k string) {
		if _, err := s.AppendEntries(ctx, o.ID, ag.ID, "", []store.NewEntry{{Kind: ledger.KindCost, Amount: 1, Currency: "USD", Category: "x", IdempotencyKey: k}}, 0); err != nil {
			t.Fatal(err)
		}
	}
	add("1")
	t0 := time.Now().UTC()
	s.Now = func() time.Time { return t0 }
	if _, err := a.AnchorAgentManual(ctx, o.ID, ag.ID); err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time { return t0.Add(time.Hour) }
	if _, err := a.AnchorAgentManual(ctx, o.ID, ag.ID); !errors.Is(err, anchoring.ErrUpToDate) {
		t.Fatalf("unchanged head re-published: %v", err)
	}
	add("2")
	s.Now = func() time.Time { return t0.Add(time.Minute) }
	if _, err := a.AnchorAgentManual(ctx, o.ID, ag.ID); !errors.Is(err, anchoring.ErrTooSoon) {
		t.Fatalf("want rate limit: %v", err)
	}
	s.Now = func() time.Time { return t0.Add(anchoring.DefaultManualInterval + time.Second) }
	if _, err := a.AnchorAgentManual(ctx, o.ID, ag.ID); err != nil {
		t.Fatal(err)
	}
	if sub.n != 2 {
		t.Fatalf("submissions: %d", sub.n)
	}
}
