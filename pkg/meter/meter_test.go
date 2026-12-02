package meter

import (
	"context"
	"testing"
	"time"
)

func TestPriceCost(t *testing.T) {
	p := Price{InputPerMTok: 3_000_000, OutputPerMTok: 15_000_000} // $3 / $15 per Mtok
	cases := []struct {
		name string
		u    Usage
		want int64
	}{
		{"one million in", Usage{InputTokens: 1_000_000}, 3_000_000},
		{"one million out", Usage{OutputTokens: 1_000_000}, 15_000_000},
		{"mixed", Usage{InputTokens: 1_000, OutputTokens: 500}, 3_000 + 7_500},
		{"zero", Usage{}, 0},
	}
	for _, c := range cases {
		got, err := p.Cost(c.u)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got != c.want {
			t.Errorf("%s: cost = %d, want %d", c.name, got, c.want)
		}
	}
}

func TestPriceCostRejectsNegative(t *testing.T) {
	p := Price{InputPerMTok: 1}
	if _, err := p.Cost(Usage{InputTokens: -1}); err == nil {
		t.Error("expected an error for negative tokens")
	}
	if _, err := (Price{InputPerMTok: -1}).Cost(Usage{InputTokens: 1}); err == nil {
		t.Error("expected an error for a negative price")
	}
}

// A huge token count must not overflow or wrap to a negative cost.
func TestPriceCostLargeUsage(t *testing.T) {
	p := Price{InputPerMTok: 3_000_000}
	got, err := p.Cost(Usage{InputTokens: 1_000_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if got != 3_000_000_000 {
		t.Errorf("cost = %d, want 3000000000", got)
	}
}

func TestPriceTableLookup(t *testing.T) {
	tab := DefaultPrices()
	if _, err := tab.Lookup("gpt-4o"); err != nil {
		t.Fatalf("expected gpt-4o to be priced: %v", err)
	}
	if _, err := tab.Lookup("nope"); err == nil {
		t.Fatal("expected an error for an unknown model")
	}
}

func TestRunCapturesExitCode(t *testing.T) {
	res, err := Run(context.Background(), []string{"sh", "-c", "exit 3"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 3 {
		t.Errorf("exit code = %d, want 3", res.ExitCode)
	}
	if res.Succeeded() {
		t.Error("expected Succeeded to be false")
	}
	if res.Duration <= 0 {
		t.Error("expected a positive duration")
	}
}

func TestRunSucceeds(t *testing.T) {
	res, err := Run(context.Background(), []string{"sh", "-c", "true"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Succeeded() {
		t.Errorf("expected success, got %+v", res)
	}
}

func TestRunTimesOut(t *testing.T) {
	res, err := Run(context.Background(), []string{"sh", "-c", "exec sleep 5"}, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut {
		t.Error("expected TimedOut")
	}
	if res.ExitCode != 124 {
		t.Errorf("exit code = %d, want 124", res.ExitCode)
	}
}

func TestRunMissingCommand(t *testing.T) {
	if _, err := Run(context.Background(), []string{"definitely-not-a-real-binary-xyz"}, 0); err == nil {
		t.Error("expected an error for a missing binary")
	}
	if _, err := Run(context.Background(), nil, 0); err == nil {
		t.Error("expected an error for an empty argv")
	}
}
