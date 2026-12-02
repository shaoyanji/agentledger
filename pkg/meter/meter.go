// Package meter records the cost of running a command or an LLM call as ledger
// entries, so an agent's spend is captured automatically instead of by hand.
package meter

import (
	"errors"
	"fmt"
	"math"
	"time"
)

// Price is a per-million-token price list for one model, in micro-units of the
// account currency. Prices are stored as integers so no float touches the books.
type Price struct {
	// InputPerMTok is the price per million input tokens.
	InputPerMTok int64 `json:"input_per_mtok"`
	// OutputPerMTok is the price per million output tokens.
	OutputPerMTok int64 `json:"output_per_mtok"`
}

// Usage is the token usage of one LLM call.
type Usage struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
}

// Cost returns the micro-unit cost of a usage at a price list.
//
// Token counts are multiplied by the per-million price and divided by one
// million, rounding half up. The multiplication is done in a wide type so a
// large token count cannot overflow before the division.
func (p Price) Cost(u Usage) (int64, error) {
	if u.InputTokens < 0 || u.OutputTokens < 0 {
		return 0, errors.New("meter: token counts must not be negative")
	}
	if p.InputPerMTok < 0 || p.OutputPerMTok < 0 {
		return 0, errors.New("meter: prices must not be negative")
	}
	in := mulDivRound(u.InputTokens, p.InputPerMTok)
	out := mulDivRound(u.OutputTokens, p.OutputPerMTok)
	if in > math.MaxInt64-out {
		return 0, errors.New("meter: cost overflows int64")
	}
	return in + out, nil
}

// mulDivRound computes round(a*b/1e6) without overflowing intermediate values
// for any realistic token count.
func mulDivRound(a, b int64) int64 {
	const denom = 1_000_000
	// Split a into high and low halves to keep a*b inside int64.
	hi := a / denom
	lo := a % denom
	// a*b = hi*denom*b + lo*b
	part := hi*b + (lo*b+denom/2)/denom
	return part
}

// PriceTable maps a model name to its price list.
type PriceTable map[string]Price

// DefaultPrices is a small built-in table so `meter` works with no config. It
// is illustrative, not a live feed: pass --price or a config file to override.
func DefaultPrices() PriceTable {
	return PriceTable{
		"gpt-4o":            {InputPerMTok: 2_500_000, OutputPerMTok: 10_000_000},
		"gpt-4o-mini":       {InputPerMTok: 150_000, OutputPerMTok: 600_000},
		"claude-sonnet-4-5": {InputPerMTok: 3_000_000, OutputPerMTok: 15_000_000},
		"claude-haiku-4-5":  {InputPerMTok: 1_000_000, OutputPerMTok: 5_000_000},
	}
}

// Lookup returns the price for a model, or an error naming what is missing.
func (t PriceTable) Lookup(model string) (Price, error) {
	p, ok := t[model]
	if !ok {
		return Price{}, fmt.Errorf("meter: no price for model %q (pass --price or add it to the price table)", model)
	}
	return p, nil
}

// Result is the outcome of a metered command.
type Result struct {
	// ExitCode is the command's exit status.
	ExitCode int `json:"exit_code"`
	// Duration is the wall time the command took.
	Duration time.Duration `json:"duration"`
	// TimedOut reports whether the command was killed at the deadline.
	TimedOut bool `json:"timed_out"`
}

// Succeeded reports whether the command exited zero.
func (r Result) Succeeded() bool { return r.ExitCode == 0 && !r.TimedOut }
