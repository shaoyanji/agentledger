package anchor

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/shaoyanji/agentledger/pkg/ledger"
	"github.com/shaoyanji/agentledger/pkg/merkle"
)

// Receipt is the proof that a Merkle root was published at a point in time.
type Receipt struct {
	// Version is the receipt format version.
	Version string `json:"version"`
	// Root is the hex Merkle root that was anchored.
	Root string `json:"root"`
	// Entries is the number of entries the root covers.
	Entries int `json:"entries"`
	// HeadHash is the hash of the last entry, a convenient short commitment.
	HeadHash string `json:"head_hash,omitempty"`
	// Chain identifies the publisher that recorded the root, e.g. "local" or
	// "hedera". It describes where the root actually landed, so it must never
	// be overwritten with the settlement chain the agent is configured for.
	Chain string `json:"chain"`
	// Network is the publisher's network, e.g. "hedera-testnet".
	Network string `json:"network,omitempty"`
	// SettlementChain is the chain the agent's own account lives on. It is
	// metadata about the agent, not about where the root was published, and is
	// kept separate so a local anchor cannot masquerade as an on-chain one.
	SettlementChain string `json:"settlement_chain,omitempty"`
	// SettlementNetwork is the settlement chain's network name.
	SettlementNetwork string `json:"settlement_network,omitempty"`
	// TxID is the on-chain transaction id, when there is one.
	TxID string `json:"tx_id,omitempty"`
	// ExplorerURL is a link a third party can click to see the publication.
	ExplorerURL string `json:"explorer_url,omitempty"`
	// AnchoredAt is when the root was published.
	AnchoredAt time.Time `json:"anchored_at"`
}

// ErrReceiptMismatch is returned when a receipt does not describe the ledger.
var ErrReceiptMismatch = errors.New("anchor: receipt does not match the ledger")

// Publisher publishes a root and returns where it landed.
type Publisher interface {
	// Name identifies the publisher, e.g. "hedera".
	Name() string
	// Publish records root and returns a receipt fragment.
	Publish(root string, entries int) (Receipt, error)
}

// LocalPublisher appends every anchor to an append-only journal file.
//
// It is development only: it proves the plumbing, not immutability, because
// anyone who can write the file can rewrite it. A Hedera submitter implements
// the same interface by submitting a transaction and returning its id.
type LocalPublisher struct {
	// Dir holds the journal file.
	Dir string
}

// journalName is the append-only anchor log inside the publisher's directory.
const journalName = "anchors.jsonl"

// Name implements Publisher.
func (l LocalPublisher) Name() string { return "local" }

// Publish implements Publisher. It appends one JSON line to the journal and
// returns the receipt; the caller decides where to persist the receipt itself.
func (l LocalPublisher) Publish(root string, entries int) (Receipt, error) {
	if l.Dir == "" {
		return Receipt{}, errors.New("anchor: local publisher has no directory")
	}
	if err := os.MkdirAll(l.Dir, 0o700); err != nil {
		return Receipt{}, err
	}
	rec := Receipt{
		Version:    "0.1.0",
		Root:       root,
		Entries:    entries,
		Chain:      "local",
		Network:    "local",
		AnchoredAt: time.Now().UTC(),
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return Receipt{}, err
	}
	f, err := os.OpenFile(filepath.Join(l.Dir, journalName), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return Receipt{}, err
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		return Receipt{}, err
	}
	return rec, nil
}

