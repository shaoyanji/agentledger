package server

import (
	"context"
	"fmt"
	"time"

	"github.com/shaoyanji/agentledger/cloud/internal/store"
	"github.com/shaoyanji/agentledger/pkg/export"
	"github.com/shaoyanji/agentledger/pkg/ledger"
)

// AnchorCheck is one stored receipt and whether it still verifies.
type AnchorCheck struct {
	store.Anchor
	OK    bool
	Error string
}

// Verification is everything the public page and the dashboard show.
type Verification struct {
	Agent    store.Agent
	Doc      *export.Document // nil when the chain does not verify
	Entries  []ledger.Entry
	Totals   []ledger.Totals
	Anchors  []AnchorCheck
	Problems []string
	Pass     bool
	Checked  time.Time
}

// verify rebuilds the agent's export from the stored rows and runs every
// check a skeptic would: the five export.Document checks (per-entry hashes,
// chain links, totals, Merkle root, digest, signature), the stored head
// against the chain, and every anchor receipt against its chain prefix.
// A chain that fails is never signed.
func (s *Server) verify(ctx context.Context, a store.Agent) (*Verification, error) {
	entries, err := s.store.AllEntries(ctx, a.OrgID, a.ID)
	if err != nil {
		return nil, err
	}
	anchors, err := s.store.Anchors(ctx, a.OrgID, a.ID, 100)
	if err != nil {
		return nil, err
	}
	v := &Verification{Agent: a, Entries: entries, Totals: ledger.TotalsOf(entries), Checked: s.now().UTC()}
	v.Problems = append(v.Problems, ledger.VerifyEntries(entries)...)
	if int64(len(entries)) != a.Entries() {
		v.Problems = append(v.Problems, fmt.Sprintf("agent head records %d entries but %d are stored", a.Entries(), len(entries)))
	} else if len(entries) > 0 && entries[len(entries)-1].Hash != a.HeadHash {
		v.Problems = append(v.Problems, "agent head hash does not match the last entry")
	}
	for _, an := range anchors {
		c := AnchorCheck{Anchor: an, OK: true}
		if err := an.Receipt.VerifyPrefix(entries); err != nil {
			c.OK, c.Error = false, err.Error()
			v.Problems = append(v.Problems, fmt.Sprintf("anchor %s (%d entries): %v", an.Receipt.TxID, an.Receipt.Entries, err))
		}
		v.Anchors = append(v.Anchors, c)
	}
	if len(v.Problems) == 0 {
		doc, err := export.Build(a.Name, a.Chain, a.Account, ledger.FromEntries(entries))
		if err != nil {
			v.Problems = append(v.Problems, err.Error())
		} else {
			kp, err := s.keypair(a)
			if err != nil {
				return nil, fmt.Errorf("open signing key: %w", err)
			}
			if kp.PublicHex() != a.PublicKey {
				v.Problems = append(v.Problems, "signing key does not match the agent's published public key")
			} else if err := doc.Sign(kp); err != nil {
				return nil, err
			} else {
				v.Problems = append(v.Problems, doc.Verify()...)
				v.Doc = doc
			}
		}
	}
	v.Pass = len(v.Problems) == 0
	return v, nil
}
