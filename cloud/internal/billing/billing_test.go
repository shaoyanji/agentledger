package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/shaoyanji/agentledger/cloud/internal/config"
	"github.com/shaoyanji/agentledger/cloud/internal/dbtest"
	"github.com/shaoyanji/agentledger/cloud/internal/secure"
	"github.com/shaoyanji/agentledger/cloud/internal/store"
	"github.com/shaoyanji/agentledger/pkg/ledger"
)

func TestVerifySignature(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	body := []byte(`{"id":"evt_1"}`)
	h := Sign(body, "whsec_x", now)
	if err := VerifySignature(body, h, "whsec_x", now, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := VerifySignature(body, h+",v1=deadbeef", "whsec_x", now, 5*time.Minute); err != nil {
		t.Fatal("extra v1 signatures must be tolerated")
	}
	cases := map[string]error{
		"":    ErrNoSignature,
		"t=1": ErrNoSignature,
		h:     nil,
	}
	for hdr, want := range cases {
		if err := VerifySignature(body, hdr, "whsec_x", now, 5*time.Minute); err != want {
			t.Errorf("%q: got %v want %v", hdr, err, want)
		}
	}
	if err := VerifySignature([]byte(`{"id":"evt_2"}`), h, "whsec_x", now, 5*time.Minute); err != ErrBadSignature {
		t.Fatal("tampered body accepted")
	}
	if err := VerifySignature(body, h, "whsec_other", now, 5*time.Minute); err != ErrBadSignature {
		t.Fatal("wrong secret accepted")
	}
	if err := VerifySignature(body, h, "whsec_x", now.Add(6*time.Minute), 5*time.Minute); err != ErrStale {
		t.Fatal("replayed old webhook accepted")
	}
}

func TestStripeClientRequests(t *testing.T) {
	var got []url.Values
	var paths, idem []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, _, _ := r.BasicAuth(); u != "sk_test_1" {
			w.WriteHeader(401)
			return
		}
		b, _ := io.ReadAll(r.Body)
		v, _ := url.ParseQuery(string(b))
		got, paths, idem = append(got, v), append(paths, r.URL.Path), append(idem, r.Header.Get("Idempotency-Key"))
		if r.URL.Path == "/v1/billing/meter_events" && v.Get("payload[value]") == "0" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"message":"bad value"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"cus_123","url":"https://stripe.test/x"}`))
	}))
	defer srv.Close()
	c := NewStripe("sk_test_1", srv.URL)
	ctx := context.Background()
	if id, err := c.CreateCustomer(ctx, "a@x.com", "org-1"); err != nil || id != "cus_123" {
		t.Fatal(id, err)
	}
	if u, err := c.CheckoutURL(ctx, CheckoutParams{CustomerID: "cus_123", OrgID: "org-1", PriceID: "price_b", MeteredPriceID: "price_m", SuccessURL: "s", CancelURL: "c"}); err != nil || u == "" {
		t.Fatal(u, err)
	}
	if err := c.ReportUsage(ctx, "agentledger_entries", "cus_123", 42, "agentledger-org-1-9", time.Unix(5, 0)); err != nil {
		t.Fatal(err)
	}
	if err := c.ReportUsage(ctx, "e", "cus_123", 0, "x", time.Now()); err == nil {
		t.Fatal("stripe error not surfaced")
	}
	if got[1].Get("line_items[0][price]") != "price_b" || got[1].Get("line_items[1][price]") != "price_m" || got[1].Get("mode") != "subscription" {
		t.Fatalf("checkout form %v", got[1])
	}
	if got[2].Get("payload[value]") != "42" || got[2].Get("identifier") != "agentledger-org-1-9" || idem[2] != "agentledger-org-1-9" {
		t.Fatalf("meter form %v", got[2])
	}
	if idem[0] != "customer-org-1" || paths[0] != "/v1/customers" {
		t.Fatal("customer creation must be idempotent per org")
	}
}

func TestApplyEventAndReportUsage(t *testing.T) {
	ctx := context.Background()
	s := store.New(dbtest.Pool(t))
	plans, err := config.ParsePlans([]byte(`{"default_plan":"free","stripe_meter_event_name":"agentledger_entries",
		"plans":[{"id":"free","name":"Free","max_agents":1,"entries_per_month":10},{"id":"pro","name":"Pro","stripe_price_id":"price_pro","stripe_metered_price_id":"price_m"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	_, o, _ := s.Signup(ctx, "a@example.com", "h", "A", "free")
	ag, _ := s.CreateAgent(ctx, o.ID, store.NewAgent{ID: secure.UUID(), Name: "bot", PublicKey: fmt.Sprintf("%064x", 1), SealedKey: []byte{1}}, 0)
	appendN := func(prefix string, n int) {
		var in []store.NewEntry
		for i := 0; i < n; i++ {
			in = append(in, store.NewEntry{Kind: ledger.KindCost, Amount: 1, Currency: "USD", Category: "x", IdempotencyKey: fmt.Sprint(prefix, i)})
		}
		if _, err := s.AppendEntries(ctx, o.ID, ag.ID, "", in, 0); err != nil {
			t.Fatal(err)
		}
	}
	appendN("free-", 3) // before subscribing: never billed
	_ = s.SetStripeCustomer(ctx, o.ID, "cus_1")

	start := s.Now().Add(time.Second)
	ev := func(typ, status string, created time.Time) Event {
		obj, _ := json.Marshal(map[string]any{"id": "sub_1", "customer": "cus_1", "status": status, "start_date": start.Unix(),
			"items": map[string]any{"data": []any{map[string]any{"price": map[string]any{"id": "price_pro"}, "current_period_end": start.Add(720 * time.Hour).Unix()}}}})
		e := Event{ID: "evt_" + typ, Type: typ, Created: created.Unix()}
		e.Data.Object = obj
		return e
	}
	if err := ApplyEvent(ctx, s, nil, plans, ev("customer.subscription.created", "active", start)); err != nil {
		t.Fatal(err)
	}
	if org, _ := s.Org(ctx, o.ID); org.Plan != "pro" {
		t.Fatalf("plan %q", org.Plan)
	}
	if sub, _ := s.SubscriptionFor(ctx, o.ID); sub.CurrentPeriodEnd == nil {
		t.Fatal("period end not stored")
	}
	s.Now = func() time.Time { return start.Add(2 * time.Second) }
	appendN("pro-", 5)

	fake := &Fake{}
	n, err := ReportUsage(ctx, s, fake, plans.StripeMeterEventName)
	if err != nil || n != 1 || len(fake.Reports) != 1 || fake.Reports[0].Quantity != 5 {
		t.Fatalf("report: %d %v %+v", n, err, fake.Reports)
	}
	if n, _ := ReportUsage(ctx, s, fake, plans.StripeMeterEventName); n != 0 {
		t.Fatal("usage reported twice")
	}

	other := Event{ID: "evt_x", Type: "customer.subscription.updated", Created: start.Unix()}
	other.Data.Object = []byte(`{"id":"sub_9","customer":"cus_unknown","status":"active"}`)
	if err := ApplyEvent(ctx, s, nil, plans, other); err != nil {
		t.Fatal("foreign customer should be ignored")
	}
	if err := ApplyEvent(ctx, s, nil, plans, Event{Type: "invoice.paid"}); err != nil {
		t.Fatal(err)
	}
	if err := ApplyEvent(ctx, s, nil, plans, ev("customer.subscription.deleted", "active", start.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	if org, _ := s.Org(ctx, o.ID); org.Plan != "free" {
		t.Fatal("deleted subscription should return the org to the default plan")
	}
}

func TestApplyEventUsesCurrentSubscriptionState(t *testing.T) {
	ctx := context.Background()
	s := store.New(dbtest.Pool(t))
	plans, err := config.ParsePlans([]byte(`{"default_plan":"free","plans":[{"id":"free","name":"Free"},{"id":"pro","name":"Pro","stripe_price_id":"price_pro"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	_, o, _ := s.Signup(ctx, "a@example.com", "h", "A", "free")
	_ = s.SetStripeCustomer(ctx, o.ID, "cus_1")
	obj := func(status string) json.RawMessage {
		return json.RawMessage(`{"id":"sub_1","customer":"cus_1","status":"` + status + `","items":{"data":[{"price":{"id":"price_pro"}}]}}`)
	}
	fake := &Fake{Subs: map[string]json.RawMessage{"sub_1": obj("canceled")}}
	t0 := time.Now()
	// Two same-second events delivered newest-first: the stale "active"
	// snapshot must not win over the cancellation.
	for i, status := range []string{"canceled", "active"} {
		s.Now = func() time.Time { return t0.Add(time.Duration(i) * time.Millisecond) }
		e := Event{ID: fmt.Sprint("evt_", i), Type: "customer.subscription.updated", Created: t0.Unix()}
		e.Data.Object = obj(status)
		if err := ApplyEvent(ctx, s, fake, plans, e); err != nil {
			t.Fatal(err)
		}
	}
	if org, _ := s.Org(ctx, o.ID); org.Plan != "free" {
		t.Fatalf("stale snapshot won: plan %q", org.Plan)
	}
	bad := Event{ID: "evt_bad", Type: "customer.subscription.updated"}
	bad.Data.Object = []byte(`{"id":"sub_1","customer":"cus_other","status":"active"}`)
	if err := ApplyEvent(ctx, s, fake, plans, bad); err == nil {
		t.Fatal("event/customer mismatch must be rejected")
	}
}

func TestReportUsageDrainsBacklogWithOrgScopedIDs(t *testing.T) {
	ctx := context.Background()
	s := store.New(dbtest.Pool(t))
	_, o, _ := s.Signup(ctx, "a@example.com", "h", "A", "free")
	_ = s.SetStripeCustomer(ctx, o.ID, "cus_1")
	_ = s.ApplySubscription(ctx, store.Subscription{OrgID: o.ID, StripeSubscriptionID: "sub_1", StripeCustomerID: "cus_1", Plan: "pro", Status: "active", EventAt: time.Now()}, "free")
	ag, _ := s.CreateAgent(ctx, o.ID, store.NewAgent{ID: secure.UUID(), Name: "bot", PublicKey: fmt.Sprintf("%064x", 1), SealedKey: []byte{1}}, 0)
	if _, err := s.AppendEntries(ctx, o.ID, ag.ID, "", []store.NewEntry{{Kind: ledger.KindCost, Amount: 1, Currency: "USD", Category: "x", IdempotencyKey: "1"}}, 0); err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= 5; i++ {
		_, _ = s.AppendEntries(ctx, o.ID, ag.ID, "", []store.NewEntry{{Kind: ledger.KindCost, Amount: 1, Currency: "USD", Category: "x", IdempotencyKey: fmt.Sprint(i)}}, 0)
	}
	defer func(n int) { usagePage = n }(usagePage)
	usagePage = 2
	fake := &Fake{}
	if n, err := ReportUsage(ctx, s, fake, "ev"); err != nil || n != 5 || len(fake.Reports) != 5 || !strings.HasPrefix(fake.Reports[0].Identifier, "agentledger-usage-"+o.ID+"-") {
		t.Fatalf("%v %+v", err, fake.Reports)
	}
}
