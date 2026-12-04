package ratelimit

import (
	"testing"
	"time"
)

func TestBucket(t *testing.T) {
	now := time.Unix(1000, 0)
	l := New(2, 3)
	l.now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if !l.Allow("k").OK {
			t.Fatalf("burst token %d denied", i)
		}
	}
	d := l.Allow("k")
	if d.OK || d.RetryAfter < time.Second || d.Limit != 3 {
		t.Fatalf("want denial, got %+v", d)
	}
	if !l.Allow("other").OK {
		t.Fatal("keys must be independent")
	}
	now = now.Add(500 * time.Millisecond)
	if !l.Allow("k").OK {
		t.Fatal("token should refill at 2/s")
	}
	if l.Allow("k").OK {
		t.Fatal("only one token refilled")
	}
	now = now.Add(time.Hour)
	l.Allow("x")
	if _, ok := l.buckets["other"]; ok {
		t.Fatal("idle buckets not collected")
	}
}
