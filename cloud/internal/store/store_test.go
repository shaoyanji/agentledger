package store_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/shaoyanji/agentledger/cloud/internal/dbtest"
	"github.com/shaoyanji/agentledger/cloud/internal/store"
	"github.com/shaoyanji/agentledger/pkg/anchor"
	"github.com/shaoyanji/agentledger/pkg/ledger"
)

var ctx = context.Background()

func uuid() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

type tenant struct {
	user  store.User
	org   store.Org
	agent store.Agent
}

func newTenant(t *testing.T, s *store.Store, email string) tenant {
	t.Helper()
	u, o, err := s.Signup(ctx, email, "$argon2id$fake", "Org "+email, "free")
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateAgent(ctx, o.ID, store.NewAgent{ID: uuid(), Name: "bot", PublicKey: fmt.Sprintf("%064x", 1), SealedKey: []byte{1}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return tenant{u, o, a}
}

func entry(key string, amt int64) store.NewEntry {
	return store.NewEntry{Kind: ledger.KindCost, Amount: amt, Currency: "USD", Category: "llm.tokens", IdempotencyKey: key}
}

func TestSignupAndMemberships(t *testing.T) {
	s := store.New(dbtest.Pool(t))
	a := newTenant(t, s, "A@Example.com")
	if a.user.Email != "a@example.com" {
		t.Fatalf("email not normalised: %q", a.user.Email)
	}
	if _, _, err := s.Signup(ctx, "a@EXAMPLE.com ", "h", "x", "free"); !errors.Is(err, store.ErrEmailTaken) {
		t.Fatalf("duplicate signup: %v", err)
	}
	b := newTenant(t, s, "b@example.com")
	if err := s.AddMember(ctx, a.org.ID, "b@example.com", store.RoleMember); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMember(ctx, a.org.ID, "b@example.com", store.RoleMember); !errors.Is(err, store.ErrAlreadyMember) {
		t.Fatalf("re-add: %v", err)
	}
	if err := s.AddMember(ctx, a.org.ID, "nobody@example.com", store.RoleMember); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
	ms, _ := s.Memberships(ctx, b.user.ID)
	if len(ms) != 2 {
		t.Fatalf("b should be in 2 orgs, got %d", len(ms))
	}
	m, err := s.Membership(ctx, a.org.ID, b.user.ID)
	if err != nil || m.Role != store.RoleMember {
		t.Fatalf("membership %+v %v", m, err)
	}
	if err := s.RemoveMember(ctx, a.org.ID, a.user.ID); !errors.Is(err, store.ErrLastOwner) {
		t.Fatalf("removing last owner: %v", err)
	}
	if err := s.RemoveMember(ctx, a.org.ID, b.user.ID); err != nil {
		t.Fatal(err)
	}
}

func TestSessions(t *testing.T) {
	s := store.New(dbtest.Pool(t))
	a := newTenant(t, s, "a@example.com")
	h := make([]byte, 32)
	h[0] = 7
	if err := s.CreateSession(ctx, h, a.user.ID, "csrf", time.Hour); err != nil {
		t.Fatal(err)
	}
	ss, err := s.SessionByHash(ctx, h)
	if err != nil || ss.UserID != a.user.ID || ss.CSRFToken != "csrf" {
		t.Fatalf("%+v %v", ss, err)
	}
	s.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if _, err := s.SessionByHash(ctx, h); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("expired session still valid")
	}
	_ = s.PurgeExpiredSessions(ctx)
	s.Now = time.Now
	if _, err := s.SessionByHash(ctx, h); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("purged session still valid")
	}
}

func TestAppendChainsWithLedgerAndVerifies(t *testing.T) {
	s := store.New(dbtest.Pool(t))
	a := newTenant(t, s, "a@example.com")
	for b := 0; b < 3; b++ {
		var in []store.NewEntry
		for i := 0; i < 4; i++ {
			in = append(in, entry(fmt.Sprintf("k-%d-%d", b, i), int64(1+i)))
		}
		res, err := s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", in, 0)
		if err != nil {
			t.Fatal(err)
		}
		if res[0].Entry.Seq != uint64(b*4) {
			t.Fatalf("seq %d", res[0].Entry.Seq)
		}
	}
	all, err := s.AllEntries(ctx, a.org.ID, a.agent.ID)
	if err != nil || len(all) != 12 {
		t.Fatalf("%d %v", len(all), err)
	}
	if p := ledger.VerifyEntries(all); len(p) != 0 {
		t.Fatalf("chain read back from Postgres does not verify: %v", p)
	}
	ag, _ := s.Agent(ctx, a.org.ID, a.agent.ID)
	if ag.Entries() != 12 || ag.HeadHash != all[11].Hash {
		t.Fatal("agent head not updated")
	}
	if n, _ := s.UsageThisMonth(ctx, a.org.ID, store.MetricEntries); n != 12 {
		t.Fatalf("usage %d", n)
	}
	page, _ := s.ListEntries(ctx, a.org.ID, a.agent.ID, store.EntryFilter{Limit: 5, Offset: 10})
	if len(page) != 2 || page[0].Seq != 10 {
		t.Fatalf("paging: %+v", page)
	}
	desc, _ := s.ListEntries(ctx, a.org.ID, a.agent.ID, store.EntryFilter{Limit: 1, Desc: true})
	if desc[0].Seq != 11 {
		t.Fatal("desc order")
	}
}

