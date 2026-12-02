// Package export builds and verifies signed ledger exports.
package export

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/shaoyanji/agentledger/internal/ledger"
	"github.com/shaoyanji/agentledger/internal/sign"
)

// Document is the signed, portable form of a ledger.
type Document struct {
	Version   string          `json:"version"`
	Agent     string          `json:"agent"`
	Chain     string          `json:"chain,omitempty"`
	Account   string          `json:"account,omitempty"`
	Generated time.Time       `json:"generated"`
	Entries   []ledger.Entry  `json:"entries"`
	Totals    []ledger.Totals `json:"totals"`
	// Digest is the sha256 over the canonical entries+totals payload.
	Digest string `json:"digest"`
	// PublicKey is the hex ed25519 public key of the exporter.
	PublicKey string `json:"public_key,omitempty"`
	// Signature is the hex ed25519 signature over Digest.
	Signature string `json:"signature,omitempty"`
}

// Build assembles a document from a ledger.
func Build(agent, chainName, account string, l *ledger.Ledger) (*Document, error) {
	if err := l.Verify(); err != nil {
		return nil, err
	}
	doc := &Document{
		Version:   "0.0.1",
		Agent:     agent,
		Chain:     chainName,
		Account:   account,
		Generated: time.Now().UTC(),
		Entries:   l.Entries(),
		Totals:    l.Totals(),
	}
	d, err := doc.computeDigest()
	if err != nil {
		return nil, err
	}
	doc.Digest = d
	return doc, nil
}

// Sign attaches a signature to the document.
func (d *Document) Sign(kp *sign.Keypair) error {
	if d.Digest == "" {
		return errors.New("export: document has no digest")
	}
	d.PublicKey = kp.PublicHex()
	d.Signature = kp.Sign([]byte(d.Digest))
	return nil
}

// Verify checks the hash chain, the digest and (when present) the signature.
// It returns a list of problems; an empty list means the export is sound.
func (d *Document) Verify() []string {
	var problems []string

	// 1. Recompute the chain from the entries themselves.
	var prev string
	for i, e := range d.Entries {
		if e.Seq != uint64(i) {
			problems = append(problems, fmt.Sprintf("entry %d: seq is %d", i, e.Seq))
		}
		if e.PrevHash != prev {
			problems = append(problems, fmt.Sprintf("entry %d: prev_hash does not link to entry %d", i, i-1))
		}
		prev = e.Hash
	}

	// 2. Recompute the digest over entries+totals.
	got, err := d.computeDigest()
	if err != nil {
		return append(problems, "digest: "+err.Error())
	}
	if got != d.Digest {
		problems = append(problems, "digest does not match the entries and totals in this document")
	}

	// 3. Check the signature when one is present.
	if d.Signature != "" || d.PublicKey != "" {
		if d.Signature == "" || d.PublicKey == "" {
			problems = append(problems, "signature is incomplete (need both public_key and signature)")
		} else if err := sign.Verify(d.PublicKey, []byte(d.Digest), d.Signature); err != nil {
			problems = append(problems, "signature: "+err.Error())
		}
	}

	return problems
}

func (d *Document) computeDigest() (string, error) {
	payload := struct {
		Agent   string          `json:"agent"`
		Chain   string          `json:"chain,omitempty"`
		Account string          `json:"account,omitempty"`
		Entries []ledger.Entry  `json:"entries"`
		Totals  []ledger.Totals `json:"totals"`
	}{d.Agent, d.Chain, d.Account, d.Entries, d.Totals}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// Parse decodes a document from JSON.
func Parse(b []byte) (*Document, error) {
	var d Document
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, fmt.Errorf("export: parse: %w", err)
	}
	return &d, nil
}
