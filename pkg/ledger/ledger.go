// Package ledger implements the append-only, hash-chained P&L ledger.
package ledger

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Kind is the direction of a ledger entry.
type Kind string

const (
	// KindCost is money the agent spent (inference, tool calls, gas).
	KindCost Kind = "cost"
	// KindRevenue is money the agent earned (payments received).
	KindRevenue Kind = "revenue"
)

// Entry is one immutable line in the ledger.
type Entry struct {
	Seq       uint64    `json:"seq"`
	Time      time.Time `json:"time"`
	Kind      Kind      `json:"kind"`
	Amount    int64     `json:"amount_micros"` // micro-units of the account currency
	Currency  string    `json:"currency"`
	Category  string    `json:"category"` // e.g. "llm.tokens", "tool.call", "payment.in"
	Memo      string    `json:"memo,omitempty"`
	Ref       string    `json:"ref,omitempty"`       // external reference (tx hash, invoice id)
	PrevHash  string    `json:"prev_hash"`           // hash of the previous entry, "" for genesis
	Hash      string    `json:"hash"`                // hash of this entry's canonical form
	Signature string    `json:"signature,omitempty"` // detached signature over Hash
}

// Ledger is a hash-chained list of entries persisted as JSON lines.
type Ledger struct {
	mu      sync.Mutex
	path    string
	entries []Entry
}

// ErrChainBroken is returned when the hash chain does not verify.
var ErrChainBroken = errors.New("ledger: hash chain is broken")

// Open loads a ledger from path, creating it if it does not exist.
func Open(path string) (*Ledger, error) {
	l := &Ledger{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return l, nil
	}
	if err := json.Unmarshal(data, &l.entries); err != nil {
		return nil, fmt.Errorf("ledger: parse %s: %w", path, err)
	}
	return l, nil
}

// Entries returns a copy of the current entries.
func (l *Ledger) Entries() []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Entry, len(l.entries))
	copy(out, l.entries)
	return out
}

// Append adds an entry, chaining it to the previous hash, and persists the ledger.
func (l *Ledger) Append(e Entry) (Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if e.Kind != KindCost && e.Kind != KindRevenue {
		return Entry{}, fmt.Errorf("ledger: unknown kind %q", e.Kind)
	}
	if e.Amount <= 0 {
		return Entry{}, errors.New("ledger: amount must be positive")
	}
	if e.Currency == "" {
		return Entry{}, errors.New("ledger: currency is required")
	}
	if e.Time.IsZero() {
		e.Time = time.Now().UTC()
	}
	e.Seq = uint64(len(l.entries))
	if n := len(l.entries); n > 0 {
		e.PrevHash = l.entries[n-1].Hash
	}
	h, err := hashEntry(e)
	if err != nil {
		return Entry{}, err
	}
	e.Hash = h

	l.entries = append(l.entries, e)
	if err := l.persist(); err != nil {
		l.entries = l.entries[:len(l.entries)-1]
		return Entry{}, err
	}
	return e, nil
}

// SetSignature stores a signature on the entry with the given sequence number.
func (l *Ledger) SetSignature(seq uint64, sig string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if seq >= uint64(len(l.entries)) {
		return fmt.Errorf("ledger: no entry with seq %d", seq)
	}
	l.entries[seq].Signature = sig
	return l.persist()
}

// Verify recomputes every hash and checks the chain links.
func (l *Ledger) Verify() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return verifyEntries(l.entries)
}

func verifyEntries(entries []Entry) error {
	var prev string
	for i, e := range entries {
		if e.Seq != uint64(i) {
			return fmt.Errorf("%w: entry %d has seq %d", ErrChainBroken, i, e.Seq)
		}
		if e.PrevHash != prev {
			return fmt.Errorf("%w: entry %d prev_hash mismatch", ErrChainBroken, i)
		}
		got, err := hashEntry(e)
		if err != nil {
			return err
		}
		if got != e.Hash {
			return fmt.Errorf("%w: entry %d hash mismatch", ErrChainBroken, i)
		}
		prev = e.Hash
	}
	return nil
}

// Totals sums revenue and cost per currency.
type Totals struct {
	Currency string `json:"currency"`
	Revenue  int64  `json:"revenue_micros"`
	Cost     int64  `json:"cost_micros"`
	Net      int64  `json:"net_micros"`
	Entries  int    `json:"entries"`
}

// Totals computes the P&L grouped by currency.
func (l *Ledger) Totals() []Totals {
	l.mu.Lock()
	defer l.mu.Unlock()
	byCur := map[string]*Totals{}
	var order []string
	for _, e := range l.entries {
		t, ok := byCur[e.Currency]
		if !ok {
			t = &Totals{Currency: e.Currency}
			byCur[e.Currency] = t
			order = append(order, e.Currency)
		}
		if e.Kind == KindRevenue {
			t.Revenue += e.Amount
		} else {
			t.Cost += e.Amount
		}
		t.Entries++
	}
	out := make([]Totals, 0, len(order))
	for _, c := range order {
		t := byCur[c]
		t.Net = t.Revenue - t.Cost
		out = append(out, *t)
	}
	return out
}

// hashEntry hashes the canonical fields of an entry, excluding Hash and Signature.
func hashEntry(e Entry) (string, error) {
	canon := struct {
		Seq      uint64 `json:"seq"`
		Time     string `json:"time"`
		Kind     Kind   `json:"kind"`
		Amount   int64  `json:"amount_micros"`
		Currency string `json:"currency"`
		Category string `json:"category"`
		Memo     string `json:"memo,omitempty"`
		Ref      string `json:"ref,omitempty"`
		PrevHash string `json:"prev_hash"`
	}{
		Seq:      e.Seq,
		Time:     e.Time.UTC().Format(time.RFC3339Nano),
		Kind:     e.Kind,
		Amount:   e.Amount,
		Currency: e.Currency,
		Category: e.Category,
		Memo:     e.Memo,
		Ref:      e.Ref,
		PrevHash: e.PrevHash,
	}
	b, err := json.Marshal(canon)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func (l *Ledger) persist() error {
	if dir := filepath.Dir(l.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	b, err := json.MarshalIndent(l.entries, "", "  ")
	if err != nil {
		return err
	}
	tmp := l.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, l.path)
}
