package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/shaoyanji/agentledger/cloud/internal/anchoring"
	"github.com/shaoyanji/agentledger/cloud/internal/billing"
	"github.com/shaoyanji/agentledger/cloud/internal/config"
	"github.com/shaoyanji/agentledger/cloud/internal/dbtest"
	"github.com/shaoyanji/agentledger/cloud/internal/hedera"
	"github.com/shaoyanji/agentledger/cloud/internal/secure"
	"github.com/shaoyanji/agentledger/cloud/internal/store"
	"github.com/shaoyanji/agentledger/pkg/anchor"
)

const testPlans = `{"default_plan":"free","stripe_meter_event_name":"agentledger_entries","plans":[
 {"id":"free","name":"Free","price_display":"free","max_agents":2,"entries_per_month":50},
 {"id":"pro","name":"Pro","price_display":"see pricing","stripe_price_id":"price_pro","stripe_metered_price_id":"price_meter"}]}`

type harness struct {
	t      *testing.T
	srv    *Server
	ts     *httptest.Server
	store  *store.Store
	fake   *billing.Fake
	sub    *fakeSubmitter
	URL    string
	extEnv map[string]string
}

type fakeSubmitter struct{ n int }

func (f *fakeSubmitter) Submit(context.Context, []byte) (string, error) {
	f.n++
	return "0.0.7@1700000000.00000000" + itoa(f.n), nil
}

func newHarness(t *testing.T, env map[string]string) *harness {
	t.Helper()
	pool := dbtest.Pool(t)
	h := &harness{t: t, store: store.New(pool), fake: &billing.Fake{}, sub: &fakeSubmitter{}}
	h.ts = httptest.NewUnstartedServer(nil)
	h.URL = "http://" + h.ts.Listener.Addr().String()
	plans := filepath.Join(t.TempDir(), "plans.json")
	if err := os.WriteFile(plans, []byte(testPlans), 0o600); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	vars := map[string]string{
		"AGENTLEDGER_BASE_URL": h.URL, "DATABASE_URL": "postgres://unused", "AGENTLEDGER_MASTER_KEY": base64.StdEncoding.EncodeToString(key),
		"AGENTLEDGER_INSECURE_COOKIES": "1", "AGENTLEDGER_PLANS_FILE": plans,
		"AGENTLEDGER_RATE_LIMIT_RPS": "1000", "AGENTLEDGER_RATE_LIMIT_BURST": "1000",
		"STRIPE_SECRET_KEY": "sk_test_x", "STRIPE_WEBHOOK_SECRET": "whsec_test",
	}
	for k, v := range env {
		vars[k] = v
	}
	cfg, err := config.FromEnv(func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	cfg.Argon2MemoryKiB, cfg.Argon2Time = 1024, 1
	pub := &hedera.Publisher{Submitter: h.sub, Network: "testnet"}
	h.srv, err = New(Options{Config: cfg, Store: h.store, Billing: h.fake,
		Anchorer: &anchoring.Anchorer{Store: h.store, Publisher: func(a string) anchor.Publisher { return pub.WithAgent(a) }}})
	if err != nil {
		t.Fatal(err)
	}
	h.ts.Config.Handler = h.srv
	h.ts.Start()
	t.Cleanup(h.ts.Close)
	return h
}

// tenant is an org with one agent and one live API key, created directly.
type tenant struct {
	Org   store.Org
	User  store.User
	Agent store.Agent
	Key   string
	KeyID string
}

func (h *harness) tenant(email, agentName string) tenant {
	h.t.Helper()
	ctx := context.Background()
	hash, _ := secure.HashPassword("correct horse battery", secure.Argon2Params{MemoryKiB: 1024, Time: 1, Threads: 1})
	u, o, err := h.store.Signup(ctx, email, hash, "Org of "+email, "free")
	if err != nil {
		h.t.Fatal(err)
	}
	a := h.agent(o.ID, agentName)
	key, display, kh := secure.NewAPIKey()
	k, err := h.store.CreateAPIKey(ctx, o.ID, a.ID, "test", display, kh, u.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	return tenant{Org: o, User: u, Agent: a, Key: key, KeyID: k.ID}
}

func (h *harness) agent(orgID, name string) store.Agent {
	h.t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	id := secure.UUID()
	a, err := h.store.CreateAgent(context.Background(), orgID, store.NewAgent{ID: id, Name: name, Chain: "hedera", Account: "0.0.1",
		PublicKey: hexEncode(priv.Public().(ed25519.PublicKey)), SealedKey: h.srv.box.Seal(priv.Seed(), []byte(id))}, 0)
	if err != nil {
		h.t.Fatal(err)
	}
	return a
}

type resp struct {
	Status int
	Header http.Header
	Body   string
}

func (r resp) json(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(r.Body), v); err != nil {
		t.Fatalf("decode %d %q: %v", r.Status, r.Body, err)
	}
}

func (h *harness) do(c *http.Client, method, path, key string, body any, hdr map[string]string) resp {
	h.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	case url.Values:
		rd = strings.NewReader(b.Encode())
	default:
		buf, _ := json.Marshal(b)
		rd = bytes.NewReader(buf)
	}
	req, _ := http.NewRequest(method, h.URL+path, rd)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if _, ok := body.(url.Values); ok {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", h.URL)
	} else if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	if c == nil {
		c = noRedirect(nil)
	}
	res, err := c.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{res.StatusCode, res.Header, string(b)}
}

func noRedirect(jar http.CookieJar) *http.Client {
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// browser is a cookie-jar client that does not follow redirects.
func (h *harness) browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return noRedirect(jar)
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func csrfFrom(t *testing.T, body string) string {
	t.Helper()
	m := csrfRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no csrf token in page: %.300s", body)
	}
	return m[1]
}

// login signs a browser in and returns its session CSRF token.
func (h *harness) login(c *http.Client, email string) string {
	h.t.Helper()
	tok := csrfFrom(h.t, h.do(c, "GET", "/login", "", nil, nil).Body)
	r := h.do(c, "POST", "/login", "", url.Values{"csrf": {tok}, "email": {email}, "password": {"correct horse battery"}}, nil)
	if r.Status != http.StatusSeeOther {
		h.t.Fatalf("login: %d %s", r.Status, r.Body)
	}
	return csrfFrom(h.t, h.do(c, "GET", "/app/o/"+h.orgOf(email), "", nil, nil).Body)
}

func (h *harness) orgOf(email string) string {
	u, err := h.store.UserByEmail(context.Background(), email)
	if err != nil {
		h.t.Fatal(err)
	}
	ms, _ := h.store.Memberships(context.Background(), u.ID)
	return ms[0].OrgID
}
