// Package server is the HTTP surface of agentledger cloud: the /v1 ingest
// API, the public verification pages, the dashboard and the Stripe webhook.
package server

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/shaoyanji/agentledger/cloud/internal/anchoring"
	"github.com/shaoyanji/agentledger/cloud/internal/billing"
	"github.com/shaoyanji/agentledger/cloud/internal/config"
	"github.com/shaoyanji/agentledger/cloud/internal/ratelimit"
	"github.com/shaoyanji/agentledger/cloud/internal/secure"
	"github.com/shaoyanji/agentledger/cloud/internal/store"
	"github.com/shaoyanji/agentledger/pkg/sign"
)

// Server holds every dependency of the HTTP handlers.
type Server struct {
	cfg      *config.Config
	store    *store.Store
	box      *secure.Box
	billing  billing.Client // nil when Stripe is not configured
	anchorer *anchoring.Anchorer
	log      *slog.Logger
	argon    secure.Argon2Params

	keyLimiter    *ratelimit.Limiter
	ipLimiter     *ratelimit.Limiter
	loginLimiter  *ratelimit.Limiter
	publicLimiter *ratelimit.Limiter

	mux *http.ServeMux
	now func() time.Time
}

// Options configures New.
type Options struct {
	Config   *config.Config
	Store    *store.Store
	Billing  billing.Client
	Anchorer *anchoring.Anchorer
	Log      *slog.Logger
}

// New builds the server and its routes.
func New(o Options) (*Server, error) {
	box, err := secure.NewBox(o.Config.MasterKey)
	if err != nil {
		return nil, err
	}
	log := o.Log
	if log == nil {
		log = slog.Default()
	}
	s := &Server{
		cfg: o.Config, store: o.Store, box: box, billing: o.Billing, anchorer: o.Anchorer, log: log,
		argon:         secure.Argon2Params{MemoryKiB: o.Config.Argon2MemoryKiB, Time: o.Config.Argon2Time, Threads: 1},
		keyLimiter:    ratelimit.New(o.Config.RateLimitRPS, o.Config.RateLimitBurst),
		ipLimiter:     ratelimit.New(o.Config.RateLimitRPS, o.Config.RateLimitBurst),
		loginLimiter:  ratelimit.New(0.1, 10), // 10 attempts, then one per 10 s
		publicLimiter: ratelimit.New(5, 30),
		mux:           http.NewServeMux(),
		now:           time.Now,
	}
	s.routes()
	return s, nil
}

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /{$}", s.handleLanding)
	m.HandleFunc("GET /healthz", s.handleHealth)
	m.HandleFunc("GET /static/app.css", s.handleCSS)

	m.Handle("POST /v1/entries", s.apiAuth(s.handleAppend))
	m.Handle("GET /v1/entries", s.apiAuth(s.handleListEntries))
	m.Handle("GET /v1/totals", s.apiAuth(s.handleTotals))
	m.Handle("GET /v1/export", s.apiAuth(s.handleAPIExport))
	m.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) {
		apiError(w, http.StatusNotFound, "not_found", "no such endpoint")
	})

	m.Handle("GET /v/{token}", s.public(s.handlePublicPage))
	m.Handle("GET /v/{token}/export.json", s.public(s.handlePublicExport))
	m.Handle("GET /v/{token}/anchors/{id}", s.public(s.handlePublicReceipt))

	m.HandleFunc("GET /signup", s.handleSignupForm)
	m.HandleFunc("POST /signup", s.handleSignup)
	m.HandleFunc("GET /login", s.handleLoginForm)
	m.HandleFunc("POST /login", s.handleLogin)
	m.Handle("POST /logout", s.session(s.handleLogout))

	m.Handle("GET /app", s.session(s.handleAppHome))
	m.Handle("GET /app/o/{org}", s.member(s.handleOrg))
	m.Handle("POST /app/o/{org}/agents", s.owner(s.handleCreateAgent))
	m.Handle("GET /app/o/{org}/agents/{agent}", s.member(s.handleAgent))
	m.Handle("POST /app/o/{org}/agents/{agent}/keys", s.owner(s.handleCreateKey))
	m.Handle("POST /app/o/{org}/agents/{agent}/share", s.owner(s.handleShare))
	m.Handle("POST /app/o/{org}/agents/{agent}/anchor", s.owner(s.handleAnchorNow))
	m.Handle("POST /app/o/{org}/keys/{key}/revoke", s.owner(s.handleRevokeKey))
	m.Handle("GET /app/o/{org}/members", s.member(s.handleMembers))
	m.Handle("POST /app/o/{org}/members", s.owner(s.handleAddMember))
	m.Handle("POST /app/o/{org}/members/{user}/remove", s.owner(s.handleRemoveMember))
	m.Handle("GET /app/o/{org}/billing", s.member(s.handleBilling))
	m.Handle("POST /app/o/{org}/billing/checkout", s.owner(s.handleCheckout))
	m.Handle("POST /app/o/{org}/billing/portal", s.owner(s.handlePortal))

	m.HandleFunc("POST /stripe/webhook", s.handleStripeWebhook)
}

