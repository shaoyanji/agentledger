package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/shaoyanji/agentledger/cloud/internal/secure"
	"github.com/shaoyanji/agentledger/cloud/internal/store"
	"github.com/shaoyanji/agentledger/pkg/amount"
	"github.com/shaoyanji/agentledger/pkg/ledger"
)

// MaxBatch is the largest batch POST /v1/entries accepts.
const MaxBatch = 500

type ctxKey int

const keyAuthCtx ctxKey = iota

func keyAuth(ctx context.Context) store.KeyAuth { return ctx.Value(keyAuthCtx).(store.KeyAuth) }

// apiAuth authenticates a Bearer API key and applies its rate limit.
// Unknown, malformed and revoked keys all get the same 401.
func (s *Server) apiAuth(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if limited(w, s.ipLimiter.Allow("ip:"+s.clientIP(r)), true) {
			return
		}
		raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		raw = strings.TrimSpace(raw)
		if !ok || !secure.WellFormedAPIKey(raw) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="agentledger"`)
			apiError(w, http.StatusUnauthorized, "unauthorized", "a valid API key is required (Authorization: Bearer alg_live_…)")
			return
		}
		ka, err := s.store.AuthenticateAPIKey(r.Context(), secure.Hash(raw))
		if errors.Is(err, store.ErrNotFound) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="agentledger"`)
			apiError(w, http.StatusUnauthorized, "unauthorized", "a valid API key is required (Authorization: Bearer alg_live_…)")
			return
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if limited(w, s.keyLimiter.Allow("key:"+ka.KeyID), true) {
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), keyAuthCtx, ka)))
	})
}

// EntryInput is one entry in POST /v1/entries. Amount must be a JSON string.
type EntryInput struct {
	Kind           string          `json:"kind"`
	Amount         json.RawMessage `json:"amount"`
	Currency       string          `json:"currency"`
	Category       string          `json:"category"`
	Memo           string          `json:"memo"`
	Ref            string          `json:"ref"`
	IdempotencyKey string          `json:"idempotency_key"`
}