func TestIdempotency(t *testing.T) {
	s := store.New(dbtest.Pool(t))
	a := newTenant(t, s, "a@example.com")
	first, err := s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("x", 5)}, 0)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("x", 5), entry("y", 6)}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !again[0].Replayed || again[0].Entry.Hash != first[0].Entry.Hash || again[1].Replayed || again[1].Entry.Seq != 1 {
		t.Fatalf("replay wrong: %+v", again)
	}
	if _, err := s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("z", 1), entry("x", 99)}, 0); !errors.Is(err, store.ErrIdempotencyReuse) {
		t.Fatalf("changed content with same key: %v", err)
	}
	if _, err := s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("d", 1), entry("d", 1)}, 0); !errors.Is(err, store.ErrIdempotencyReuse) {
		t.Fatalf("duplicate in batch: %v", err)
	}
	all, _ := s.AllEntries(ctx, a.org.ID, a.agent.ID)
	if len(all) != 2 {
		t.Fatalf("failed batches must append nothing, have %d", len(all))
	}
	if n, _ := s.UsageThisMonth(ctx, a.org.ID, store.MetricEntries); n != 2 {
		t.Fatalf("replays must not be metered: usage %d", n)
	}
}

func TestConcurrentAppendsKeepOneChain(t *testing.T) {
	s := store.New(dbtest.Pool(t))
	a := newTenant(t, s, "a@example.com")
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for w := 0; w < 20; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			_, err := s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry(fmt.Sprint("w", w, "a"), 1), entry(fmt.Sprint("w", w, "b"), 2)}, 0)
			errs <- err
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	all, _ := s.AllEntries(ctx, a.org.ID, a.agent.ID)
	if len(all) != 40 || len(ledger.VerifyEntries(all)) != 0 {
		t.Fatalf("concurrent appends broke the chain: %d entries", len(all))
	}
}

func TestMonthlyCap(t *testing.T) {
	s := store.New(dbtest.Pool(t))
	a := newTenant(t, s, "a@example.com")
	if _, err := s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("1", 1), entry("2", 1)}, 3); err != nil {
		t.Fatal(err)
	}
	_, err := s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("3", 1), entry("4", 1)}, 3)
	var qe *store.QuotaError
	if !errors.As(err, &qe) || qe.Limit != 3 || qe.Used != 2 {
		t.Fatalf("want quota error, got %v", err)
	}
	if _, err := s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("1", 1), entry("3", 1)}, 3); err != nil {
		t.Fatalf("replay + one new fits the cap: %v", err)
	}
	if _, err := s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("1", 1)}, 3); err != nil {
		t.Fatalf("pure replay at the cap must succeed: %v", err)
	}
}

