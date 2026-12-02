package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/shaoyanji/agentledger/cloud/internal/secure"
	"github.com/shaoyanji/agentledger/cloud/internal/store"
)

const (
	sessionTTL        = 14 * 24 * time.Hour
	ctxSession ctxKey = 100 + iota
	ctxMember
)

func (s *Server) cookieName(base string) string {
	if s.cfg.SecureCookies() {
		return "__Host-" + base
	}
	return base
}

func (s *Server) setCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(name), Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.cfg.SecureCookies(), SameSite: http.SameSiteLaxMode})
}

// sameOrigin rejects cross-site form posts: Origin (or Referer) must be the
// configured base URL. This sits in front of the token check.
func (s *Server) sameOrigin(r *http.Request) bool {
	want := s.cfg.BaseURL.Scheme + "://" + s.cfg.BaseURL.Host
	if o := r.Header.Get("Origin"); o != "" {
		return o == want
	}
	if ref := r.Header.Get("Referer"); ref != "" {
		u, err := url.Parse(ref)
		return err == nil && u.Scheme+"://"+u.Host == want
	}
	return false
}

// preCSRF issues the double-submit token used on signup/login forms.
func (s *Server) preCSRF(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie(s.cookieName("agentledger_csrf")); err == nil && len(c.Value) == 43 {
		return c.Value
	}
	t := secure.Token(32)
	s.setCookie(w, "agentledger_csrf", t, 3600)
	return t
}

func (s *Server) checkPreCSRF(r *http.Request) bool {
	c, err := r.Cookie(s.cookieName("agentledger_csrf"))
	return err == nil && c.Value != "" && s.sameOrigin(r) && secure.Equal(c.Value, r.PostFormValue("csrf"))
}

func sessionOf(ctx context.Context) store.Session   { return ctx.Value(ctxSession).(store.Session) }
func memberOf(ctx context.Context) store.Membership { return ctx.Value(ctxMember).(store.Membership) }

// session requires a logged-in browser. State-changing requests must also
// pass the Origin check and carry the session's CSRF token.
func (s *Server) session(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(s.cookieName("agentledger_session"))
		if err != nil || c.Value == "" {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		ss, err := s.store.SessionByHash(r.Context(), secure.Hash(c.Value))
		if errors.Is(err, store.ErrNotFound) {
			s.setCookie(w, "agentledger_session", "", -1)
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !s.sameOrigin(r) || !secure.Equal(ss.CSRFToken, r.PostFormValue("csrf")) {
				http.Error(w, "CSRF check failed. Reload the page and try again.", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		h(w, r.WithContext(context.WithValue(r.Context(), ctxSession, ss)))
	})
}

// member requires membership of the {org} in the path. The org id in the URL
// is only a selector: access comes from the membership row. Non-members get
// 404 so org ids cannot be probed.
func (s *Server) member(h http.HandlerFunc) http.Handler { return s.session(s.withMember(h, false)) }

// owner additionally requires the owner role.
func (s *Server) owner(h http.HandlerFunc) http.Handler { return s.session(s.withMember(h, true)) }

func (s *Server) withMember(h http.HandlerFunc, ownerOnly bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ss := sessionOf(r.Context())
		m, err := s.store.Membership(r.Context(), r.PathValue("org"), ss.UserID)
		if errors.Is(err, store.ErrNotFound) || (err != nil && strings.Contains(err.Error(), "invalid input syntax")) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if ownerOnly && m.Role != store.RoleOwner {
			http.Error(w, "Only an owner can do that.", http.StatusForbidden)
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), ctxMember, m)))
	}
}

type authPage struct {
	Title, Error, Email, Org, CSRF string
	Signup                         bool
}

func (s *Server) handleSignupForm(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "auth", authPage{Title: "Create an account", Signup: true, CSRF: s.preCSRF(w, r)})
}