// ServeHTTP applies security headers and request limits, then routes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self' data:; form-action 'self' https://checkout.stripe.com https://billing.stripe.com; frame-ancestors 'none'; base-uri 'none'")
	if s.cfg.BaseURL.Scheme == "https" {
		h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
	}
	if strings.HasPrefix(r.URL.Path, "/v/") {
		h.Set("Referrer-Policy", "no-referrer") // the token is in the URL
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	s.mux.ServeHTTP(w, r)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Pool().Ping(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "db unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// clientIP is the remote address, or the last X-Forwarded-For hop when the
// service runs behind a trusted proxy (AGENTLEDGER_TRUST_PROXY=1).
func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if ip := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); ip != nil {
				return ip.String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// limit writes a 429 when d denies the request.
func limited(w http.ResponseWriter, d ratelimit.Decision, api bool) bool {
	w.Header().Set("RateLimit-Limit", strconv.Itoa(d.Limit))
	w.Header().Set("RateLimit-Remaining", strconv.Itoa(d.Remaining))
	if d.OK {
		return false
	}
	secs := int(d.RetryAfter.Round(time.Second) / time.Second)
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	w.Header().Set("RateLimit-Reset", strconv.Itoa(secs))
	if api {
		apiError(w, http.StatusTooManyRequests, "rate_limited", "too many requests; retry after "+strconv.Itoa(secs)+"s")
	} else {
		http.Error(w, "Too many requests. Try again shortly.", http.StatusTooManyRequests)
	}
	return true
}

func (s *Server) public(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if limited(w, s.publicLimiter.Allow("ip:"+s.clientIP(r)), false) {
			return
		}
		h(w, r)
	})
}

// keypair opens an agent's sealed signing seed.
func (s *Server) keypair(a store.Agent) (*sign.Keypair, error) {
	seed, err := s.box.Open(a.SigningKeyEnc, []byte(a.ID))
	if err != nil {
		return nil, err
	}
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("server: bad signing seed")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	return &sign.Keypair{Public: priv.Public().(ed25519.PublicKey), Private: priv}, nil
}

func (s *Server) plan(planID string) config.Plan {
	if p, ok := s.cfg.Plans.Get(planID); ok {
		return p
	}
	return s.cfg.Plans.Default()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

// APIError is the JSON error body.
type APIError struct {
	Error   string       `json:"error"`
	Message string       `json:"message"`
	Details []FieldError `json:"details,omitempty"`
}

// FieldError points at one invalid entry in a batch.
type FieldError struct {
	Index int    `json:"index"`
	Field string `json:"field,omitempty"`
	Error string `json:"error"`
}

func apiError(w http.ResponseWriter, status int, code, msg string, details ...FieldError) {
	writeJSON(w, status, APIError{Error: code, Message: msg, Details: details})
}

func (s *Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	id := secure.Token(6)
	s.log.Error("internal error", "id", id, "path", r.URL.Path, "err", err)
	if strings.HasPrefix(r.URL.Path, "/v1/") {
		apiError(w, http.StatusInternalServerError, "internal", "internal error (ref "+id+")")
		return
	}
	http.Error(w, fmt.Sprintf("Internal error (ref %s).", id), http.StatusInternalServerError)
}
