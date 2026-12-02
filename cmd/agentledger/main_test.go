package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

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

// buildCLI compiles the command once per test and returns its path.
func buildCLI(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "agentledger")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	return bin
}

// TestMeterValidatesCostBeforeRunningTheChild is the regression test for the
// review finding: a malformed --cost used to be parsed only after the wrapped
// command had already run, so a command that really spent money was left
// unmetered. The child must not run at all when --cost is invalid.
func TestMeterValidatesCostBeforeRunningTheChild(t *testing.T) {
	bin := buildCLI(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "child-ran")

	cmd := exec.Command(bin, "meter", "--cost", "not-a-number", "--category", "tool.call", "--", "touch", marker)
	cmd.Env = append(os.Environ(), "AGENTLEDGER_HOME="+dir)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected a non-zero exit for a malformed --cost, got success:\n%s", out)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("the wrapped command ran before --cost was validated")
	}
}

func TestMeterRejectsNonPositiveCostBeforeRunningTheChild(t *testing.T) {
	bin := buildCLI(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "child-ran")

	cmd := exec.Command(bin, "meter", "--cost", "0", "--category", "tool.call", "--", "touch", marker)
	cmd.Env = append(os.Environ(), "AGENTLEDGER_HOME="+dir)
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("expected a non-zero exit for --cost 0, got success:\n%s", out)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("the wrapped command ran before --cost was validated")
	}
}

// TestAnchorReceiptDoesNotClaimTheSettlementChain guards the second P2: with a
// Hedera-configured agent, the receipt used to say chain=hedera even though the
// root was only written to a local journal.
func TestAnchorReceiptDoesNotClaimTheSettlementChain(t *testing.T) {
	bin := buildCLI(t)
	dir := t.TempDir()
	env := append(os.Environ(), "AGENTLEDGER_HOME="+dir)

	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	run("init", "--agent", "a", "--chain", "hedera:testnet:0.0.1234")
	run("revenue", "--amount", "5", "--category", "payment.in")
	run("anchor")

	b, err := os.ReadFile(filepath.Join(dir, "anchor.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	if got := rec["chain"]; got != "local" {
		t.Errorf("receipt chain = %v, want local (the publisher), not the settlement chain", got)
	}
	if got := rec["settlement_chain"]; got != "hedera" {
		t.Errorf("settlement_chain = %v, want hedera", got)
	}
}