func TestTenantIsolation(t *testing.T) {
	s := store.New(dbtest.Pool(t))
	a := newTenant(t, s, "a@example.com")
	b := newTenant(t, s, "b@example.com")
	if _, err := s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("k", 1)}, 0); err != nil {
		t.Fatal(err)
	}
	// Org B naming org A's agent sees nothing and can write nothing.
	if _, err := s.Agent(ctx, b.org.ID, a.agent.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("cross-tenant Agent")
	}
	if _, err := s.AppendEntries(ctx, b.org.ID, a.agent.ID, "", []store.NewEntry{entry("evil", 1)}, 0); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-tenant append: %v", err)
	}
	if es, _ := s.AllEntries(ctx, b.org.ID, a.agent.ID); len(es) != 0 {
		t.Fatal("cross-tenant read")
	}
	if es, _ := s.ListEntries(ctx, b.org.ID, a.agent.ID, store.EntryFilter{}); len(es) != 0 {
		t.Fatal("cross-tenant list")
	}
	if _, err := s.CreateAPIKey(ctx, b.org.ID, a.agent.ID, "x", "alg_live_xxxx", make([]byte, 32), ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-tenant key: %v", err)
	}
	k, err := s.CreateAPIKey(ctx, a.org.ID, a.agent.ID, "x", "alg_live_xxxx", make([]byte, 32), a.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeAPIKey(ctx, b.org.ID, k.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("cross-tenant revoke")
	}
	if ks, _ := s.APIKeys(ctx, b.org.ID); len(ks) != 0 {
		t.Fatal("cross-tenant key list")
	}
	if err := s.SetPublicToken(ctx, b.org.ID, a.agent.ID, "tok"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("cross-tenant share")
	}
	if _, err := s.Membership(ctx, a.org.ID, b.user.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("b is not a member of a")
	}
	if _, err := s.InsertAnchor(ctx, b.org.ID, a.agent.ID, anchor.Receipt{Root: fmt.Sprintf("%064x", 1), Entries: 1, Chain: "local"}); err == nil {
		t.Fatal("DB must reject an anchor pointing at another tenant's agent")
	}
	if _, err := s.Pool().Exec(ctx, `INSERT INTO ledger_entries (org_id, agent_id, seq, time, kind, amount_micros, currency,
		category, prev_hash, hash, idempotency_key, request_fingerprint) VALUES ($1,$2,99,now(),'cost',1,'USD','x','p',$3,'k',''::bytea)`,
		b.org.ID, a.agent.ID, fmt.Sprintf("%064x", 2)); err == nil {
		t.Fatal("composite FK must reject cross-tenant ledger rows")
	}
}

