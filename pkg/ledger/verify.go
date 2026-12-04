package ledger

import (
	"fmt"
	"math"
)

// HashEntry returns the canonical hash of an entry, excluding its Hash and
// Signature fields. It is exported so verifiers outside this package (notably
// export documents) can recompute the chain from first principles instead of
// trusting the hashes a document carries.
func HashEntry(e Entry) (string, error) { return hashEntry(e) }

// VerifyEntries recomputes every hash and checks the chain links of an
// arbitrary slice of entries. It reports every problem it finds rather than
// stopping at the first, so a verifier can show the full damage.
func VerifyEntries(entries []Entry) []string {
	var problems []string
	var prev string
	for i, e := range entries {
		if e.Seq != uint64(i) {
			problems = append(problems, fmt.Sprintf("entry %d: seq is %d", i, e.Seq))
		}
		if e.PrevHash != prev {
			problems = append(problems, fmt.Sprintf("entry %d: prev_hash does not link to entry %d", i, i-1))
		}
		got, err := hashEntry(e)
		if err != nil {
			problems = append(problems, fmt.Sprintf("entry %d: %v", i, err))
		} else if got != e.Hash {
			problems = append(problems, fmt.Sprintf("entry %d: hash does not match its contents", i))
		}
		prev = e.Hash
	}
	return append(problems, totalsOverflow(entries)...)
}

// totalsOverflow reports any currency whose revenue or cost sum does not fit
// in int64, which TotalsOf would otherwise silently wrap.
func totalsOverflow(entries []Entry) []string {
	type key struct {
		cur  string
		kind Kind
	}
	sums := map[key]int64{}
	bad := map[key]bool{}
	var problems []string
	for i, e := range entries {
		k := key{e.Currency, e.Kind}
		if bad[k] {
			continue
		}
		if e.Amount < 0 || sums[k] > math.MaxInt64-e.Amount {
			bad[k] = true
			problems = append(problems, fmt.Sprintf("entry %d: %s %s total overflows int64 micro-units", i, e.Currency, e.Kind))
			continue
		}
		sums[k] += e.Amount
	}
	return problems
}

// TotalsOf computes totals for an arbitrary slice of entries, so a verifier can
// confirm that a document's summary agrees with its detail.
func TotalsOf(entries []Entry) []Totals {
	byCur := map[string]*Totals{}
	var order []string
	for _, e := range entries {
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
