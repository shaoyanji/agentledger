package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/shaoyanji/agentledger/cloud/internal/billing"
	"github.com/shaoyanji/agentledger/cloud/internal/store"
	"github.com/shaoyanji/agentledger/pkg/anchor"
	"github.com/shaoyanji/agentledger/pkg/export"
)

func TestSignupLoginLogout(t *testing.T) {
	h := newHarness(t, nil)
	c := h.browser()
	page := h.do(c, "GET", "/signup", "", nil, nil)
	tok := csrfFrom(t, page.Body)
	if r := h.do(c, "POST", "/signup", "", url.Values{"csrf": {tok}, "email": {"new@example.com"}, "password": {"short"}, "org": {"Acme"}}, nil); r.Status != 422 {
		t.Fatalf("weak password: %d", r.Status)
	}
	r := h.do(c, "POST", "/signup", "", url.Values{"csrf": {tok}, "email": {" New@Example.com "}, "password": {"correct horse battery"}, "org": {"Acme"}}, nil)
	if r.Status != http.StatusSeeOther || !strings.HasPrefix(r.Header.Get("Location"), "/app/o/") {
		t.Fatalf("signup: %d %s", r.Status, r.Body)
	}
	for _, ck := range r.Header.Values("Set-Cookie") {
		if strings.HasPrefix(ck, "agentledger_session=") && (!strings.Contains(ck, "HttpOnly") || !strings.Contains(ck, "SameSite=Lax")) {
			t.Fatalf("session cookie flags: %s", ck)
		}
	}
	if r := h.do(c, "GET", r.Header.Get("Location"), "", nil, nil); r.Status != 200 || !strings.Contains(r.Body, "Acme") {
		t.Fatalf("dashboard: %d", r.Status)
	}
	if r := h.do(c, "POST", "/signup", "", url.Values{"csrf": {tok}, "email": {"new@example.com"}, "password": {"correct horse battery"}, "org": {"X"}}, nil); r.Status != http.StatusConflict {
		t.Fatalf("duplicate email: %d", r.Status)
	}

	anon := h.browser()
	tok2 := csrfFrom(t, h.do(anon, "GET", "/login", "", nil, nil).Body)
	if r := h.do(anon, "POST", "/login", "", url.Values{"csrf": {tok2}, "email": {"new@example.com"}, "password": {"wrong password!!"}}, nil); r.Status != 401 {
		t.Fatalf("wrong password: %d", r.Status)
	}
	if r := h.do(anon, "POST", "/login", "", url.Values{"csrf": {tok2}, "email": {"nobody@example.com"}, "password": {"wrong password!!"}}, nil); r.Status != 401 || !strings.Contains(r.Body, "Email or password is incorrect") {
		t.Fatalf("unknown email must look identical: %d", r.Status)
	}
	if r := h.do(anon, "POST", "/login", "", url.Values{"email": {"new@example.com"}, "password": {"correct horse battery"}}, nil); r.Status != 403 {
		t.Fatalf("login without csrf: %d", r.Status)
	}
	csrf := h.login(anon, "new@example.com")
	org := h.orgOf("new@example.com")
	if r := h.do(anon, "POST", "/logout", "", url.Values{"csrf": {csrf}}, nil); r.Status != http.StatusSeeOther {
		t.Fatal(r.Status)
	}
	if r := h.do(anon, "GET", "/app/o/"+org, "", nil, nil); r.Status != http.StatusSeeOther || r.Header.Get("Location") != "/login" {
		t.Fatalf("session survived logout: %d", r.Status)
	}
	if r := h.do(nil, "GET", "/app", "", nil, nil); r.Status != http.StatusSeeOther {
		t.Fatalf("anonymous dashboard: %d", r.Status)
	}
}

func TestLoginRateLimited(t *testing.T) {
	h := newHarness(t, nil)
	c := h.browser()
	tok := csrfFrom(t, h.do(c, "GET", "/login", "", nil, nil).Body)
	var last int
	for i := 0; i < 12; i++ {
		last = h.do(c, "POST", "/login", "", url.Values{"csrf": {tok}, "email": {"x@example.com"}, "password": {"guess guess guess"}}, nil).Status
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("brute force not limited: %d", last)
	}
}