func TestLedgerIsAppendOnlyInDB(t *testing.T) {
	s := store.New(dbtest.Pool(t))
	a := newTenant(t, s, "a@example.com")
	if _, err := s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("k", 1)}, 0); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`UPDATE ledger_entries SET amount_micros = 2`, `DELETE FROM ledger_entries`, `TRUNCATE ledger_entries`} {
		if _, err := s.Pool().Exec(ctx, q); err == nil {
			t.Errorf("%s succeeded", q)
		}
	}
	if _, err := s.InsertAnchor(ctx, a.org.ID, a.agent.ID, anchor.Receipt{Root: fmt.Sprintf("%064x", 1), Entries: 1, Chain: "local", AnchoredAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool().Exec(ctx, `UPDATE anchors SET root = 'x'`); err == nil {
		t.Error("anchors update succeeded")
	}
}

func TestAPIKeyAuthAndRevocation(t *testing.T) {
	s := store.New(dbtest.Pool(t))
	a := newTenant(t, s, "a@example.com")
	h := make([]byte, 32)
	h[1] = 9
	k, err := s.CreateAPIKey(ctx, a.org.ID, a.agent.ID, "ci", "alg_live_abcd", h, a.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	ka, err := s.AuthenticateAPIKey(ctx, h)
	if err != nil || ka.OrgID != a.org.ID || ka.AgentID != a.agent.ID || ka.KeyID != k.ID {
		t.Fatalf("%+v %v", ka, err)
	}
	if err := s.RevokeAPIKey(ctx, a.org.ID, k.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AuthenticateAPIKey(ctx, h); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("revoked key still authenticates")
	}
	ks, _ := s.APIKeys(ctx, a.org.ID)
	if len(ks) != 1 || ks[0].RevokedAt == nil || ks[0].LastUsedAt == nil || ks[0].AgentName != "bot" {
		t.Fatalf("%+v", ks)
	}
}

func TestAgentLimitAndNames(t *testing.T) {
	s := store.New(dbtest.Pool(t))
	a := newTenant(t, s, "a@example.com")
	if _, err := s.CreateAgent(ctx, a.org.ID, store.NewAgent{ID: uuid(), Name: "bot", PublicKey: fmt.Sprintf("%064x", 1), SealedKey: []byte{1}}, 0); !errors.Is(err, store.ErrNameTaken) {
		t.Fatalf("dup name: %v", err)
	}
	if _, err := s.CreateAgent(ctx, a.org.ID, store.NewAgent{ID: uuid(), Name: "two", PublicKey: fmt.Sprintf("%064x", 1), SealedKey: []byte{1}}, 1); !errors.Is(err, store.ErrAgentLimit) {
		t.Fatalf("limit: %v", err)
	}
}

func TestPublicTokenAndAnchors(t *testing.T) {
	s := store.New(dbtest.Pool(t))
	a := newTenant(t, s, "a@example.com")
	if _, err := s.AgentByPublicToken(ctx, ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("empty token")
	}
	if err := s.SetPublicToken(ctx, a.org.ID, a.agent.ID, "tok123"); err != nil {
		t.Fatal(err)
	}
	if ag, err := s.AgentByPublicToken(ctx, "tok123"); err != nil || ag.ID != a.agent.ID {
		t.Fatal("token lookup")
	}
	_ = s.SetPublicToken(ctx, a.org.ID, a.agent.ID, "")
	if _, err := s.AgentByPublicToken(ctx, "tok123"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("disabled token still resolves")
	}

	if c, _ := s.AgentsNeedingAnchor(ctx, 10); len(c) != 0 {
		t.Fatal("empty agents need no anchor")
	}
	_, _ = s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("1", 1), entry("2", 2)}, 0)
	c, _ := s.AgentsNeedingAnchor(ctx, 10)
	if len(c) != 1 || c[0].Entries != 2 {
		t.Fatalf("%+v", c)
	}
	an, err := s.InsertAnchor(ctx, a.org.ID, a.agent.ID, anchor.Receipt{Version: "0.1.0", Root: fmt.Sprintf("%064x", 3), Entries: 2, Chain: "hedera", TxID: "0.0.1@1.2", AnchoredAt: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := s.AgentsNeedingAnchor(ctx, 10); len(c) != 0 {
		t.Fatal("anchored agent still pending")
	}
	got, err := s.Anchor(ctx, a.org.ID, a.agent.ID, an.ID)
	if err != nil || got.Receipt.TxID != "0.0.1@1.2" || got.Receipt.Entries != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	if list, _ := s.Anchors(ctx, a.org.ID, a.agent.ID, 0); len(list) != 1 {
		t.Fatal("anchor list")
	}
}

func TestSubscriptionsAndUsageReporting(t *testing.T) {
	s := store.New(dbtest.Pool(t))
	a := newTenant(t, s, "a@example.com")
	_, _ = s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("1", 1), entry("2", 2)}, 0)
	if p, _ := s.PendingUsage(ctx, store.MetricEntries, 0, 0); len(p) != 0 {
		t.Fatal("no customer, nothing to report")
	}
	_ = s.SetStripeCustomer(ctx, a.org.ID, "cus_1")
	t0 := time.Now().UTC().Truncate(time.Second)
	sub := store.Subscription{OrgID: a.org.ID, StripeSubscriptionID: "sub_1", StripeCustomerID: "cus_1", Plan: "pro", Status: "active", EventAt: t0}
	if err := s.ApplySubscription(ctx, sub, "free"); err != nil {
		t.Fatal(err)
	}
	if o, _ := s.Org(ctx, a.org.ID); o.Plan != "pro" {
		t.Fatalf("plan %q", o.Plan)
	}
	stale := sub
	stale.Status, stale.EventAt = "canceled", t0.Add(-time.Minute)
	_ = s.ApplySubscription(ctx, stale, "free")
	if o, _ := s.Org(ctx, a.org.ID); o.Plan != "pro" {
		t.Fatal("an older event overwrote a newer one")
	}
	if p, _ := s.PendingUsage(ctx, store.MetricEntries, 0, 0); len(p) != 0 {
		t.Fatalf("free-tier usage from before the subscription must never be billed: %+v", p)
	}
	_, _ = s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("3", 1)}, 0)
	_, _ = s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("4", 1), entry("5", 1)}, 0)
	p, _ := s.PendingUsage(ctx, store.MetricEntries, 0, 0)
	if len(p) != 2 || p[0].Quantity != 1 || p[1].Quantity != 2 || p[0].StripeCustomerID != "cus_1" || p[0].OccurredAt.IsZero() {
		t.Fatalf("%+v", p)
	}
	if err := s.MarkUsageReported(ctx, p[0].ID, "r1"); err != nil {
		t.Fatal(err)
	}
	// A cancellation before the reporter runs must not drop paid usage.
	gone := sub
	gone.Status, gone.EventAt = "canceled", t0.Add(30*time.Second)
	_ = s.ApplySubscription(ctx, gone, "free")
	if p, _ := s.PendingUsage(ctx, store.MetricEntries, 0, 0); len(p) != 1 || p[0].Quantity != 2 {
		t.Fatalf("paid usage lost on cancellation: %+v", p)
	}
	_ = s.MarkUsageReported(ctx, p[1].ID, "r2")
	if p, _ := s.PendingUsage(ctx, store.MetricEntries, 0, 0); len(p) != 0 {
		t.Fatal("reported usage still pending")
	}
	if n, _ := s.UsageThisMonth(ctx, a.org.ID, store.MetricEntries); n != 5 {
		t.Fatal("reporting must not change usage")
	}
	cancel := sub
	cancel.Status, cancel.EventAt = "canceled", t0.Add(time.Minute)
	_ = s.ApplySubscription(ctx, cancel, "free")
	if o, _ := s.Org(ctx, a.org.ID); o.Plan != "free" {
		t.Fatal("cancel should drop to free")
	}
	if org, err := s.OrgByStripeCustomer(ctx, "cus_1"); err != nil || org.ID != a.org.ID {
		t.Fatal("customer lookup")
	}
	first, _ := s.RecordWebhookEvent(ctx, "evt_1", "x")
	second, _ := s.RecordWebhookEvent(ctx, "evt_1", "x")
	if !first || second {
		t.Fatal("webhook dedupe")
	}
}

