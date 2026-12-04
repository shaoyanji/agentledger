// Package store is the only code that talks to Postgres. Every function that
// reads or writes tenant data takes the organization id and filters on it;
// the id always comes from the authenticated session or API key, never from
// the request. Statements use placeholders only.
package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Errors returned by the store.
var (
	ErrNotFound         = errors.New("store: not found")
	ErrEmailTaken       = errors.New("store: email already registered")
	ErrNameTaken        = errors.New("store: name already in use")
	ErrAgentLimit       = errors.New("store: plan agent limit reached")
	ErrLastOwner        = errors.New("store: an organization needs at least one owner")
	ErrAlreadyMember    = errors.New("store: user is already a member")
	ErrIdempotencyReuse = errors.New("store: idempotency key reused with a different entry")
	ErrTotalsOverflow   = errors.New("store: batch would overflow the agent's int64 micro-unit totals")
)

// Role is a membership role.
type Role string

// Roles.
const (
	RoleOwner  Role = "owner"
	RoleMember Role = "member"
)

// Store wraps the pool.
type Store struct {
	pool *pgxpool.Pool
	// Now is the clock; tests replace it.
	Now func() time.Time
}

// New returns a Store over pool.
func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, Now: func() time.Time { return time.Now().UTC() }}
}

// Pool exposes the pool for health checks and advisory locks.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

func (s *Store) now() time.Time { return s.Now().UTC().Truncate(time.Microsecond) }

func uniqueViolation(err error, constraint string) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505" && (constraint == "" || pe.ConstraintName == constraint)
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// Org is a tenant.
type Org struct {
	ID               string
	Name             string
	Plan             string
	StripeCustomerID string
	CreatedAt        time.Time
}

// User is a person who can log in.
type User struct {
	ID           string
	Email        string
	PasswordHash string
	CreatedAt    time.Time
}

// Membership is a user's role in an org.
type Membership struct {
	OrgID   string
	OrgName string
	Plan    string
	UserID  string
	Email   string
	Role    Role
}

// NormalizeEmail lower-cases and trims an address.
func NormalizeEmail(e string) string { return strings.ToLower(strings.TrimSpace(e)) }

// Signup creates a user, a new organization and an owner membership atomically.
func (s *Store) Signup(ctx context.Context, email, passwordHash, orgName, plan string) (User, Org, error) {
	var u User
	var o Org
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO users (email, password_hash) VALUES ($1, $2)
			RETURNING id, email, password_hash, created_at`, NormalizeEmail(email), passwordHash).
			Scan(&u.ID, &u.Email, &u.PasswordHash, &u.CreatedAt)
		if uniqueViolation(err, "users_email_key") {
			return ErrEmailTaken
		}
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO organizations (name, plan) VALUES ($1, $2)
			RETURNING id, name, plan, created_at`, orgName, plan).Scan(&o.ID, &o.Name, &o.Plan, &o.CreatedAt); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO memberships (org_id, user_id, role) VALUES ($1, $2, 'owner')`, o.ID, u.ID)
		return err
	})
	return u, o, err
}

// UserByEmail finds a user for login.
func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	var u User
	err := s.pool.QueryRow(ctx, `SELECT id, email, password_hash, created_at FROM users WHERE lower(email) = $1`,
		NormalizeEmail(email)).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.CreatedAt)
	return u, notFound(err)
}

// Session is a logged-in browser.
type Session struct {
	UserID    string
	Email     string
	CSRFToken string
	ExpiresAt time.Time
}

// CreateSession stores the sha256 of a session token.
func (s *Store) CreateSession(ctx context.Context, idHash []byte, userID, csrf string, ttl time.Duration) error {
	now := s.now()
	_, err := s.pool.Exec(ctx, `INSERT INTO sessions (id_hash, user_id, csrf_token, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5)`, idHash, userID, csrf, now, now.Add(ttl))
	return err
}

// SessionByHash returns a live session.
func (s *Store) SessionByHash(ctx context.Context, idHash []byte) (Session, error) {
	var ss Session
	err := s.pool.QueryRow(ctx, `SELECT s.user_id, u.email, s.csrf_token, s.expires_at
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.id_hash = $1 AND s.expires_at > $2`, idHash, s.now()).
		Scan(&ss.UserID, &ss.Email, &ss.CSRFToken, &ss.ExpiresAt)
	return ss, notFound(err)
}

// DeleteSession logs a browser out.
func (s *Store) DeleteSession(ctx context.Context, idHash []byte) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE id_hash = $1`, idHash)
	return err
}