func (s *Server) handleLoginForm(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "auth", authPage{Title: "Log in", CSRF: s.preCSRF(w, r)})
}

func (s *Server) handleSignup(w http.ResponseWriter, r *http.Request) {
	page := authPage{Title: "Create an account", Signup: true, Email: r.PostFormValue("email"), Org: r.PostFormValue("org")}
	if !s.checkPreCSRF(r) {
		http.Error(w, "CSRF check failed. Reload the page and try again.", http.StatusForbidden)
		return
	}
	if limited(w, s.loginLimiter.Allow("signup:"+s.clientIP(r)), false) {
		return
	}
	page.CSRF = s.preCSRF(w, r)
	email := store.NormalizeEmail(page.Email)
	org := strings.TrimSpace(page.Org)
	switch {
	case len(email) < 3 || len(email) > 254 || !strings.Contains(email, "@") || strings.ContainsAny(email, " \t\r\n<>"):
		page.Error = "Enter a valid email address."
	case org == "" || len(org) > 200:
		page.Error = "Organization name is required (up to 200 characters)."
	}
	if page.Error != "" {
		s.render(w, r, http.StatusUnprocessableEntity, "auth", page)
		return
	}
	hash, err := secure.HashPassword(r.PostFormValue("password"), s.argon)
	if errors.Is(err, secure.ErrPasswordPolicy) {
		page.Error = "Password " + strings.TrimPrefix(err.Error(), "password ") + "."
		s.render(w, r, http.StatusUnprocessableEntity, "auth", page)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	u, o, err := s.store.Signup(r.Context(), email, hash, org, s.cfg.Plans.Default().ID)
	if errors.Is(err, store.ErrEmailTaken) {
		page.Error = "That email is already registered. Log in instead."
		s.render(w, r, http.StatusConflict, "auth", page)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := s.startSession(w, r, u.ID); err != nil {
		s.internalError(w, r, err)
		return
	}
	http.Redirect(w, r, "/app/o/"+o.ID, http.StatusSeeOther)
}

// dummyHash makes the unknown-email path do the same argon2id work.
var dummyHash, _ = secure.HashPassword("agentledger-dummy-password", secure.DefaultArgon2)

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	page := authPage{Title: "Log in", Email: r.PostFormValue("email")}
	if !s.checkPreCSRF(r) {
		http.Error(w, "CSRF check failed. Reload the page and try again.", http.StatusForbidden)
		return
	}
	email := store.NormalizeEmail(page.Email)
	if limited(w, s.loginLimiter.Allow("login-ip:"+s.clientIP(r)), false) || limited(w, s.loginLimiter.Allow("login-email:"+email), false) {
		return
	}
	page.CSRF = s.preCSRF(w, r)
	u, err := s.store.UserByEmail(r.Context(), email)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.internalError(w, r, err)
		return
	}
	hash := u.PasswordHash
	if err != nil {
		hash = dummyHash
	}
	ok, _ := secure.CheckPassword(r.PostFormValue("password"), hash)
	if err != nil || !ok {
		page.Error = "Email or password is incorrect."
		s.render(w, r, http.StatusUnauthorized, "auth", page)
		return
	}
	if err := s.startSession(w, r, u.ID); err != nil {
		s.internalError(w, r, err)
		return
	}
	http.Redirect(w, r, "/app", http.StatusSeeOther)
}

// startSession issues a fresh token (no fixation: never reuses a cookie).
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, userID string) error {
	tok := secure.Token(32)
	if err := s.store.CreateSession(r.Context(), secure.Hash(tok), userID, secure.Token(32), sessionTTL); err != nil {
		return err
	}
	s.setCookie(w, "agentledger_session", tok, int(sessionTTL/time.Second))
	return nil
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(s.cookieName("agentledger_session")); err == nil {
		_ = s.store.DeleteSession(r.Context(), secure.Hash(c.Value))
	}
	s.setCookie(w, "agentledger_session", "", -1)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
