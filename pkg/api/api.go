// Package api serves a ledger over HTTP: entries, totals, export, verify and a
// static P&L viewer.
//
// The server is read-only by design. It never mutates the ledger, so exposing it
// cannot be used to rewrite history; writes stay on the CLI where they are
// local and auditable.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/shaoyanji/agentledger/pkg/export"
	"github.com/shaoyanji/agentledger/pkg/ledger"
	"github.com/shaoyanji/agentledger/pkg/sign"
)

// Config is what the server needs to answer requests.
type Config struct {
	// Agent is the agent name recorded in exports.
	Agent string
	// Chain is the adapter name, e.g. "hedera".
	Chain string
	// Account is the agent's account id on that chain.
	Account string
	// LedgerPath is the file the ledger is read from on every request, so the
	// server always reflects the current state without a restart.
	LedgerPath string
	// KeyPath is the ed25519 seed used to sign exports. Optional: without it,
	// exports are unsigned.
	KeyPath string
}

// Server is an http.Handler over a ledger.
type Server struct {
	cfg Config
	mux *http.ServeMux
}

// New builds a server for cfg.
func New(cfg Config) *Server {
	s := &Server{cfg: cfg, mux: http.NewServeMux()}
	s.mux.HandleFunc("/healthz", s.handleHealth)
	s.mux.HandleFunc("/entries", s.handleEntries)
	s.mux.HandleFunc("/totals", s.handleTotals)
	s.mux.HandleFunc("/export", s.handleExport)
	s.mux.HandleFunc("/verify", s.handleVerify)
	s.mux.HandleFunc("/", s.handleViewer)
	return s
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	s.mux.ServeHTTP(w, r)
}

func (s *Server) openLedger() (*ledger.Ledger, error) {
	return ledger.Open(s.cfg.LedgerPath)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleEntries(w http.ResponseWriter, r *http.Request) {
	l, err := s.openLedger()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	entries := l.Entries()

	// Optional filters: ?kind=cost&category=llm.tokens&limit=50&offset=10
	q := r.URL.Query()
	if kind := q.Get("kind"); kind != "" {
		filtered := entries[:0:0]
		for _, e := range entries {
			if string(e.Kind) == kind {
				filtered = append(filtered, e)
			}
		}
		entries = filtered
	}
	if cat := q.Get("category"); cat != "" {
		filtered := entries[:0:0]
		for _, e := range entries {
			if e.Category == cat {
				filtered = append(filtered, e)
			}
		}
		entries = filtered
	}

	total := len(entries)
	offset, err := intParam(q.Get("offset"), 0)
	if err != nil || offset < 0 {
		writeError(w, http.StatusBadRequest, errors.New("offset must be a non-negative integer"))
		return
	}
	limit, err := intParam(q.Get("limit"), total)
	if err != nil || limit < 0 {
		writeError(w, http.StatusBadRequest, errors.New("limit must be a non-negative integer"))
		return
	}
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"agent":   s.cfg.Agent,
		"total":   total,
		"offset":  offset,
		"limit":   limit,
		"entries": entries[offset:end],
	})
}

func (s *Server) handleTotals(w http.ResponseWriter, r *http.Request) {
	l, err := s.openLedger()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"agent":  s.cfg.Agent,
		"totals": l.Totals(),
	})
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	l, err := s.openLedger()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	doc, err := export.Build(s.cfg.Agent, s.cfg.Chain, s.cfg.Account, l)
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	if s.cfg.KeyPath != "" {
		kp, err := sign.Load(s.cfg.KeyPath)
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Errorf("load identity: %w", err))
			return
		}
		if err := doc.Sign(kp); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	w.Header().Set("Content-Disposition", `attachment; filename="pnl.json"`)
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	l, err := s.openLedger()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	doc, err := export.Build(s.cfg.Agent, s.cfg.Chain, s.cfg.Account, l)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "problems": []string{err.Error()}})
		return
	}
	if s.cfg.KeyPath != "" {
		if kp, err := sign.Load(s.cfg.KeyPath); err == nil {
			_ = doc.Sign(kp)
		}
	}
	problems := doc.Verify()
	if problems == nil {
		problems = []string{}
	}
	status := http.StatusOK
	if len(problems) > 0 {
		status = http.StatusConflict
	}
	writeJSON(w, status, map[string]any{
		"ok":          len(problems) == 0,
		"entries":     len(doc.Entries),
		"digest":      doc.Digest,
		"merkle_root": doc.MerkleRoot,
		"problems":    problems,
	})
}

func (s *Server) handleViewer(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		writeError(w, http.StatusNotFound, errors.New("not found"))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(viewerHTML))
}

func intParam(s string, def int) (int, error) {
	if strings.TrimSpace(s) == "" {
		return def, nil
	}
	return strconv.Atoi(s)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
