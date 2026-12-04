// Package config reads the service configuration from the environment.
// Nothing secret has a default; see .env.example.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the full runtime configuration.
type Config struct {
	Addr            string
	BaseURL         *url.URL
	DatabaseURL     string
	MasterKey       string
	AutoMigrate     bool
	InsecureCookies bool
	TrustProxy      bool

	PlansFile string
	Plans     *Plans

	RateLimitRPS   float64
	RateLimitBurst int

	Argon2MemoryKiB uint32
	Argon2Time      uint32

	AnchorInterval time.Duration
	UsageInterval  time.Duration

	StripeSecretKey     string
	StripeWebhookSecret string
	StripeAPIBase       string

	HederaNetwork     string
	HederaOperatorID  string
	HederaOperatorKey string
	HederaTopicID     string
}

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

// Getenv abstracts os.Getenv for tests.
type Getenv func(string) string

// Load builds a Config from the process environment.
func Load() (*Config, error) { return FromEnv(os.Getenv) }

// FromEnv builds and validates a Config from an environment lookup.
func FromEnv(get Getenv) (*Config, error) {
	var errs []error
	str := func(k, def string) string {
		if v := strings.TrimSpace(get(k)); v != "" {
			return v
		}
		return def
	}
	boolean := func(k string) bool { v := get(k); return v == "1" || strings.EqualFold(v, "true") }
	dur := func(k string, def time.Duration) time.Duration {
		v := get(k)
		if v == "" {
			return def
		}
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			errs = append(errs, fmt.Errorf("%s: invalid duration %q", k, v))
		}
		return d
	}
	num := func(k string, def int64) int64 {
		v := get(k)
		if v == "" {
			return def
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			errs = append(errs, fmt.Errorf("%s: must be a positive integer", k))
		}
		return n
	}

	c := &Config{
		Addr:                str("AGENTLEDGER_ADDR", ":8080"),
		DatabaseURL:         str("DATABASE_URL", ""),
		MasterKey:           get("AGENTLEDGER_MASTER_KEY"),
		AutoMigrate:         boolean("AGENTLEDGER_AUTO_MIGRATE"),
		InsecureCookies:     boolean("AGENTLEDGER_INSECURE_COOKIES"),
		TrustProxy:          boolean("AGENTLEDGER_TRUST_PROXY"),
		PlansFile:           str("AGENTLEDGER_PLANS_FILE", "config/plans.example.json"),
		RateLimitBurst:      int(num("AGENTLEDGER_RATE_LIMIT_BURST", 40)),
		Argon2MemoryKiB:     uint32(num("AGENTLEDGER_ARGON2_MEMORY_KIB", 19*1024)),
		Argon2Time:          uint32(num("AGENTLEDGER_ARGON2_TIME", 2)),
		AnchorInterval:      dur("AGENTLEDGER_ANCHOR_INTERVAL", time.Hour),
		UsageInterval:       dur("AGENTLEDGER_USAGE_REPORT_INTERVAL", time.Hour),
		StripeSecretKey:     get("STRIPE_SECRET_KEY"),
		StripeWebhookSecret: get("STRIPE_WEBHOOK_SECRET"),
		StripeAPIBase:       str("STRIPE_API_BASE", "https://api.stripe.com"),
		HederaNetwork:       str("HEDERA_NETWORK", "testnet"),
		HederaOperatorID:    get("HEDERA_OPERATOR_ID"),
		HederaOperatorKey:   get("HEDERA_OPERATOR_KEY"),
		HederaTopicID:       get("HEDERA_TOPIC_ID"),
	}
	c.RateLimitRPS = float64(num("AGENTLEDGER_RATE_LIMIT_RPS", 20))

	base := str("AGENTLEDGER_BASE_URL", "")
	if base == "" {
		errs = append(errs, errors.New("AGENTLEDGER_BASE_URL is required (e.g. https://ledger.example.com)"))
	} else if u, err := url.Parse(base); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || (u.Path != "" && u.Path != "/") {
		errs = append(errs, fmt.Errorf("AGENTLEDGER_BASE_URL must be an origin like https://host, got %q", base))
	} else {
		u.Path = ""
		c.BaseURL = u
		if u.Scheme == "http" && !c.InsecureCookies {
			errs = append(errs, errors.New("AGENTLEDGER_BASE_URL is http: set AGENTLEDGER_INSECURE_COOKIES=1 for local development only"))
		}
	}
	if c.DatabaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL is required"))
	}
	if c.MasterKey == "" {
		errs = append(errs, errors.New("AGENTLEDGER_MASTER_KEY is required (32 random bytes, base64: openssl rand -base64 32)"))
	}
	if (c.StripeSecretKey == "") != (c.StripeWebhookSecret == "") {
		errs = append(errs, errors.New("set both STRIPE_SECRET_KEY and STRIPE_WEBHOOK_SECRET, or neither"))
	}
	hed := []string{c.HederaOperatorID, c.HederaOperatorKey, c.HederaTopicID}
	set := 0
	for _, v := range hed {
		if v != "" {
			set++
		}
	}
	if set != 0 && set != len(hed) {
		errs = append(errs, errors.New("set all of HEDERA_OPERATOR_ID, HEDERA_OPERATOR_KEY, HEDERA_TOPIC_ID, or none"))
	}
	switch c.HederaNetwork {
	case "mainnet", "testnet", "previewnet":
	default:
		errs = append(errs, fmt.Errorf("HEDERA_NETWORK must be mainnet, testnet or previewnet"))
	}
	if len(errs) == 0 {
		ps, err := LoadPlans(c.PlansFile)
		if err != nil {
			errs = append(errs, err)
		}
		c.Plans = ps
	}
	return c, errors.Join(errs...)
}

// BillingEnabled reports whether Stripe is configured.
func (c *Config) BillingEnabled() bool { return c.StripeSecretKey != "" }

// HederaEnabled reports whether live anchoring is configured.
func (c *Config) HederaEnabled() bool { return c.HederaOperatorID != "" }

// SecureCookies reports whether cookies get Secure and the __Host- prefix.
func (c *Config) SecureCookies() bool { return !c.InsecureCookies }