// Journal returns every receipt recorded by a LocalPublisher, oldest first.
func Journal(dir string) ([]Receipt, error) {
	b, err := os.ReadFile(filepath.Join(dir, journalName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Receipt
	for _, line := range splitLines(b) {
		if len(line) == 0 {
			continue
		}
		var r Receipt
		if err := json.Unmarshal(line, &r); err != nil {
			return nil, fmt.Errorf("anchor: journal: %w", err)
		}
		out = append(out, r)
	}
	return out, nil
}

// New builds a receipt for a ledger using a publisher.
//
// The ledger is verified before the root is computed. Without that check the
// root is a commitment to whatever hashes happen to be stored, so an entry
// whose amount was edited while its hash was left alone would be anchored as
// if it were authentic. Anchoring a ledger you have not verified publishes a
// lie with a timestamp on it.
func New(l *ledger.Ledger, p Publisher) (Receipt, error) {
	if err := l.Verify(); err != nil {
		return Receipt{}, fmt.Errorf("anchor: refusing to anchor an unverified ledger: %w", err)
	}
	entries := l.Entries()
	if len(entries) == 0 {
		return Receipt{}, merkle.ErrEmptyTree
	}
	hashes := make([]string, len(entries))
	for i, e := range entries {
		hashes[i] = e.Hash
	}
	root, err := merkle.Root(hashes)
	if err != nil {
		return Receipt{}, err
	}
	rec, err := p.Publish(root, len(entries))
	if err != nil {
		return Receipt{}, err
	}
	rec.HeadHash = entries[len(entries)-1].Hash
	return rec, nil
}

// Verify checks a receipt against a ledger: the ledger itself must be intact,
// the root must recompute from the entries, and the entry count and head hash
// must agree.
//
// The ledger is verified first. A receipt is only meaningful if the entries it
// covers are the entries that were anchored, and a tampered entry keeps its
// stored hash, so recomputing the root alone would happily confirm a forged
// ledger.
func (r *Receipt) Verify(l *ledger.Ledger) error {
	if err := l.Verify(); err != nil {
		return fmt.Errorf("%w: ledger is not intact: %w", ErrReceiptMismatch, err)
	}
	entries := l.Entries()
	if r.Entries != len(entries) {
		return fmt.Errorf("%w: receipt covers %d entries, ledger has %d", ErrReceiptMismatch, r.Entries, len(entries))
	}
	if len(entries) == 0 {
		return fmt.Errorf("%w: ledger is empty", ErrReceiptMismatch)
	}
	hashes := make([]string, len(entries))
	for i, e := range entries {
		hashes[i] = e.Hash
	}
	root, err := merkle.Root(hashes)
	if err != nil {
		return err
	}
	if root != r.Root {
		return fmt.Errorf("%w: root mismatch (receipt %s, ledger %s)", ErrReceiptMismatch, r.Root, root)
	}
	if r.HeadHash != "" && r.HeadHash != entries[len(entries)-1].Hash {
		return fmt.Errorf("%w: head hash mismatch", ErrReceiptMismatch)
	}
	return nil
}

// Parse decodes a receipt from JSON.
func Parse(b []byte) (*Receipt, error) {
	var r Receipt
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("anchor: parse: %w", err)
	}
	return &r, nil
}

func splitLines(b []byte) [][]byte {
	var out [][]byte
	start := 0
	for i, c := range b {
		if c == '\n' {
			out = append(out, b[start:i])
			start = i + 1
		}
	}
	if start < len(b) {
		out = append(out, b[start:])
	}
	return out
}

// VerifyPrefix checks a receipt against the first r.Entries entries of a
// chain. A receipt for an earlier head still commits to that prefix, so
// older anchors stay checkable as the ledger grows. The prefix itself must
// verify as a hash chain.
func (r *Receipt) VerifyPrefix(entries []ledger.Entry) error {
	if r.Entries <= 0 {
		return fmt.Errorf("%w: receipt covers no entries", ErrReceiptMismatch)
	}
	if r.Entries > len(entries) {
		return fmt.Errorf("%w: receipt covers %d entries, document has %d", ErrReceiptMismatch, r.Entries, len(entries))
	}
	if problems := ledger.VerifyEntries(entries[:r.Entries]); len(problems) > 0 {
		return fmt.Errorf("%w: %s", ledger.ErrChainBroken, problems[0])
	}
	return r.Verify(ledger.FromEntries(entries[:r.Entries]))
}