func TestCSRFAndOrigin(t *testing.T) {
	h := newHarness(t, nil)
	a := h.tenant("a@example.com", "bot")
	c := h.browser()
	csrf := h.login(c, "a@example.com")
	path := "/app/o/" + a.Org.ID + "/agents"
	if r := h.do(c, "POST", path, "", url.Values{"name": {"x1"}}, nil); r.Status != 403 {
		t.Fatalf("missing token: %d", r.Status)
	}
	if r := h.do(c, "POST", path, "", url.Values{"csrf": {"forged"}, "name": {"x1"}}, nil); r.Status != 403 {
		t.Fatalf("forged token: %d", r.Status)
	}
	if r := h.do(c, "POST", path, "", url.Values{"csrf": {csrf}, "name": {"x1"}}, map[string]string{"Origin": "https://evil.example"}); r.Status != 403 {
		t.Fatalf("cross origin: %d", r.Status)
	}
	if r := h.do(c, "POST", path, "", url.Values{"csrf": {csrf}, "name": {"x1"}}, map[string]string{"Origin": ""}); r.Status != 403 {
		t.Fatalf("no origin/referer: %d", r.Status)
	}
	if r := h.do(c, "POST", path, "", url.Values{"csrf": {csrf}, "name": {"x1"}}, nil); r.Status != http.StatusSeeOther {
		t.Fatalf("valid post: %d %s", r.Status, r.Body)
	}
	if r := h.do(c, "POST", path, "", url.Values{"csrf": {csrf}, "name": {"x2"}}, nil); r.Status != http.StatusPaymentRequired {
		t.Fatalf("free plan agent cap (2): %d", r.Status)
	}
}

func TestDashboardTenantIsolationAndRoles(t *testing.T) {
	h := newHarness(t, nil)
	a := h.tenant("a@example.com", "bot-a")
	b := h.tenant("b@example.com", "bot-b")
	h.do(nil, "POST", "/v1/entries", a.Key, batch(entry("revenue", "5", "x")), nil)
	cb := h.browser()
	csrfB := h.login(cb, "b@example.com")
	for _, p := range []string{"/app/o/" + a.Org.ID, "/app/o/" + a.Org.ID + "/agents/" + a.Agent.ID, "/app/o/" + a.Org.ID + "/billing",
		"/app/o/" + b.Org.ID + "/agents/" + a.Agent.ID, "/app/o/not-a-uuid"} {
		if r := h.do(cb, "GET", p, "", nil, nil); r.Status != 404 {
			t.Errorf("GET %s as other tenant: %d", p, r.Status)
		}
	}
	for _, p := range []string{"/app/o/" + b.Org.ID + "/keys/" + a.KeyID + "/revoke", "/app/o/" + b.Org.ID + "/agents/" + a.Agent.ID + "/share",
		"/app/o/" + a.Org.ID + "/agents/" + a.Agent.ID + "/keys"} {
		if r := h.do(cb, "POST", p, "", url.Values{"csrf": {csrfB}}, nil); r.Status != 404 {
			t.Errorf("POST %s as other tenant: %d", p, r.Status)
		}
	}
	if r := h.do(nil, "GET", "/v1/totals", a.Key, nil, nil); r.Status != 200 {
		t.Fatal("cross-tenant revoke must not have touched a's key")
	}

	// A member of org A can read but not mutate.
	if err := h.store.AddMember(context.Background(), a.Org.ID, "b@example.com", store.RoleMember); err != nil {
		t.Fatal(err)
	}
	if r := h.do(cb, "GET", "/app/o/"+a.Org.ID+"/agents/"+a.Agent.ID, "", nil, nil); r.Status != 200 || strings.Contains(r.Body, "Create API key") {
		t.Fatalf("member view: %d", r.Status)
	}
	for _, p := range []string{"/app/o/" + a.Org.ID + "/agents", "/app/o/" + a.Org.ID + "/agents/" + a.Agent.ID + "/keys",
		"/app/o/" + a.Org.ID + "/keys/" + a.KeyID + "/revoke", "/app/o/" + a.Org.ID + "/billing/checkout", "/app/o/" + a.Org.ID + "/members"} {
		if r := h.do(cb, "POST", p, "", url.Values{"csrf": {csrfB}, "name": {"zz"}, "email": {"b@example.com"}}, nil); r.Status != 403 {
			t.Errorf("member POST %s: %d", p, r.Status)
		}
	}
}

func TestAPIKeyShownOnceAndRevocable(t *testing.T) {
	h := newHarness(t, nil)
	a := h.tenant("a@example.com", "bot")
	c := h.browser()
	csrf := h.login(c, "a@example.com")
	base := "/app/o/" + a.Org.ID + "/agents/" + a.Agent.ID
	r := h.do(c, "POST", base+"/keys", "", url.Values{"csrf": {csrf}, "name": {"prod"}}, nil)
	i := strings.Index(r.Body, "alg_live_")
	if r.Status != 200 || i < 0 || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d", r.Status)
	}
	key := r.Body[i : i+52]
	if rr := h.do(nil, "GET", "/v1/totals", key, nil, nil); rr.Status != 200 {
		t.Fatalf("new key: %d", rr.Status)
	}
	if strings.Contains(h.do(c, "GET", base, "", nil, nil).Body, key) {
		t.Fatal("plaintext key shown again")
	}
	keys, _ := h.store.APIKeys(context.Background(), a.Org.ID)
	var id string
	for _, k := range keys {
		if k.Name == "prod" {
			id = k.ID
		}
	}
	h.do(c, "POST", "/app/o/"+a.Org.ID+"/keys/"+id+"/revoke", "", url.Values{"csrf": {csrf}}, nil)
	if rr := h.do(nil, "GET", "/v1/totals", key, nil, nil); rr.Status != 401 {
		t.Fatalf("revoked key: %d", rr.Status)
	}
}

