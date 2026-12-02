// Package client is a small, dependency-free client for the agentledger
// cloud ingest API. It retries network errors, 429s and 5xx responses with
// backoff, and because every entry carries an idempotency key that is fixed
// before the first attempt, a retry can never double-count.
package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/shaoyanji/agentledger/pkg/amount"
)

// Entry is one cost or revenue line. Amount is a decimal string ("0.0042");
// use Micros to build one from integer micro-units.
type Entry struct {
	Kind           string `json:"kind"`
	Amount         string `json:"amount"`
	Currency       string `json:"currency"`
	Category       string `json:"category"`
	Memo           string `json:"memo,omitempty"`
	Ref            string `json:"ref,omitempty"`
	IdempotencyKey string `json:"idempotency_key"`
}

// Cost builds a cost entry.
func Cost(amt, currency, category string) Entry {
	return Entry{Kind: "cost", Amount: amt, Currency: currency, Category: category}
}

// Revenue builds a revenue entry.
func Revenue(amt, currency, category string) Entry {
	return Entry{Kind: "revenue", Amount: amt, Currency: currency, Category: category}
}

// Micros formats integer micro-units as the API's decimal string.
func Micros(m int64) string { return amount.Format(m) }

// Recorded is an entry as stored, with its place in the chain.
type Recorded struct {
	Seq            uint64 `json:"seq"`
	Time           string `json:"time"`
	Kind           string `json:"kind"`
	Amount         string `json:"amount"`
	AmountMicros   int64  `json:"amount_micros"`
	Currency       string `json:"currency"`
	Category       string `json:"category"`
	Memo           string `json:"memo,omitempty"`
	Ref            string `json:"ref,omitempty"`
	PrevHash       string `json:"prev_hash"`
	Hash           string `json:"hash"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	Replayed       bool   `json:"replayed,omitempty"`
}

// AppendResult is the response to Append.
type AppendResult struct {
	Entries  []Recorded `json:"entries"`
	Appended int        `json:"appended"`
	Replayed int        `json:"replayed"`
}

// Totals is one currency's totals.
type Totals struct {
	Currency      string `json:"currency"`
	Revenue       string `json:"revenue"`
	Cost          string `json:"cost"`
	Net           string `json:"net"`
	RevenueMicros int64  `json:"revenue_micros"`
	CostMicros    int64  `json:"cost_micros"`
	NetMicros     int64  `json:"net_micros"`
	Entries       int    `json:"entries"`
}

// Error is a non-2xx API response.
type Error struct {
	Status  int
	Code    string `json:"error"`
	Message string `json:"message"`
	Details []struct {
		Index int    `json:"index"`
		Field string `json:"field"`
		Error string `json:"error"`
	} `json:"details"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("agentledger: %d %s: %s", e.Status, e.Code, e.Message)
}

// Client talks to one agent's ledger (the API key decides which).
type Client struct {
	BaseURL    string
	APIKey     string
	HTTP       *http.Client
	MaxRetries int
	// Backoff returns the wait before retry n (0-based) when the server did
	// not send Retry-After.
	Backoff func(n int) time.Duration
}

// New returns a client for the deployment at baseURL.
func New(baseURL, apiKey string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), APIKey: apiKey,
		HTTP: &http.Client{Timeout: 30 * time.Second}, MaxRetries: 4,
		Backoff: func(n int) time.Duration { return time.Duration(250<<n) * time.Millisecond }}
}

// NewKey returns a random idempotency key.
func NewKey() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// Append posts a batch. Entries without an idempotency key get a random one,
// assigned once, so every retry of this call is safe.
func (c *Client) Append(ctx context.Context, entries ...Entry) (*AppendResult, error) {
	batch := make([]Entry, len(entries))
	copy(batch, entries)
	for i := range batch {
		if batch[i].IdempotencyKey == "" {
			batch[i].IdempotencyKey = NewKey()
		}
	}
	body, err := json.Marshal(map[string]any{"entries": batch})
	if err != nil {
		return nil, err
	}
	var out AppendResult
	return &out, c.do(ctx, http.MethodPost, "/v1/entries", body, &out)
}

// Totals returns per-currency totals.
func (c *Client) Totals(ctx context.Context) ([]Totals, error) {
	var out struct{ Totals []Totals }
	err := c.do(ctx, http.MethodGet, "/v1/totals", nil, &out)
	return out.Totals, err
}

// Export returns the raw signed export document; verify it with pkg/export.
func (c *Client) Export(ctx context.Context) ([]byte, error) {
	var raw json.RawMessage
	err := c.do(ctx, http.MethodGet, "/v1/export", nil, &raw)
	return raw, err
}

func retryable(status int) bool { return status == http.StatusTooManyRequests || status >= 500 }

func (c *Client) do(ctx context.Context, method, path string, body []byte, out any) error {
	var last error
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
		req.Header.Set("User-Agent", "agentledger-go")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		wait := time.Duration(0)
		resp, err := c.HTTP.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			last = err
		} else {
			data, rerr := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
			resp.Body.Close()
			if rerr != nil {
				last = rerr
			} else if resp.StatusCode/100 == 2 {
				return json.Unmarshal(data, out)
			} else {
				e := &Error{Status: resp.StatusCode}
				_ = json.Unmarshal(data, e)
				if !retryable(resp.StatusCode) {
					return e
				}
				last = e
				if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s >= 0 {
					wait = time.Duration(s) * time.Second
				}
			}
		}
		if attempt >= c.MaxRetries {
			return last
		}
		if wait == 0 && c.Backoff != nil {
			wait = c.Backoff(attempt)
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), last)
		case <-time.After(wait):
		}
	}
}
