package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/shaoyanji/agentledger/pkg/ledger"
)

// MetricEntries is the usage_events metric for appended ledger entries.
const MetricEntries = "entries"

// NewEntry is one entry to append. Amount is already integer micro-units.
type NewEntry struct {
	Kind           ledger.Kind
	Amount         int64
	Currency       string
	Category       string
	Memo           string
	Ref            string
	IdempotencyKey string
}

// Fingerprint identifies the content of an entry for idempotency checks.
func (e NewEntry) Fingerprint() []byte {
	b, _ := json.Marshal([]any{e.Kind, e.Amount, e.Currency, e.Category, e.Memo, e.Ref})
	h := sha256.Sum256(b)
	return h[:]
}

// AppendResult is the stored entry for one input, and whether it already
// existed (an idempotent retry).
type AppendResult struct {
	Entry          ledger.Entry
	IdempotencyKey string
	Replayed       bool
}

// QuotaError reports a plan's monthly entry cap.
type QuotaError struct {
	Limit, Used, Requested int64
}

func (e *QuotaError) Error() string {
	return fmt.Sprintf("monthly entry limit reached: %d of %d used, %d requested", e.Used, e.Limit, e.Requested)
}

// MonthStart is the first instant of t's UTC calendar month.
func MonthStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// AppendEntries appends a batch to one agent's chain, all or nothing.
//
// The agent row is locked FOR UPDATE, so writers to one agent are serialised
// while different agents proceed in parallel. Each new entry is chained by
// ledger.Seal — the same code the CLI uses — never by SQL. Entries whose
// idempotency key already exists with the same content are returned as
// replays and not re-appended or re-billed; a key reused with different
// content fails the whole batch with ErrIdempotencyReuse. monthlyCap > 0
// enforces the plan's entry limit (counting only new entries).
func (s *Store) AppendEntries(ctx context.Context, orgID, agentID, keyID string, in []NewEntry, monthlyCap int64) ([]AppendResult, error) {
	if len(in) == 0 {
		return nil, nil
	}
	seen := map[string]bool{}
	for _, e := range in {
		if seen[e.IdempotencyKey] {
			return nil, fmt.Errorf("%w: %q appears twice in the batch", ErrIdempotencyReuse, e.IdempotencyKey)
		}
		seen[e.IdempotencyKey] = true
	}
	var keyRef *string
	if keyID != "" {
		keyRef = &keyID
	}
	var out []AppendResult
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		out = make([]AppendResult, len(in))
		if monthlyCap > 0 {
			// Lock order is always org then agent (CreateAgent locks org only).
			if err := tx.QueryRow(ctx, `SELECT id FROM organizations WHERE id = $1 FOR UPDATE`, orgID).Scan(new(string)); err != nil {
				return notFound(err)
			}
		}
		var headSeq int64
		var headHash string
		if err := tx.QueryRow(ctx, `SELECT head_seq, head_hash FROM agents WHERE org_id = $1 AND id = $2 FOR UPDATE`,
			orgID, agentID).Scan(&headSeq, &headHash); err != nil {
			return notFound(err)
		}

		keys := make([]string, len(in))
		for i, e := range in {
			keys[i] = e.IdempotencyKey
		}
		rows, err := tx.Query(ctx, `SELECT idempotency_key, request_fingerprint, `+entryCols+`
			FROM ledger_entries WHERE org_id = $1 AND agent_id = $2 AND idempotency_key = ANY($3)`, orgID, agentID, keys)
		if err != nil {
			return err
		}
		type prior struct {
			fp []byte
			e  ledger.Entry
		}
		existing := map[string]prior{}
		for rows.Next() {
			var k string
			var p prior
			dest := append([]any{&k, &p.fp}, entryDest(&p.e)...)
			if err := rows.Scan(dest...); err != nil {
				rows.Close()
				return err
			}
			existing[k] = p
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		fresh := 0
		for i, e := range in {
			if p, ok := existing[e.IdempotencyKey]; ok {
				if string(p.fp) != string(e.Fingerprint()) {
					return fmt.Errorf("%w: %q", ErrIdempotencyReuse, e.IdempotencyKey)
				}
				out[i] = AppendResult{Entry: p.e, IdempotencyKey: e.IdempotencyKey, Replayed: true}
				continue
			}
			fresh++
		}
		if fresh == 0 {
			return nil
		}
		now := s.now()
		if monthlyCap > 0 {
			var used int64
			if err := tx.QueryRow(ctx, `SELECT coalesce(sum(quantity), 0) FROM usage_events
				WHERE org_id = $1 AND metric = $2 AND occurred_at >= $3`, orgID, MetricEntries, MonthStart(now)).Scan(&used); err != nil {
				return err
			}
			if used+int64(fresh) > monthlyCap {
				return &QuotaError{Limit: monthlyCap, Used: used, Requested: int64(fresh)}
			}
		}

		type totKey struct{ cur, kind string }
		totals := map[totKey]int64{}
		trows, err := tx.Query(ctx, `SELECT currency, kind, amount_micros FROM agent_totals WHERE agent_id = $1`, agentID)
		if err != nil {
			return err
		}
		for trows.Next() {
			var k totKey
			var v int64
			if err := trows.Scan(&k.cur, &k.kind, &v); err != nil {
				trows.Close()
				return err
			}
			totals[k] = v
		}
		trows.Close()
		if err := trows.Err(); err != nil {
			return err
		}
		changed := map[totKey]bool{}
		for i, e := range in {
			if out[i].Replayed {
				continue
			}
			k := totKey{e.Currency, string(e.Kind)}
			if e.Amount > math.MaxInt64-totals[k] {
				return fmt.Errorf("%w: entry %d (%s %s)", ErrTotalsOverflow, i, e.Currency, e.Kind)
			}
			totals[k] += e.Amount
			changed[k] = true
		}

		batch := &pgx.Batch{}
		for k := range changed {
			batch.Queue(`INSERT INTO agent_totals (org_id, agent_id, currency, kind, amount_micros) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (agent_id, currency, kind) DO UPDATE SET amount_micros = excluded.amount_micros`,
				orgID, agentID, k.cur, k.kind, totals[k])
		}
		for i, e := range in {
			if out[i].Replayed {
				continue
			}
			sealed, err := ledger.Seal(ledger.Entry{
				Time: now, Kind: e.Kind, Amount: e.Amount, Currency: e.Currency,
				Category: e.Category, Memo: e.Memo, Ref: e.Ref,
			}, uint64(headSeq+1), headHash)
			if err != nil {
				return fmt.Errorf("entry %d: %w", i, err)
			}
			batch.Queue(`INSERT INTO ledger_entries (org_id, agent_id, seq, time, kind, amount_micros, currency,
				category, memo, ref, prev_hash, hash, idempotency_key, request_fingerprint, api_key_id)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
				orgID, agentID, int64(sealed.Seq), sealed.Time, string(sealed.Kind), sealed.Amount, sealed.Currency,
				sealed.Category, sealed.Memo, sealed.Ref, sealed.PrevHash, sealed.Hash, e.IdempotencyKey, e.Fingerprint(), keyRef)
			headSeq, headHash = int64(sealed.Seq), sealed.Hash
			out[i] = AppendResult{Entry: sealed, IdempotencyKey: e.IdempotencyKey}
		}
		batch.Queue(`UPDATE agents SET head_seq = $3, head_hash = $4 WHERE org_id = $1 AND id = $2`, orgID, agentID, headSeq, headHash)
		batch.Queue(`INSERT INTO usage_events (org_id, agent_id, api_key_id, metric, quantity, occurred_at, billable)
			SELECT $1, $2, $3, $4, $5, $6, EXISTS (SELECT 1 FROM subscriptions
				WHERE org_id = $1 AND status IN ('active', 'trialing', 'past_due'))`,
			orgID, agentID, keyRef, MetricEntries, fresh, now)
		return tx.SendBatch(ctx, batch).Close()
	})
	if err != nil {
		var qe *QuotaError
		if errors.As(err, &qe) || errors.Is(err, ErrIdempotencyReuse) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrTotalsOverflow) {
			return nil, err
		}
		if uniqueViolation(err, "") {
			// A concurrent request inserted the same key first; the retry will replay.
			return nil, fmt.Errorf("%w: concurrent request with the same key", ErrIdempotencyReuse)
		}
		return nil, err
	}
	return out, nil
}

const entryCols = `seq, time, kind, amount_micros, currency, category, memo, ref, prev_hash, hash`

func entryDest(e *ledger.Entry) []any {
	return []any{&e.Seq, &e.Time, &e.Kind, &e.Amount, &e.Currency, &e.Category, &e.Memo, &e.Ref, &e.PrevHash, &e.Hash}
}

func collectEntries(rows pgx.Rows) ([]ledger.Entry, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ledger.Entry, error) {
		var e ledger.Entry
		err := r.Scan(entryDest(&e)...)
		e.Time = e.Time.UTC()
		return e, err
	})
}

// AllEntries returns an agent's whole chain in order.
func (s *Store) AllEntries(ctx context.Context, orgID, agentID string) ([]ledger.Entry, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+entryCols+` FROM ledger_entries
		WHERE org_id = $1 AND agent_id = $2 ORDER BY seq`, orgID, agentID)
	if err != nil {
		return nil, err
	}
	return collectEntries(rows)
}

// EntryFilter narrows ListEntries.
type EntryFilter struct {
	Kind     string
	Category string
	Limit    int
	Offset   int
	Desc     bool
}

// ListEntries pages through an agent's entries.
func (s *Store) ListEntries(ctx context.Context, orgID, agentID string, f EntryFilter) ([]ledger.Entry, error) {
	order := "ASC"
	if f.Desc {
		order = "DESC"
	}
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 100
	}
	rows, err := s.pool.Query(ctx, `SELECT `+entryCols+` FROM ledger_entries
		WHERE org_id = $1 AND agent_id = $2
		  AND ($3 = '' OR kind = $3) AND ($4 = '' OR category = $4)
		ORDER BY seq `+order+` LIMIT $5 OFFSET $6`, orgID, agentID, f.Kind, f.Category, f.Limit, max(f.Offset, 0))
	if err != nil {
		return nil, err
	}
	return collectEntries(rows)
}
