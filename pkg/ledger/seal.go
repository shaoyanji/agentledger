package ledger

import (
	"errors"
	"fmt"
	"time"
)

// Seal validates e and links it into a chain at position seq after prevHash,
// returning the entry with Seq, PrevHash and Hash set. It is the single step
// (*Ledger).Append performs per entry, exposed so a ledger stored somewhere
// other than a file (a database row per entry, say) is chained by exactly the
// same code. Pass prevHash "" for the genesis entry (seq 0).
func Seal(e Entry, seq uint64, prevHash string) (Entry, error) {
	if e.Kind != KindCost && e.Kind != KindRevenue {
		return Entry{}, fmt.Errorf("ledger: unknown kind %q", e.Kind)
	}
	if e.Amount <= 0 {
		return Entry{}, errors.New("ledger: amount must be positive")
	}
	if e.Currency == "" {
		return Entry{}, errors.New("ledger: currency is required")
	}
	if (seq == 0) != (prevHash == "") {
		return Entry{}, errors.New("ledger: only the genesis entry may have an empty prev_hash")
	}
	if e.Time.IsZero() {
		e.Time = time.Now().UTC()
	}
	e.Seq = seq
	e.PrevHash = prevHash
	h, err := hashEntry(e)
	if err != nil {
		return Entry{}, err
	}
	e.Hash = h
	return e, nil
}

// FromEntries returns an in-memory ledger holding a copy of entries. It is
// never written to disk: Append and SetSignature only change memory. Use it to
// run Verify, Totals, export.Build or anchor checks over entries loaded from
// somewhere other than a ledger file.
func FromEntries(entries []Entry) *Ledger {
	cp := make([]Entry, len(entries))
	copy(cp, entries)
	return &Ledger{entries: cp}
}
