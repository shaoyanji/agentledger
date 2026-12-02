package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Agent is one hash chain.
type Agent struct {
	ID            string
	OrgID         string
	Name          string
	Chain         string
	Account       string
	PublicKey     string
	SigningKeyEnc []byte
	PublicToken   string
	HeadSeq       int64
	HeadHash      string
	CreatedAt     time.Time
}

// Entries is the number of entries in the agent's chain.
func (a Agent) Entries() int64 { return a.HeadSeq + 1 }

// NewAgent is the input to CreateAgent. Seal receives the generated agent id
// and returns the sealed signing seed bound to it.
type NewAgent struct {
	ID        string
	Name      string
	Chain     string
	Account   string
	PublicKey string
	SealedKey []byte
}

const agentCols = `id, org_id, name, chain, account, public_key, signing_key_enc, coalesce(public_token, ''), head_seq, head_hash, created_at`

func scanAgent(r pgx.Row) (Agent, error) {
	var a Agent
	err := r.Scan(&a.ID, &a.OrgID, &a.Name, &a.Chain, &a.Account, &a.PublicKey, &a.SigningKeyEnc, &a.PublicToken, &a.HeadSeq, &a.HeadHash, &a.CreatedAt)
	return a, err
}

// CreateAgent adds an agent, enforcing maxAgents (0 = unlimited) under a lock
// on the org row so concurrent creates cannot exceed the plan.
func (s *Store) CreateAgent(ctx context.Context, orgID string, in NewAgent, maxAgents int) (Agent, error) {
	var a Agent
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT id FROM organizations WHERE id = $1 FOR UPDATE`, orgID).Scan(new(string)); err != nil {
			return notFound(err)
		}
		if maxAgents > 0 {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM agents WHERE org_id = $1`, orgID).Scan(&n); err != nil {
				return err
			}
			if n >= maxAgents {
				return ErrAgentLimit
			}
		}
		var err error
		a, err = scanAgent(tx.QueryRow(ctx, `INSERT INTO agents (id, org_id, name, chain, account, public_key, signing_key_enc)
			VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING `+agentCols,
			in.ID, orgID, in.Name, in.Chain, in.Account, in.PublicKey, in.SealedKey))
		if uniqueViolation(err, "agents_org_id_name_key") {
			return ErrNameTaken
		}
		return err
	})
	return a, err
}

// Agents lists an org's agents.
func (s *Store) Agents(ctx context.Context, orgID string) ([]Agent, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+agentCols+` FROM agents WHERE org_id = $1 ORDER BY created_at, name`, orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Agent, error) { return scanAgent(r) })
}

// CountAgents counts an org's agents.
func (s *Store) CountAgents(ctx context.Context, orgID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM agents WHERE org_id = $1`, orgID).Scan(&n)
	return n, err
}

// Agent returns one agent of an org.
func (s *Store) Agent(ctx context.Context, orgID, agentID string) (Agent, error) {
	a, err := scanAgent(s.pool.QueryRow(ctx, `SELECT `+agentCols+` FROM agents WHERE org_id = $1 AND id = $2`, orgID, agentID))
	return a, notFound(err)
}

// AgentByPublicToken resolves a public verification link. It is the only
// lookup not scoped by org: the token is the capability.
func (s *Store) AgentByPublicToken(ctx context.Context, token string) (Agent, error) {
	if token == "" {
		return Agent{}, ErrNotFound
	}
	a, err := scanAgent(s.pool.QueryRow(ctx, `SELECT `+agentCols+` FROM agents WHERE public_token = $1`, token))
	return a, notFound(err)
}

// SetPublicToken enables (token != "") or disables public sharing.
func (s *Store) SetPublicToken(ctx context.Context, orgID, agentID, token string) error {
	var t *string
	if token != "" {
		t = &token
	}
	tag, err := s.pool.Exec(ctx, `UPDATE agents SET public_token = $3 WHERE org_id = $1 AND id = $2`, orgID, agentID, t)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// APIKey is a machine credential bound to one agent.
type APIKey struct {
	ID         string
	OrgID      string
	AgentID    string
	AgentName  string
	Name       string
	Prefix     string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	RevokedAt  *time.Time
}

// CreateAPIKey stores a key hash. The agent must belong to the org.
func (s *Store) CreateAPIKey(ctx context.Context, orgID, agentID, name, prefix string, hash []byte, createdBy string) (APIKey, error) {
	var k APIKey
	var by *string
	if createdBy != "" {
		by = &createdBy
	}
	err := s.pool.QueryRow(ctx, `INSERT INTO api_keys (org_id, agent_id, name, prefix, key_hash, created_by)
		SELECT org_id, id, $3, $4, $5, $6 FROM agents WHERE org_id = $1 AND id = $2
		RETURNING id, org_id, agent_id, name, prefix, created_at`, orgID, agentID, name, prefix, hash, by).
		Scan(&k.ID, &k.OrgID, &k.AgentID, &k.Name, &k.Prefix, &k.CreatedAt)
	return k, notFound(err)
}

// APIKeys lists an org's keys, newest first.
func (s *Store) APIKeys(ctx context.Context, orgID string) ([]APIKey, error) {
	rows, err := s.pool.Query(ctx, `SELECT k.id, k.org_id, k.agent_id, a.name, k.name, k.prefix, k.created_at, k.last_used_at, k.revoked_at
		FROM api_keys k JOIN agents a ON a.org_id = k.org_id AND a.id = k.agent_id
		WHERE k.org_id = $1 ORDER BY k.created_at DESC`, orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (APIKey, error) {
		var k APIKey
		err := r.Scan(&k.ID, &k.OrgID, &k.AgentID, &k.AgentName, &k.Name, &k.Prefix, &k.CreatedAt, &k.LastUsedAt, &k.RevokedAt)
		return k, err
	})
}

// RevokeAPIKey revokes a key of the org. Revoking twice is a no-op.
func (s *Store) RevokeAPIKey(ctx context.Context, orgID, keyID string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE api_keys SET revoked_at = coalesce(revoked_at, $3) WHERE org_id = $1 AND id = $2`, orgID, keyID, s.now())
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// KeyAuth is what an API key authenticates as.
type KeyAuth struct {
	KeyID   string
	OrgID   string
	AgentID string
}

// AuthenticateAPIKey resolves a live (unrevoked) key by its hash and touches
// last_used_at at most once a minute.
func (s *Store) AuthenticateAPIKey(ctx context.Context, hash []byte) (KeyAuth, error) {
	var k KeyAuth
	now := s.now()
	err := s.pool.QueryRow(ctx, `SELECT id, org_id, agent_id FROM api_keys WHERE key_hash = $1 AND revoked_at IS NULL`, hash).
		Scan(&k.KeyID, &k.OrgID, &k.AgentID)
	if err != nil {
		return KeyAuth{}, notFound(err)
	}
	_, _ = s.pool.Exec(ctx, `UPDATE api_keys SET last_used_at = $2::timestamptz WHERE id = $1
		AND (last_used_at IS NULL OR last_used_at < $2::timestamptz - interval '1 minute')`, k.KeyID, now)
	return k, nil
}