// EntryOutput is an entry as the API returns it.
type EntryOutput struct {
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

func outputOf(e ledger.Entry) EntryOutput {
	return EntryOutput{Seq: e.Seq, Time: e.Time.UTC().Format("2006-01-02T15:04:05.000000Z07:00"), Kind: string(e.Kind),
		Amount: amount.Format(e.Amount), AmountMicros: e.Amount, Currency: e.Currency, Category: e.Category,
		Memo: e.Memo, Ref: e.Ref, PrevHash: e.PrevHash, Hash: e.Hash}
}

var (
	currencyRe = regexp.MustCompile(`^[A-Z]{3,8}$`)
	categoryRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]{0,63}$`)
)

func printable(s string, max int) bool {
	if !utf8.ValidString(s) || len(s) > max {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// validateEntry turns one input into a store entry or field errors.
func validateEntry(i int, in EntryInput) (store.NewEntry, []FieldError) {
	var errs []FieldError
	bad := func(field, msg string) { errs = append(errs, FieldError{Index: i, Field: field, Error: msg}) }
	out := store.NewEntry{Kind: ledger.Kind(in.Kind), Currency: in.Currency, Category: in.Category, Memo: in.Memo, Ref: in.Ref, IdempotencyKey: in.IdempotencyKey}
	if out.Kind != ledger.KindCost && out.Kind != ledger.KindRevenue {
		bad("kind", `must be "cost" or "revenue"`)
	}
	var amt string
	if len(in.Amount) == 0 || in.Amount[0] != '"' || json.Unmarshal(in.Amount, &amt) != nil {
		bad("amount", `must be a decimal string such as "0.0042" (JSON numbers are rejected so floats never reach the books)`)
	} else if m, err := amount.ParsePositive(amt); err != nil {
		bad("amount", err.Error())
	} else {
		out.Amount = m
	}
	if !currencyRe.MatchString(in.Currency) {
		bad("currency", "must be 3–8 uppercase letters, e.g. USD or HBAR")
	}
	if !categoryRe.MatchString(in.Category) {
		bad("category", "must be 1–64 chars of a-z 0-9 . _ : / -, e.g. llm.tokens")
	}
	if !printable(in.Memo, 500) {
		bad("memo", "must be at most 500 printable characters")
	}
	if !printable(in.Ref, 200) {
		bad("ref", "must be at most 200 printable characters")
	}
	if in.IdempotencyKey == "" || !printable(in.IdempotencyKey, 200) {
		bad("idempotency_key", "is required: 1–200 printable characters, unique per entry")
	}
	return out, errs
}

func (s *Server) handleAppend(w http.ResponseWriter, r *http.Request) {
	ka := keyAuth(r.Context())
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		apiError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json")
		return
	}
	var body struct {
		Entries []EntryInput `json:"entries"`
	}
	raw, err := readAll(r)
	if err != nil {
		apiError(w, http.StatusRequestEntityTooLarge, "too_large", "request body must be at most 1 MiB")
		return
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || dec.More() {
		apiError(w, http.StatusBadRequest, "bad_json", "body must be {\"entries\":[…]}")
		return
	}
	if len(body.Entries) == 0 || len(body.Entries) > MaxBatch {
		apiError(w, http.StatusUnprocessableEntity, "invalid", fmt.Sprintf("entries must contain 1–%d items", MaxBatch))
		return
	}
	in := make([]store.NewEntry, len(body.Entries))
	var errs []FieldError
	for i, e := range body.Entries {
		ne, fe := validateEntry(i, e)
		in[i], errs = ne, append(errs, fe...)
	}
	if len(errs) > 0 {
		apiError(w, http.StatusUnprocessableEntity, "invalid", "one or more entries are invalid; nothing was appended", errs...)
		return
	}
	org, err := s.store.Org(r.Context(), ka.OrgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	res, err := s.store.AppendEntries(r.Context(), ka.OrgID, ka.AgentID, ka.KeyID, in, s.plan(org.Plan).EntriesPerMonth)
	var qe *store.QuotaError
	switch {
	case errors.As(err, &qe):
		apiError(w, http.StatusPaymentRequired, "quota_exceeded", qe.Error()+"; upgrade the plan to continue")
		return
	case errors.Is(err, store.ErrIdempotencyReuse):
		apiError(w, http.StatusConflict, "idempotency_conflict", err.Error()+"; nothing was appended")
		return
	case errors.Is(err, store.ErrTotalsOverflow):
		apiError(w, http.StatusUnprocessableEntity, "totals_overflow", err.Error()+"; nothing was appended")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	out := struct {
		Entries  []EntryOutput `json:"entries"`
		Appended int           `json:"appended"`
		Replayed int           `json:"replayed"`
	}{}
	for _, a := range res {
		o := outputOf(a.Entry)
		o.IdempotencyKey, o.Replayed = a.IdempotencyKey, a.Replayed
		out.Entries = append(out.Entries, o)
		if a.Replayed {
			out.Replayed++
		} else {
			out.Appended++
		}
	}
	status := http.StatusCreated
	if out.Appended == 0 {
		status = http.StatusOK
	}
	writeJSON(w, status, out)
}

func readAll(r *http.Request) ([]byte, error) {
	var b bytes.Buffer
	_, err := b.ReadFrom(r.Body)
	return b.Bytes(), err
}

func (s *Server) handleListEntries(w http.ResponseWriter, r *http.Request) {
	ka := keyAuth(r.Context())
	q := r.URL.Query()
	f := store.EntryFilter{Kind: q.Get("kind"), Category: q.Get("category"), Desc: q.Get("order") == "desc"}
	var err error
	if f.Limit, err = intParam(q.Get("limit"), 100, 1, 1000); err != nil {
		apiError(w, http.StatusBadRequest, "invalid", "limit must be 1–1000")
		return
	}
	if f.Offset, err = intParam(q.Get("offset"), 0, 0, 1<<31-1); err != nil {
		apiError(w, http.StatusBadRequest, "invalid", "offset must be >= 0")
		return
	}
	if f.Kind != "" && f.Kind != "cost" && f.Kind != "revenue" {
		apiError(w, http.StatusBadRequest, "invalid", `kind must be "cost" or "revenue"`)
		return
	}
	es, err := s.store.ListEntries(r.Context(), ka.OrgID, ka.AgentID, f)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]EntryOutput, len(es))
	for i, e := range es {
		out[i] = outputOf(e)
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": out, "limit": f.Limit, "offset": f.Offset})
}

func intParam(v string, def, lo, hi int) (int, error) {
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return 0, errors.New("out of range")
	}
	return n, nil
}

// TotalsOutput is one currency's totals with exact decimal strings.
type TotalsOutput struct {
	Currency      string `json:"currency"`
	Revenue       string `json:"revenue"`
	Cost          string `json:"cost"`
	Net           string `json:"net"`
	RevenueMicros int64  `json:"revenue_micros"`
	CostMicros    int64  `json:"cost_micros"`
	NetMicros     int64  `json:"net_micros"`
	Entries       int    `json:"entries"`
}

func totalsOut(ts []ledger.Totals) []TotalsOutput {
	out := make([]TotalsOutput, len(ts))
	for i, t := range ts {
		out[i] = TotalsOutput{Currency: t.Currency, Revenue: amount.Format(t.Revenue), Cost: amount.Format(t.Cost),
			Net: amount.Format(t.Net), RevenueMicros: t.Revenue, CostMicros: t.Cost, NetMicros: t.Net, Entries: t.Entries}
	}
	return out
}

func (s *Server) handleTotals(w http.ResponseWriter, r *http.Request) {
	ka := keyAuth(r.Context())
	es, err := s.store.AllEntries(r.Context(), ka.OrgID, ka.AgentID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"totals": totalsOut(ledger.TotalsOf(es)), "entries": len(es)})
}

func (s *Server) handleAPIExport(w http.ResponseWriter, r *http.Request) {
	ka := keyAuth(r.Context())
	a, err := s.store.Agent(r.Context(), ka.OrgID, ka.AgentID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	v, err := s.verify(r.Context(), a)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !v.Pass {
		apiError(w, http.StatusConflict, "verification_failed", strings.Join(v.Problems, "; "))
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="export.json"`)
	writeJSON(w, http.StatusOK, v.Doc)
}
