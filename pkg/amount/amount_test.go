package amount

import (
	"math"
	"testing"
)

func TestParse(t *testing.T) {
	good := map[string]int64{
		"0":                    0,
		"1":                    1_000_000,
		"0.0042":               4200,
		"12.5":                 12_500_000,
		"12.500000":            12_500_000,
		"0.000001":             1,
		"007.10":               7_100_000,
		"9223372036854.775807": math.MaxInt64,
	}
	for in, want := range good {
		got, err := Parse(in)
		if err != nil || got != want {
			t.Errorf("Parse(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	bad := []string{"", ".", "1.", ".5", "-1", "+1", "1e3", "1.0000001", " 1", "1 ", "1,000", "0x10", "1.2.3", "NaN", "Infinity", "١"}
	for _, in := range bad {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) should fail", in)
		}
	}
	for _, in := range []string{"9223372036854.775808", "9223372036855", "99999999999999999999999"} {
		if _, err := Parse(in); err != ErrOverflow {
			t.Errorf("Parse(%q) = %v, want ErrOverflow", in, err)
		}
	}
}

func TestParsePositive(t *testing.T) {
	if _, err := ParsePositive("0.000000"); err == nil {
		t.Fatal("zero should be rejected")
	}
	if v, err := ParsePositive("0.000001"); err != nil || v != 1 {
		t.Fatalf("got %d %v", v, err)
	}
}

func TestFormatRoundTrip(t *testing.T) {
	for _, m := range []int64{0, 1, 4200, 12_500_000, 1_000_000, math.MaxInt64} {
		s := Format(m)
		back, err := Parse(s)
		if err != nil || back != m {
			t.Errorf("round trip %d -> %q -> %d, %v", m, s, back, err)
		}
	}
	if got := Format(-12_500_000); got != "-12.5" {
		t.Errorf("Format negative = %q", got)
	}
	if got := Format(math.MinInt64); got != "-9223372036854.775808" {
		t.Errorf("Format min = %q", got)
	}
}
