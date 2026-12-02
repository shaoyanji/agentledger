package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestAppendRetriesWithSameIdempotencyKeys(t *testing.T) {
	var calls atomic.Int32
	var keys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer alg_live_x" || r.URL.Path != "/v1/entries" {
			t.Errorf("bad request %s %s", r.URL.Path, r.Header.Get("Authorization"))
		}
		var b struct{ Entries []Entry }
		_ = json.NewDecoder(r.Body).Decode(&b)
		keys = append(keys, b.Entries[0].IdempotencyKey)
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(503)
		case 2:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
		default:
			w.WriteHeader(201)
			_, _ = w.Write([]byte(`{"entries":[{"seq":0,"amount":"0.0042","amount_micros":4200}],"appended":1}`))
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "alg_live_x")
	c.Backoff = func(int) time.Duration { return time.Millisecond }
	res, err := c.Append(context.Background(), Cost("0.0042", "USD", "llm.tokens"))
	if err != nil || res.Appended != 1 || res.Entries[0].AmountMicros != 4200 {
		t.Fatal(res, err)
	}
	if len(keys) != 3 || keys[0] == "" || keys[0] != keys[1] || keys[1] != keys[2] {
		t.Fatalf("idempotency key changed across retries: %v", keys)
	}
}

func TestNoRetryOn4xx(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(422)
		_, _ = w.Write([]byte(`{"error":"invalid","message":"bad","details":[{"index":0,"field":"amount","error":"x"}]}`))
	}))
	defer srv.Close()
	_, err := New(srv.URL, "k").Append(context.Background(), Entry{Kind: "cost", Amount: "1", IdempotencyKey: "fixed"})
	var e *Error
	if !errors.As(err, &e) || e.Status != 422 || e.Details[0].Field != "amount" || calls.Load() != 1 {
		t.Fatalf("%v calls=%d", err, calls.Load())
	}
}

func TestGivesUpAfterMaxRetries(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(500) }))
	defer srv.Close()
	c := New(srv.URL, "k")
	c.MaxRetries, c.Backoff = 2, func(int) time.Duration { return 0 }
	if _, err := c.Totals(context.Background()); err == nil || calls.Load() != 3 {
		t.Fatalf("%v %d", err, calls.Load())
	}
}

func TestMicros(t *testing.T) {
	if Micros(4200) != "0.0042" || Micros(1_000_000) != "1" {
		t.Fatal(Micros(4200))
	}
}
