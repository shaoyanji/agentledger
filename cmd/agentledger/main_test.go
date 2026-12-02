package main

import "testing"

func TestParseAmount(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"0.0042", 4200},
		{"12.50", 12_500_000},
		{"12.5", 12_500_000},
		{"1", 1_000_000},
		{"0.000001", 1},
		{"-2.5", -2_500_000},
		{" 3.25 ", 3_250_000},
	}
	for _, c := range cases {
		got, err := parseAmount(c.in)
		if err != nil {
			t.Errorf("%q: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("%q: got %d, want %d", c.in, got, c.want)
		}
	}
}

func TestParseAmountRejectsBadInput(t *testing.T) {
	for _, in := range []string{"", "abc", "1.2345678", "1.2.3"} {
		if _, err := parseAmount(in); err == nil {
			t.Errorf("%q: expected an error", in)
		}
	}
}

func TestFormatMicros(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{12_500_000, "12.5"},
		{4200, "0.0042"},
		{1_000_000, "1"},
		{0, "0"},
		{-2_500_000, "-2.5"},
		{1, "0.000001"},
	}
	for _, c := range cases {
		if got := formatMicros(c.in); got != c.want {
			t.Errorf("formatMicros(%d) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Amounts must round-trip through parse and format without drift.
func TestAmountRoundTrip(t *testing.T) {
	for _, s := range []string{"12.5", "0.0042", "1", "999.999999", "0.000001"} {
		m, err := parseAmount(s)
		if err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		if got := formatMicros(m); got != s {
			t.Errorf("%q round-tripped to %q", s, got)
		}
	}
}
