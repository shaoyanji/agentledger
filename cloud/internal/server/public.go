package server

import (
	"errors"
	"net/http"

	"github.com/shaoyanji/agentledger/cloud/internal/store"
)

func (s *Server) publicAgent(w http.ResponseWriter, r *http.Request) (store.Agent, bool) {
	tok := r.PathValue("token")
	if len(tok) < 16 || len(tok) > 64 {
		http.NotFound(w, r)
		return store.Agent{}, false
	}
	a, err := s.store.AgentByPublicToken(r.Context(), tok)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return a, false
	}
	if err != nil {
		s.internalError(w, r, err)
		return a, false
	}
	return a, true
}

type publicPage struct {
	V       *Verification
	BaseURL string
	Token   string
}

func (s *Server) handlePublicPage(w http.ResponseWriter, r *http.Request) {
	a, ok := s.publicAgent(w, r)
	if !ok {
		return
	}
	v, err := s.verify(r.Context(), a)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, http.StatusOK, "public", publicPage{V: v, BaseURL: s.cfg.BaseURL.String(), Token: a.PublicToken})
}

func (s *Server) handlePublicExport(w http.ResponseWriter, r *http.Request) {
	a, ok := s.publicAgent(w, r)
	if !ok {
		return
	}
	v, err := s.verify(r.Context(), a)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !v.Pass {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "verification_failed", "problems": v.Problems})
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="export.json"`)
	writeJSON(w, http.StatusOK, v.Doc)
}

func (s *Server) handlePublicReceipt(w http.ResponseWriter, r *http.Request) {
	a, ok := s.publicAgent(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if len(id) > 5 && id[len(id)-5:] == ".json" {
		id = id[:len(id)-5]
	}
	if len(id) != 36 {
		http.NotFound(w, r)
		return
	}
	an, err := s.store.Anchor(r.Context(), a.OrgID, a.ID, id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="receipt.json"`)
	writeJSON(w, http.StatusOK, an.Receipt)
}
