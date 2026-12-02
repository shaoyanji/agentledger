package config

import (
	"strings"
	"testing"
)

func env(m map[string]string) Getenv { return func(k string) string { return m[k] } }

func base() map[string]string {
	return map[string]string{
		"AGENTLEDGER_BASE_URL":   "https://ledger.example.com",
		"DATABASE_URL":           "postgres://x",
		"AGENTLEDGER_MASTER_KEY": "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=",
		"AGENTLEDGER_PLANS_FILE": "../../config/plans.example.json",
	}
}

func TestFromEnvDefaults(t *testing.T) {
	c, err := FromEnv(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != ":8080" || c.BaseURL.String() != "https://ledger.example.com" || !c.SecureCookies() {
		t.Fatalf("unexpected %+v", c)
	}
	if c.BillingEnabled() || c.HederaEnabled() {
		t.Fatal("billing/hedera should be off without credentials")
	}
	if c.Plans.Default().ID != "free" {
		t.Fatal("default plan not loaded")
	}
}

func TestFromEnvErrors(t *testing.T) {
	cases := map[string]map[string]string{
		"missing base":     {"AGENTLEDGER_BASE_URL": ""},
		"base with path":   {"AGENTLEDGER_BASE_URL": "https://x.com/app"},
		"http no insecure": {"AGENTLEDGER_BASE_URL": "http://localhost:8080"},
		"no master key":    {"AGENTLEDGER_MASTER_KEY": ""},
		"half stripe":      {"STRIPE_SECRET_KEY": "sk_test_x"},
		"half hedera":      {"HEDERA_OPERATOR_ID": "0.0.1"},
		"bad network":      {"HEDERA_NETWORK": "devnet"},
		"bad duration":     {"AGENTLEDGER_ANCHOR_INTERVAL": "soon"},
		"bad rps":          {"AGENTLEDGER_RATE_LIMIT_RPS": "-1"},
	}
	for name, over := range cases {
		m := base()
		for k, v := range over {
			m[k] = v
		}
		if _, err := FromEnv(env(m)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	m := base()
	m["AGENTLEDGER_BASE_URL"] = "http://localhost:8080"
	m["AGENTLEDGER_INSECURE_COOKIES"] = "1"
	if _, err := FromEnv(env(m)); err != nil {
		t.Errorf("insecure local dev should load: %v", err)
	}
}

func TestPlansValidation(t *testing.T) {
	bad := []string{
		`{"default_plan":"free","plans":[]}`,
		`{"default_plan":"nope","plans":[{"id":"free","name":"Free"}]}`,
		`{"default_plan":"free","plans":[{"id":"free","name":"Free"},{"id":"free","name":"Again"}]}`,
		`{"default_plan":"free","plans":[{"id":"Free!","name":"Free"}]}`,
		`{"default_plan":"free","plans":[{"id":"free","name":"Free","stripe_price_id":"price_1"}]}`,
		`{"default_plan":"free","plans":[{"id":"free","name":"Free","max_agents":-1}]}`,
		`{"default_plan":"free","plans":[{"id":"free","name":"Free","price":9.99}]}`,
		`{"default_plan":"free","plans":[{"id":"free","name":"Free"},{"id":"p","name":"P","stripe_metered_price_id":"price_m"}]}`,
	}
	for _, b := range bad {
		if _, err := ParsePlans([]byte(b)); err == nil {
			t.Errorf("accepted %s", b)
		}
	}
	ps, err := ParsePlans([]byte(`{"default_plan":"free","plans":[{"id":"free","name":"Free","max_agents":2},{"id":"pro","name":"Pro","stripe_price_id":"price_1"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := ps.ByPriceID("price_1"); !ok || p.ID != "pro" || !p.Paid() {
		t.Fatal("ByPriceID")
	}
	if _, ok := ps.ByPriceID(""); ok {
		t.Fatal("empty price id matched")
	}
}

func TestNoPricesInSource(t *testing.T) {
	// Plans must come from config; the struct has no numeric price field.
	if strings.Contains(strings.ToLower(planFieldNames()), "amount") {
		t.Fatal("Plan grew a price amount field; prices belong in Stripe/config")
	}
}
