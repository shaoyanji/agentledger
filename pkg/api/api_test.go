package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shaoyanji/agentledger/pkg/ledger"
	"github.com/shaoyanji/agentledger/pkg/sign"
)

func newServer(t *testing.T, n int) (*Server, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "ledger.json")
	l, err := ledger.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		kind := ledger.KindCost
		cat := "llm.tokens"
		if i%2 == 0 {
			kind = ledger.KindRevenue
			cat = "payment.in"
		}
		if _, err := l.Append(ledger.Entry{Kind: kind, Amount: 1_000_000, Currency: "USD", Category: cat}); err != nil {
			t.Fatal(err)
		}
	}
	kp, err := sign.Generate()
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "identity.key")
	if err := kp.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	return New(Config{
		Agent: "test-agent", Chain: "hedera", Account: "0.0.1",
		LedgerPath: path, KeyPath: keyPath,
	}), path
}

func do(t *testing.T, s *Server, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestHealth(t *testing.T) {
	s, _ := newServer(t, 1)
	rec := do(t, s, "GET", "/healthz")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestEntries(t *testing.T) {
	s, _ := newServer(t, 4)
	rec := do(t, s, "GET", "/entries")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body struct {
		Total   int            `json:"total"`
		Entries []ledger.Entry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Total != 4 || len(body.Entries) != 4 {
		t.Fatalf("total=%d len=%d, want 4/4", body.Total, len(body.Entries))
	}
}

func TestEntriesFilterByKind(t *testing.T) {
	s, _ := newServer(t, 4)
	rec := do(t, s, "GET", "/entries?kind=revenue")
	var body struct {
		Total   int            `json:"total"`
		Entries []ledger.Entry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Total != 2 {
		t.Fatalf("total = %d, want 2", body.Total)
	}
	for _, e := range body.Entries {
		if e.Kind != ledger.KindRevenue {
			t.Errorf("got kind %q", e.Kind)
		}
	}
}

func TestEntriesPagination(t *testing.T) {
	s, _ := newServer(t, 10)
	rec := do(t, s, "GET", "/entries?limit=3&offset=4")
	var body struct {
		Total   int            `json:"total"`
		Offset  int            `json:"offset"`
		Entries []ledger.Entry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Total != 10 || body.Offset != 4 || len(body.Entries) != 3 {
		t.Fatalf("total=%d offset=%d len=%d", body.Total, body.Offset, len(body.Entries))
	}
	if body.Entries[0].Seq != 4 {
		t.Errorf("first entry seq = %d, want 4", body.Entries[0].Seq)
	}
}

func TestEntriesBadParam(t *testing.T) {
	s, _ := newServer(t, 2)
	if rec := do(t, s, "GET", "/entries?limit=abc"); rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
	if rec := do(t, s, "GET", "/entries?offset=-1"); rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestTotals(t *testing.T) {
	s, _ := newServer(t, 4)
	rec := do(t, s, "GET", "/totals")
	var body struct {
		Totals []ledger.Totals `json:"totals"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Totals) != 1 {
		t.Fatalf("got %d currencies", len(body.Totals))
	}
	if body.Totals[0].Net != 0 {
		t.Errorf("net = %d, want 0 (2 in, 2 out)", body.Totals[0].Net)
	}
}

func TestExportIsSignedAndVerifies(t *testing.T) {
	s, _ := newServer(t, 3)
	rec := do(t, s, "GET", "/export")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "pnl.json") {
		t.Errorf("content-disposition = %q", cd)
	}
	var doc struct {
		Signature string `json:"signature"`
		PublicKey string `json:"public_key"`
		Digest    string `json:"digest"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Signature == "" || doc.PublicKey == "" || doc.Digest == "" {
		t.Fatalf("export not fully signed: %+v", doc)
	}
}

func TestVerifyEndpoint(t *testing.T) {
	s, _ := newServer(t, 3)
	rec := do(t, s, "GET", "/verify")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body struct {
		OK       bool     `json:"ok"`
		Entries  int      `json:"entries"`
		Problems []string `json:"problems"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.OK || body.Entries != 3 || len(body.Problems) != 0 {
		t.Fatalf("verify = %+v", body)
	}
}

func TestVerifyEndpointDetectsTampering(t *testing.T) {
	s, path := newServer(t, 3)
	// Rewrite the ledger file with a tampered amount.
	l, err := ledger.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	entries := l.Entries()
	entries[0].Amount = 999_000_000
	b, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFile(path, b); err != nil {
		t.Fatal(err)
	}
	rec := do(t, s, "GET", "/verify")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	var body struct {
		OK       bool     `json:"ok"`
		Problems []string `json:"problems"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.OK || len(body.Problems) == 0 {
		t.Fatalf("expected problems, got %+v", body)
	}
}

func TestViewerServesHTML(t *testing.T) {
	s, _ := newServer(t, 1)
	rec := do(t, s, "GET", "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("content-type = %q", ct)
	}
	if !strings.Contains(rec.Body.String(), "agentledger") {
		t.Error("viewer body missing title")
	}
}

func TestUnknownPathIs404(t *testing.T) {
	s, _ := newServer(t, 1)
	if rec := do(t, s, "GET", "/nope"); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	s, _ := newServer(t, 1)
	rec := do(t, s, "GET", "/healthz")
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("missing nosniff header")
	}
}
