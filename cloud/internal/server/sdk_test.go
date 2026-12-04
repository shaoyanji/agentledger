package server

import (
	"context"
	"testing"

	"github.com/shaoyanji/agentledger/pkg/client"
	"github.com/shaoyanji/agentledger/pkg/export"
)

// TestGoSDKEndToEnd drives the real server with the Go SDK.
func TestGoSDKEndToEnd(t *testing.T) {
	h := newHarness(t, nil)
	tn := h.tenant("a@example.com", "bot")
	c := client.New(h.URL, tn.Key)
	ctx := context.Background()
	in := []client.Entry{client.Revenue("3", "USD", "bounty"), client.Cost(client.Micros(4200), "USD", "llm.tokens")}
	in[0].IdempotencyKey = "pay-1"
	res, err := c.Append(ctx, in...)
	if err != nil || res.Appended != 2 {
		t.Fatal(res, err)
	}
	res, err = c.Append(ctx, in[0])
	if err != nil || res.Replayed != 1 {
		t.Fatal("retry must replay", res, err)
	}
	tot, err := c.Totals(ctx)
	if err != nil || tot[0].NetMicros != 2_995_800 {
		t.Fatal(tot, err)
	}
	raw, err := c.Export(ctx)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := export.Parse(raw)
	if err != nil || len(doc.Verify()) != 0 {
		t.Fatal("SDK export must verify", err)
	}
	if _, err := client.New(h.URL, "alg_live_bogus").Totals(ctx); err == nil {
		t.Fatal("bogus key accepted")
	} else if e, ok := err.(*client.Error); !ok || e.Status != 401 {
		t.Fatal(err)
	}
}