func TestAppendRejectsTotalsOverflow(t *testing.T) {
	s := store.New(dbtest.Pool(t))
	a := newTenant(t, s, "a@example.com")
	big := int64(math.MaxInt64/2 + 1)
	if _, err := s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("1", big)}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("2", big)}, 0); !errors.Is(err, store.ErrTotalsOverflow) {
		t.Fatalf("want overflow, got %v", err)
	}
	rev := entry("3", big)
	rev.Kind = ledger.KindRevenue
	if _, err := s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{rev}, 0); err != nil {
		t.Fatal("revenue total is separate from cost:", err)
	}
	if all, _ := s.AllEntries(ctx, a.org.ID, a.agent.ID); len(all) != 2 || len(ledger.VerifyEntries(all)) != 0 {
		t.Fatal("rejected batch must not be stored")
	}
}

func TestLateEventForReplacedSubscriptionIsIgnored(t *testing.T) {
	s := store.New(dbtest.Pool(t))
	a := newTenant(t, s, "a@example.com")
	t0 := time.Now()
	apply := func(id, status string, at time.Time) {
		if err := s.ApplySubscription(ctx, store.Subscription{OrgID: a.org.ID, StripeSubscriptionID: id, StripeCustomerID: "cus_1", Plan: "pro", Status: status, EventAt: at}, "free"); err != nil {
			t.Fatal(err)
		}
	}
	apply("sub_1", "canceled", t0)
	apply("sub_2", "active", t0.Add(time.Second))
	apply("sub_1", "canceled", t0.Add(time.Minute)) // delayed webhook, re-fetched later
	if sub, _ := s.SubscriptionFor(ctx, a.org.ID); sub.StripeSubscriptionID != "sub_2" || !sub.Active() {
		t.Fatalf("replacement subscription revoked: %+v", sub)
	}
	if o, _ := s.Org(ctx, a.org.ID); o.Plan != "pro" {
		t.Fatal(o.Plan)
	}
	apply("sub_2", "canceled", t0.Add(2*time.Minute))
	if o, _ := s.Org(ctx, a.org.ID); o.Plan != "free" {
		t.Fatal("the live subscription's own cancellation must still apply")
	}
}

func TestUsageBeforeActivationWebhookIsBilled(t *testing.T) {
	s := store.New(dbtest.Pool(t))
	a := newTenant(t, s, "a@example.com")
	_ = s.SetStripeCustomer(ctx, a.org.ID, "cus_1")
	started := time.Now().Truncate(time.Second) // Stripe reports whole seconds
	s.Now = func() time.Time { return started.Add(500 * time.Millisecond) }
	_, _ = s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("free", 1)}, 0) // free, same second as start
	s.Now = func() time.Time { return started.Add(2 * time.Second) }
	_, _ = s.AppendEntries(ctx, a.org.ID, a.agent.ID, "", []store.NewEntry{entry("early", 1)}, 0) // paid, webhook not here yet
	if p, _ := s.PendingUsage(ctx, store.MetricEntries, 0, 0); len(p) != 0 {
		t.Fatal("nothing is billable before activation")
	}
	if err := s.ApplySubscription(ctx, store.Subscription{OrgID: a.org.ID, StripeSubscriptionID: "sub_1", StripeCustomerID: "cus_1", Plan: "pro", Status: "active", StartedAt: &started, EventAt: time.Now()}, "free"); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.PendingUsage(ctx, store.MetricEntries, 0, 0); len(p) != 1 || !p[0].OccurredAt.After(started.Add(time.Second)) {
		t.Fatalf("want only the post-start row billable: %+v", p)
	}
}