func TestPublicVerification(t *testing.T) {
	h := newHarness(t, nil)
	a := h.tenant("a@example.com", "bot")
	h.do(nil, "POST", "/v1/entries", a.Key, batch(entry("revenue", "12.5", "1"), entry("cost", "2.25", "2")), nil)
	c := h.browser()
	csrf := h.login(c, "a@example.com")
	base := "/app/o/" + a.Org.ID + "/agents/" + a.Agent.ID
	h.do(c, "POST", base+"/anchor", "", url.Values{"csrf": {csrf}}, nil)
	h.do(nil, "POST", "/v1/entries", a.Key, batch(entry("cost", "1", "3")), nil) // grows past the anchor
	if r := h.do(nil, "GET", "/v/doesnotexistdoesnotexist", "", nil, nil); r.Status != 404 {
		t.Fatal(r.Status)
	}
	h.do(c, "POST", base+"/share", "", url.Values{"csrf": {csrf}}, nil)
	ag, _ := h.store.Agent(context.Background(), a.Org.ID, a.Agent.ID)
	if ag.PublicToken == "" {
		t.Fatal("no token")
	}
	r := h.do(nil, "GET", "/v/"+ag.PublicToken, "", nil, nil)
	for _, want := range []string{"PASS", ag.PublicKey, ">9.25<", "hashscan.io/testnet/transaction/", "agentledger verify --in export.json --receipt receipt.json"} {
		if !strings.Contains(r.Body, want) {
			t.Errorf("public page missing %q", want)
		}
	}
	if r.Header.Get("Referrer-Policy") != "no-referrer" || !strings.Contains(r.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Error("public page headers")
	}
	ex := h.do(nil, "GET", "/v/"+ag.PublicToken+"/export.json", "", nil, nil)
	doc, err := export.Parse([]byte(ex.Body))
	if err != nil || len(doc.Verify()) > 0 || !strings.Contains(r.Body, doc.Digest) || !strings.Contains(r.Body, doc.MerkleRoot) {
		t.Fatalf("export: %v", err)
	}
	ans, _ := h.store.Anchors(context.Background(), a.Org.ID, a.Agent.ID, 0)
	rr := h.do(nil, "GET", "/v/"+ag.PublicToken+"/anchors/"+ans[0].ID+".json", "", nil, nil)
	rec, err := anchor.Parse([]byte(rr.Body))
	if err != nil || rec.VerifyPrefix(doc.Entries) != nil || rec.Entries != 2 {
		t.Fatalf("receipt: %v", err)
	}

	// Tamper with a stored row behind the application's back: the page must say FAIL.
	pool := h.store.Pool()
	if _, err := pool.Exec(context.Background(), `ALTER TABLE ledger_entries DISABLE TRIGGER USER`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE ledger_entries SET amount_micros = 1 WHERE agent_id = $1 AND seq = 1`, a.Agent.ID); err != nil {
		t.Fatal(err)
	}
	r = h.do(nil, "GET", "/v/"+ag.PublicToken, "", nil, nil)
	if !strings.Contains(r.Body, "FAIL") || strings.Contains(r.Body, ">PASS<") {
		t.Fatal("tampered ledger rendered as PASS")
	}
	if ex := h.do(nil, "GET", "/v/"+ag.PublicToken+"/export.json", "", nil, nil); ex.Status != http.StatusConflict {
		t.Fatalf("tampered export must not be signed: %d", ex.Status)
	}

	h.do(c, "POST", base+"/share", "", url.Values{"csrf": {csrf}, "action": {"disable"}}, nil)
	if r := h.do(nil, "GET", "/v/"+ag.PublicToken, "", nil, nil); r.Status != 404 {
		t.Fatalf("disabled link still works: %d", r.Status)
	}
}

func TestStripeWebhook(t *testing.T) {
	h := newHarness(t, nil)
	a := h.tenant("a@example.com", "bot")
	_ = h.store.SetStripeCustomer(context.Background(), a.Org.ID, "cus_1")
	body := `{"id":"evt_1","type":"customer.subscription.created","created":` + itoa(int(time.Now().Unix())) +
		`,"data":{"object":{"id":"sub_1","customer":"cus_1","status":"active","items":{"data":[{"price":{"id":"price_pro"}}]}}}}`
	if r := h.do(nil, "POST", "/stripe/webhook", "", body, map[string]string{"Stripe-Signature": "t=1,v1=00"}); r.Status != 400 {
		t.Fatalf("bad signature: %d", r.Status)
	}
	sig := billing.Sign([]byte(body), "whsec_test", time.Now())
	if r := h.do(nil, "POST", "/stripe/webhook", "", body, map[string]string{"Stripe-Signature": sig}); r.Status != 500 {
		t.Fatalf("unfetchable subscription must fail so Stripe retries: %d", r.Status)
	}
	if org, _ := h.store.Org(context.Background(), a.Org.ID); org.Plan != "free" {
		t.Fatal("failed event applied")
	}
	h.fake.Subs = map[string]json.RawMessage{"sub_1": json.RawMessage(`{"id":"sub_1","customer":"cus_1","status":"active","items":{"data":[{"price":{"id":"price_pro"}}]}}`)}
	if r := h.do(nil, "POST", "/stripe/webhook", "", body, map[string]string{"Stripe-Signature": sig}); r.Status != 200 || strings.Contains(r.Body, "duplicate") {
		t.Fatalf("retry after failure must be applied, not deduped: %d %s", r.Status, r.Body)
	}
	if org, _ := h.store.Org(context.Background(), a.Org.ID); org.Plan != "pro" {
		t.Fatalf("plan %s", org.Plan)
	}
	if r := h.do(nil, "POST", "/stripe/webhook", "", body, map[string]string{"Stripe-Signature": sig}); !strings.Contains(r.Body, "duplicate") {
		t.Fatal("replayed event processed twice")
	}
}

func TestCheckoutAndLandingAndHealth(t *testing.T) {
	h := newHarness(t, nil)
	a := h.tenant("a@example.com", "bot")
	c := h.browser()
	csrf := h.login(c, "a@example.com")
	r := h.do(c, "POST", "/app/o/"+a.Org.ID+"/billing/checkout", "", url.Values{"csrf": {csrf}, "plan": {"pro"}}, nil)
	if r.Status != http.StatusSeeOther || !strings.HasPrefix(r.Header.Get("Location"), "https://checkout.stripe.test/price_pro") {
		t.Fatalf("checkout: %d %s", r.Status, r.Header.Get("Location"))
	}
	if len(h.fake.Checkouts) != 1 || h.fake.Checkouts[0].MeteredPriceID != "price_meter" || h.fake.Checkouts[0].OrgID != a.Org.ID {
		t.Fatalf("%+v", h.fake.Checkouts)
	}
	if r := h.do(c, "POST", "/app/o/"+a.Org.ID+"/billing/checkout", "", url.Values{"csrf": {csrf}, "plan": {"free"}}, nil); r.Status != 422 {
		t.Fatalf("free plan checkout: %d", r.Status)
	}
	if r := h.do(c, "GET", "/app/o/"+a.Org.ID+"/billing", "", nil, nil); r.Status != 200 || !strings.Contains(r.Body, "Choose Pro") {
		t.Fatalf("billing page: %d", r.Status)
	}
	_ = h.store.SetStripeCustomer(context.Background(), a.Org.ID, "cus_1")
	if err := h.store.ApplySubscription(context.Background(), store.Subscription{OrgID: a.Org.ID, StripeSubscriptionID: "sub_1", StripeCustomerID: "cus_1", Plan: "pro", Status: "active", EventAt: time.Now()}, "free"); err != nil {
		t.Fatal(err)
	}
	if r := h.do(c, "POST", "/app/o/"+a.Org.ID+"/billing/checkout", "", url.Values{"csrf": {csrf}, "plan": {"pro"}}, nil); r.Status != http.StatusSeeOther || strings.Contains(r.Header.Get("Location"), "checkout") || len(h.fake.Checkouts) != 1 {
		t.Fatalf("active subscriber must go to the portal, not a second checkout: %s", r.Header.Get("Location"))
	}
	if r := h.do(nil, "GET", "/", "", nil, nil); r.Status != 200 || !strings.Contains(r.Body, "Verifiable books for autonomous agents") || r.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("landing: %d", r.Status)
	}
	if r := h.do(nil, "GET", "/healthz", "", nil, nil); r.Status != 200 {
		t.Fatal(r.Status)
	}
	if r := h.do(nil, "GET", "/static/app.css", "", nil, nil); r.Status != 200 || !strings.Contains(r.Header.Get("Content-Type"), "text/css") {
		t.Fatal(r.Status)
	}
}
