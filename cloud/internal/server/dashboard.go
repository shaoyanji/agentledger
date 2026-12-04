package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"strings"

	"github.com/shaoyanji/agentledger/cloud/internal/anchoring"
	"github.com/shaoyanji/agentledger/cloud/internal/config"
	"github.com/shaoyanji/agentledger/cloud/internal/secure"
	"github.com/shaoyanji/agentledger/cloud/internal/store"
	"github.com/shaoyanji/agentledger/pkg/ledger"
)

// Chrome is shared by every dashboard page.
type Chrome struct {
	Session store.Session
	Member  store.Membership
	Orgs    []store.Membership
	CSRF    string
	Flash   string
	Error   string
	IsOwner bool
}

func (s *Server) chrome(r *http.Request) (Chrome, error) {
	ss := sessionOf(r.Context())
	orgs, err := s.store.Memberships(r.Context(), ss.UserID)
	c := Chrome{Session: ss, Orgs: orgs, CSRF: ss.CSRFToken, Flash: r.URL.Query().Get("flash")}
	if m, ok := r.Context().Value(ctxMember).(store.Membership); ok {
		c.Member, c.IsOwner = m, m.Role == store.RoleOwner
	}
	return c, err
}

func (s *Server) back(w http.ResponseWriter, r *http.Request, path, flash string) {
	if flash != "" {
		path += "?flash=" + urlQueryEscape(flash)
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}

func (s *Server) handleAppHome(w http.ResponseWriter, r *http.Request) {
	ms, err := s.store.Memberships(r.Context(), sessionOf(r.Context()).UserID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if len(ms) == 0 {
		http.Error(w, "You are not a member of any organization.", http.StatusForbidden)
		return
	}
	http.Redirect(w, r, "/app/o/"+ms[0].OrgID, http.StatusSeeOther)
}

type agentRow struct {
	store.Agent
	Totals []ledger.Totals
}

type usageView struct {
	Plan         config.Plan
	Entries      int64
	Agents       int
	EntriesPct   int
	AgentsPct    int
	BillingReady bool
}

type orgPage struct {
	Chrome
	Org    store.Org
	Agents []agentRow
	Keys   []store.APIKey
	Usage  usageView
	NewKey string
	KeyFor string
}

func (s *Server) usage(r *http.Request, org store.Org) (usageView, error) {
	n, err := s.store.UsageThisMonth(r.Context(), org.ID, store.MetricEntries)
	if err != nil {
		return usageView{}, err
	}
	agents, err := s.store.CountAgents(r.Context(), org.ID)
	if err != nil {
		return usageView{}, err
	}
	p := s.plan(org.Plan)
	u := usageView{Plan: p, Entries: n, Agents: agents, BillingReady: s.billing != nil}
	if p.EntriesPerMonth > 0 {
		u.EntriesPct = int(min(100, n*100/p.EntriesPerMonth))
	}
	if p.MaxAgents > 0 {
		u.AgentsPct = min(100, agents*100/p.MaxAgents)
	}
	return u, nil
}

func (s *Server) orgPage(w http.ResponseWriter, r *http.Request, status int, mod func(*orgPage)) {
	c, err := s.chrome(r)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	orgID := c.Member.OrgID
	org, err := s.store.Org(r.Context(), orgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	agents, err := s.store.Agents(r.Context(), orgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	keys, err := s.store.APIKeys(r.Context(), orgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	u, err := s.usage(r, org)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	p := orgPage{Chrome: c, Org: org, Keys: keys, Usage: u}
	for _, a := range agents {
		es, err := s.store.AllEntries(r.Context(), orgID, a.ID)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		p.Agents = append(p.Agents, agentRow{Agent: a, Totals: ledger.TotalsOf(es)})
	}
	if mod != nil {
		mod(&p)
	}
	s.render(w, r, status, "org", p)
}

func (s *Server) handleOrg(w http.ResponseWriter, r *http.Request) {
	s.orgPage(w, r, http.StatusOK, nil)
}

func (s *Server) handleCreateAgent(w http.ResponseWriter, r *http.Request) {
	m := memberOf(r.Context())
	name := strings.TrimSpace(r.PostFormValue("name"))
	chainName := strings.TrimSpace(r.PostFormValue("chain"))
	account := strings.TrimSpace(r.PostFormValue("account"))
	fail := func(status int, msg string) {
		s.orgPage(w, r, status, func(p *orgPage) { p.Error = msg })
	}
	if !categoryRe.MatchString(name) {
		fail(http.StatusUnprocessableEntity, "Agent name must be 1–64 chars of a-z 0-9 . _ : / -")
		return
	}
	if chainName == "" {
		chainName = "local"
	}
	if !categoryRe.MatchString(chainName) || !printable(account, 200) {
		fail(http.StatusUnprocessableEntity, "Chain or account is invalid.")
		return
	}
	org, err := s.store.Org(r.Context(), m.OrgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	id := secure.UUID()
	a, err := s.store.CreateAgent(r.Context(), m.OrgID, store.NewAgent{
		ID: id, Name: name, Chain: chainName, Account: account,
		PublicKey: hexEncode(priv.Public().(ed25519.PublicKey)),
		SealedKey: s.box.Seal(priv.Seed(), []byte(id)),
	}, s.plan(org.Plan).MaxAgents)
	switch {
	case errors.Is(err, store.ErrAgentLimit):
		fail(http.StatusPaymentRequired, "Your plan's agent limit is reached. Upgrade to add more agents.")
		return
	case errors.Is(err, store.ErrNameTaken):
		fail(http.StatusConflict, "An agent with that name already exists.")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	s.back(w, r, "/app/o/"+m.OrgID+"/agents/"+a.ID, "Agent created. Create an API key to start ingesting.")
}

// agentFromPath loads {agent} within the member's org; other orgs' agents 404.
func (s *Server) agentFromPath(w http.ResponseWriter, r *http.Request) (store.Agent, bool) {
	m := memberOf(r.Context())
	id := r.PathValue("agent")
	if len(id) != 36 {
		http.NotFound(w, r)
		return store.Agent{}, false
	}
	a, err := s.store.Agent(r.Context(), m.OrgID, id)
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

type agentPage struct {
	Chrome
	V        *Verification
	Keys     []store.APIKey
	NewKey   string
	ShareURL string
	Recent   []ledger.Entry
	Anchors  bool
}

func (s *Server) agentPage(w http.ResponseWriter, r *http.Request, a store.Agent, newKey string) {
	c, err := s.chrome(r)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	v, err := s.verify(r.Context(), a)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	all, err := s.store.APIKeys(r.Context(), a.OrgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	p := agentPage{Chrome: c, V: v, NewKey: newKey, Anchors: s.anchorer != nil}
	for _, k := range all {
		if k.AgentID == a.ID {
			p.Keys = append(p.Keys, k)
		}
	}
	if a.PublicToken != "" {
		p.ShareURL = strings.TrimRight(s.cfg.BaseURL.String(), "/") + "/v/" + a.PublicToken
	}
	for i := len(v.Entries) - 1; i >= 0 && len(p.Recent) < 200; i-- {
		p.Recent = append(p.Recent, v.Entries[i])
	}
	if newKey != "" {
		w.Header().Set("Cache-Control", "no-store")
	}
	s.render(w, r, http.StatusOK, "agent", p)
}

func (s *Server) handleAgent(w http.ResponseWriter, r *http.Request) {
	if a, ok := s.agentFromPath(w, r); ok {
		s.agentPage(w, r, a, "")
	}
}

// handleCreateKey shows the plaintext key exactly once, in the POST response.
func (s *Server) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	a, ok := s.agentFromPath(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" {
		name = "default"
	}
	if !printable(name, 100) {
		http.Error(w, "Key name must be at most 100 printable characters.", http.StatusUnprocessableEntity)
		return
	}
	key, display, hash := secure.NewAPIKey()
	if _, err := s.store.CreateAPIKey(r.Context(), a.OrgID, a.ID, name, display, hash, sessionOf(r.Context()).UserID); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.agentPage(w, r, a, key)
}

func (s *Server) handleRevokeKey(w http.ResponseWriter, r *http.Request) {
	m := memberOf(r.Context())
	err := s.store.RevokeAPIKey(r.Context(), m.OrgID, r.PathValue("key"))
	if errors.Is(err, store.ErrNotFound) || (err != nil && strings.Contains(err.Error(), "invalid input syntax")) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	to := "/app/o/" + m.OrgID
	if ag := r.PostFormValue("agent"); len(ag) == 36 {
		to += "/agents/" + ag
	}
	s.back(w, r, to, "API key revoked.")
}

// handleShare enables, rotates or disables the public verification link.
func (s *Server) handleShare(w http.ResponseWriter, r *http.Request) {
	a, ok := s.agentFromPath(w, r)
	if !ok {
		return
	}
	tok, msg := "", "Public link disabled."
	if r.PostFormValue("action") != "disable" {
		tok, msg = secure.Token(24), "Public verification link ready. Anyone with it can verify this agent's books."
	}
	if err := s.store.SetPublicToken(r.Context(), a.OrgID, a.ID, tok); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.back(w, r, "/app/o/"+a.OrgID+"/agents/"+a.ID, msg)
}

func (s *Server) handleAnchorNow(w http.ResponseWriter, r *http.Request) {
	a, ok := s.agentFromPath(w, r)
	if !ok {
		return
	}
	if s.anchorer == nil {
		http.Error(w, "Anchoring is not configured on this server.", http.StatusServiceUnavailable)
		return
	}
	an, err := s.anchorer.AnchorAgentManual(r.Context(), a.OrgID, a.ID)
	if errors.Is(err, anchoring.ErrUpToDate) || errors.Is(err, anchoring.ErrTooSoon) {
		s.back(w, r, "/app/o/"+a.OrgID+"/agents/"+a.ID, "Not anchored: "+err.Error())
		return
	}
	if err != nil {
		s.log.Warn("anchor now failed", "agent", a.ID, "err", err)
		s.back(w, r, "/app/o/"+a.OrgID+"/agents/"+a.ID, "Anchoring failed: "+err.Error())
		return
	}
	s.back(w, r, "/app/o/"+a.OrgID+"/agents/"+a.ID, "Anchored "+itoa(an.Receipt.Entries)+" entries ("+an.Receipt.TxID+").")
}

type membersPage struct {
	Chrome
	Members []store.Membership
}

func (s *Server) membersPage(w http.ResponseWriter, r *http.Request, status int, errMsg string) {
	c, err := s.chrome(r)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	ms, err := s.store.Members(r.Context(), c.Member.OrgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	c.Error = errMsg
	s.render(w, r, status, "members", membersPage{Chrome: c, Members: ms})
}

func (s *Server) handleMembers(w http.ResponseWriter, r *http.Request) {
	s.membersPage(w, r, http.StatusOK, "")
}

func (s *Server) handleAddMember(w http.ResponseWriter, r *http.Request) {
	m := memberOf(r.Context())
	role := store.Role(r.PostFormValue("role"))
	if role != store.RoleOwner && role != store.RoleMember {
		role = store.RoleMember
	}
	err := s.store.AddMember(r.Context(), m.OrgID, r.PostFormValue("email"), role)
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.membersPage(w, r, http.StatusUnprocessableEntity, "No account with that email. Ask them to sign up first, then add them.")
	case errors.Is(err, store.ErrAlreadyMember):
		s.membersPage(w, r, http.StatusConflict, "That user is already a member.")
	case err != nil:
		s.internalError(w, r, err)
	default:
		s.back(w, r, "/app/o/"+m.OrgID+"/members", "Member added.")
	}
}

func (s *Server) handleRemoveMember(w http.ResponseWriter, r *http.Request) {
	m := memberOf(r.Context())
	err := s.store.RemoveMember(r.Context(), m.OrgID, r.PathValue("user"))
	switch {
	case errors.Is(err, store.ErrLastOwner):
		s.membersPage(w, r, http.StatusConflict, "An organization needs at least one owner.")
	case errors.Is(err, store.ErrNotFound) || (err != nil && strings.Contains(err.Error(), "invalid input syntax")):
		http.NotFound(w, r)
	case err != nil:
		s.internalError(w, r, err)
	default:
		s.back(w, r, "/app/o/"+m.OrgID+"/members", "Member removed.")
	}
}
