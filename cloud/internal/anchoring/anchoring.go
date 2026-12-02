// Package anchoring periodically publishes each agent's Merkle root.
package anchoring

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/shaoyanji/agentledger/cloud/internal/store"
	"github.com/shaoyanji/agentledger/pkg/anchor"
	"github.com/shaoyanji/agentledger/pkg/ledger"
)

// lockKey is the advisory lock held while a run is in progress.
const lockKey = 0x61676c61 // "agla"

// PublisherFor returns the publisher to use for one agent.
type PublisherFor func(agentID string) anchor.Publisher

// Anchorer anchors agents whose chains grew since their last receipt.
type Anchorer struct {
	Store     *store.Store
	Publisher PublisherFor
	Log       *slog.Logger
	Batch     int
}

// AnchorAgent verifies one agent's chain and anchors its current head.
// It refuses to anchor a chain that does not verify.
func (a *Anchorer) AnchorAgent(ctx context.Context, orgID, agentID string) (store.Anchor, error) {
	entries, err := a.Store.AllEntries(ctx, orgID, agentID)
	if err != nil {
		return store.Anchor{}, err
	}
	if len(entries) == 0 {
		return store.Anchor{}, fmt.Errorf("anchoring: agent has no entries")
	}
	if p := ledger.VerifyEntries(entries); len(p) > 0 {
		return store.Anchor{}, fmt.Errorf("anchoring: chain does not verify, refusing to anchor: %s", p[0])
	}
	l := ledger.FromEntries(entries)
	rec, err := anchor.New(l, a.Publisher(agentID))
	if err != nil {
		return store.Anchor{}, err
	}
	if err := rec.Verify(l); err != nil {
		return store.Anchor{}, err
	}
	return a.Store.InsertAnchor(ctx, orgID, agentID, rec)
}

// RunOnce anchors every pending agent, if this replica wins the lock.
// It returns the number of anchors written.
func (a *Anchorer) RunOnce(ctx context.Context) (int, error) {
	n := 0
	batch := a.Batch
	if batch <= 0 {
		batch = 500
	}
	_, err := a.Store.TryAdvisoryLock(ctx, lockKey, func(ctx context.Context) error {
		cands, err := a.Store.AgentsNeedingAnchor(ctx, batch)
		if err != nil {
			return err
		}
		for _, c := range cands {
			if _, err := a.AnchorAgent(ctx, c.OrgID, c.AgentID); err != nil {
				a.log().Error("anchor failed", "org", c.OrgID, "agent", c.AgentID, "err", err)
				continue
			}
			n++
		}
		return nil
	})
	return n, err
}

// Loop runs RunOnce every interval until ctx is done.
func (a *Anchorer) Loop(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n, err := a.RunOnce(ctx); err != nil {
				a.log().Error("anchor run failed", "err", err)
			} else if n > 0 {
				a.log().Info("anchored", "agents", n)
			}
		}
	}
}

func (a *Anchorer) log() *slog.Logger {
	if a.Log != nil {
		return a.Log
	}
	return slog.Default()
}