// PurgeExpiredSessions deletes dead sessions.
func (s *Store) PurgeExpiredSessions(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE expires_at <= $1`, s.now())
	return err
}

// Memberships lists the orgs a user belongs to.
func (s *Store) Memberships(ctx context.Context, userID string) ([]Membership, error) {
	rows, err := s.pool.Query(ctx, `SELECT o.id, o.name, o.plan, m.user_id, u.email, m.role
		FROM memberships m JOIN organizations o ON o.id = m.org_id JOIN users u ON u.id = m.user_id
		WHERE m.user_id = $1 ORDER BY o.created_at, o.id`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanMembership)
}

func scanMembership(r pgx.CollectableRow) (Membership, error) {
	var m Membership
	err := r.Scan(&m.OrgID, &m.OrgName, &m.Plan, &m.UserID, &m.Email, &m.Role)
	return m, err
}

// Membership returns a user's membership in one org, or ErrNotFound.
func (s *Store) Membership(ctx context.Context, orgID, userID string) (Membership, error) {
	var m Membership
	err := s.pool.QueryRow(ctx, `SELECT o.id, o.name, o.plan, m.user_id, u.email, m.role
		FROM memberships m JOIN organizations o ON o.id = m.org_id JOIN users u ON u.id = m.user_id
		WHERE m.org_id = $1 AND m.user_id = $2`, orgID, userID).
		Scan(&m.OrgID, &m.OrgName, &m.Plan, &m.UserID, &m.Email, &m.Role)
	return m, notFound(err)
}

// Members lists an org's members.
func (s *Store) Members(ctx context.Context, orgID string) ([]Membership, error) {
	rows, err := s.pool.Query(ctx, `SELECT o.id, o.name, o.plan, m.user_id, u.email, m.role
		FROM memberships m JOIN organizations o ON o.id = m.org_id JOIN users u ON u.id = m.user_id
		WHERE m.org_id = $1 ORDER BY m.created_at, u.email`, orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanMembership)
}

// AddMember adds an existing user to an org.
func (s *Store) AddMember(ctx context.Context, orgID, email string, role Role) error {
	tag, err := s.pool.Exec(ctx, `INSERT INTO memberships (org_id, user_id, role)
		SELECT $1, id, $3 FROM users WHERE lower(email) = $2`, orgID, NormalizeEmail(email), role)
	if uniqueViolation(err, "") {
		return ErrAlreadyMember
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RemoveMember removes a member; the last owner cannot be removed.
func (s *Store) RemoveMember(ctx context.Context, orgID, userID string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM organizations WHERE id = $1 FOR UPDATE`, orgID); err != nil {
			return err
		}
		var role Role
		if err := tx.QueryRow(ctx, `DELETE FROM memberships WHERE org_id = $1 AND user_id = $2 RETURNING role`,
			orgID, userID).Scan(&role); err != nil {
			return notFound(err)
		}
		if role == RoleOwner {
			var owners int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM memberships WHERE org_id = $1 AND role = 'owner'`, orgID).Scan(&owners); err != nil {
				return err
			}
			if owners == 0 {
				return ErrLastOwner
			}
		}
		return nil
	})
}

// Org returns one organization.
func (s *Store) Org(ctx context.Context, orgID string) (Org, error) {
	var o Org
	var cust *string
	err := s.pool.QueryRow(ctx, `SELECT id, name, plan, stripe_customer_id, created_at FROM organizations WHERE id = $1`, orgID).
		Scan(&o.ID, &o.Name, &o.Plan, &cust, &o.CreatedAt)
	if cust != nil {
		o.StripeCustomerID = *cust
	}
	return o, notFound(err)
}

// OrgByStripeCustomer maps a Stripe customer back to a tenant.
func (s *Store) OrgByStripeCustomer(ctx context.Context, customerID string) (Org, error) {
	var id string
	if err := s.pool.QueryRow(ctx, `SELECT id FROM organizations WHERE stripe_customer_id = $1`, customerID).Scan(&id); err != nil {
		return Org{}, notFound(err)
	}
	return s.Org(ctx, id)
}

// SetStripeCustomer records the Stripe customer for an org.
func (s *Store) SetStripeCustomer(ctx context.Context, orgID, customerID string) error {
	_, err := s.pool.Exec(ctx, `UPDATE organizations SET stripe_customer_id = $2 WHERE id = $1`, orgID, customerID)
	return err
}

// SetOrgPlan changes an org's plan.
func (s *Store) SetOrgPlan(ctx context.Context, orgID, plan string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE organizations SET plan = $2 WHERE id = $1`, orgID, plan)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
