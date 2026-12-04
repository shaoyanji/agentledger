// Package amount converts between decimal strings and integer micro-units.
//
// Money crosses every boundary of agentledger (CLI flags, the HTTP API, SDKs)
// as a decimal string and is stored as an int64 count of millionths. Parsing
// is done with integer arithmetic only, so no float ever touches the books.
package amount

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// Scale is the number of micro-units in one whole unit.
const Scale = 1_000_000

// ErrInvalid is returned for strings that are not a plain positive decimal.
var ErrInvalid = errors.New("amount: must be a decimal string like \"12.50\" with at most 6 decimal places")

// ErrOverflow is returned when an amount does not fit in int64 micro-units.
var ErrOverflow = errors.New("amount: too large")

// Parse converts a non-negative decimal string ("0.0042", "12", "12.500000")
// to micro-units. It rejects signs, exponents, whitespace, thousands
// separators, a bare ".", and more than six decimal places.
func Parse(s string) (int64, error) {
	if s == "" {
		return 0, ErrInvalid
	}
	whole, frac, hasDot := strings.Cut(s, ".")
	if whole == "" || (hasDot && frac == "") || len(frac) > 6 {
		return 0, ErrInvalid
	}
	if !digits(whole) || !digits(frac) {
		return 0, ErrInvalid
	}
	var w int64
	for _, c := range whole {
		d := int64(c - '0')
		if w > (math.MaxInt64-d)/10 {
			return 0, ErrOverflow
		}
		w = w*10 + d
	}
	if w > math.MaxInt64/Scale {
		return 0, ErrOverflow
	}
	var f int64
	for i := 0; i < 6; i++ {
		f *= 10
		if i < len(frac) {
			f += int64(frac[i] - '0')
		}
	}
	v := w * Scale
	if v > math.MaxInt64-f {
		return 0, ErrOverflow
	}
	return v + f, nil
}

// ParsePositive is Parse that also rejects zero, as a ledger entry requires.
func ParsePositive(s string) (int64, error) {
	v, err := Parse(s)
	if err != nil {
		return 0, err
	}
	if v == 0 {
		return 0, fmt.Errorf("amount: must be greater than zero")
	}
	return v, nil
}

// Format renders micro-units as the shortest exact decimal string, e.g.
// 12500000 → "12.5", 4200 → "0.0042", -1 → "-0.000001".
func Format(m int64) string {
	neg := m < 0
	u := uint64(m)
	if neg {
		u = uint64(-(m + 1)) + 1 // safe for math.MinInt64
	}
	s := fmt.Sprintf("%d.%06d", u/Scale, u%Scale)
	s = strings.TrimRight(s, "0")
	s = strings.TrimSuffix(s, ".")
	if neg {
		s = "-" + s
	}
	return s
}

func digits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
