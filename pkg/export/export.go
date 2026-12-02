// Package export builds and verifies signed ledger exports.
package export

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/shaoyanji/agentledger/pkg/ledger"
	"github.com/shaoyanji/agentledger/pkg/merkle"
	"github.com/shaoyanji/agentledger/pkg/sign"
)

// Version is the export document format version.
const Version = "0.1.0"

// Document is the signed, portable form of a ledger.
type Document struct {
	Version   string          `json:"version"`
	Agent     string          `json:"agent"`
	Chain     string          `json:"chain,omitempty"`
	Account   string          `json:"account,omitempty"`
	Generated time.Time       `json:"generated"`
	Entries   []ledger.Entry  `json:"entries"`
	Totals    []ledger.Totals `json:"totals"`
	// MerkleRoot is the RFC 6962 root over every entry hash, so a single entry
	// can be proven to belong to this document without shipping the whole file.
	MerkleRoot string `json:"merkle_root,omitempty"`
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
	entries := l.Entries()
	doc := &Document{
		Version:   Version,
		Agent:     agent,
		Chain:     chainName,
		Account:   account,
		Generated: time.Now().UTC(),
		Entries:   entries,
		Totals:    l.Totals(),
	}
	if len(entries) > 0 {
		root, err := merkle.Root(entryHashes(entries))
		if err != nil {
			return nil, err
		}
		doc.MerkleRoot = root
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

// Verify checks the hash chain, the totals, the Merkle root, the digest and
// (when present) the signature. It returns a list of problems; an empty list
// means the export is sound.
func (d *Document) Verify() []string {
	var problems []string

	// 1. Recompute every entry hash and check the chain links. This catches an
	//    edited amount even when the digest has been recomputed to match.
	problems = append(problems, ledger.VerifyEntries(d.Entries)...)

	// 2. Confirm the summary agrees with the detail.
	if len(d.Totals) > 0 || len(d.Entries) > 0 {
		want := ledger.TotalsOf(d.Entries)
		if !totalsEqual(want, d.Totals) {
			problems = append(problems, "totals do not match the entries in this document")
		}
	}

	// 3. Recompute the Merkle root when the document carries one.
	if d.MerkleRoot != "" {
		if len(d.Entries) == 0 {
			problems = append(problems, "merkle_root is set but there are no entries")
		} else if root, err := merkle.Root(entryHashes(d.Entries)); err != nil {
			problems = append(problems, "merkle_root: "+err.Error())
		} else if root != d.MerkleRoot {
			problems = append(problems, "merkle_root does not match the entries in this document")
		}
	}

	// 4. Recompute the digest over entries+totals.
	got, err := d.computeDigest()
	if err != nil {
		return append(problems, "digest: "+err.Error())
	}
	if got != d.Digest {
		problems = append(problems, "digest does not match the entries and totals in this document")
	}

	// 5. Check the signature when one is present.
	if d.Signature != "" || d.PublicKey != "" {
		if d.Signature == "" || d.PublicKey == "" {
			problems = append(problems, "signature is incomplete (need both public_key and signature)")
		} else if err := sign.Verify(d.PublicKey, []byte(d.Digest), d.Signature); err != nil {
			problems = append(problems, "signature: "+err.Error())
		}
	}

	return problems
}

// Proof returns a Merkle inclusion proof for the entry at index, so a third
// party can confirm one line item belongs to this document's root.
func (d *Document) Proof(index int) (*merkle.Proof, error) {
	if len(d.Entries) == 0 {
		return nil, merkle.ErrEmptyTree
	}
	return merkle.BuildProof(entryHashes(d.Entries), index)
}

func entryHashes(entries []ledger.Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Hash
	}
	return out
}

func totalsEqual(a, b []ledger.Totals) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (d *Document) computeDigest() (string, error) {
	payload := struct {
		Agent      string          `json:"agent"`
		Chain      string          `json:"chain,omitempty"`
		Account    string          `json:"account,omitempty"`
		Entries    []ledger.Entry  `json:"entries"`
		Totals     []ledger.Totals `json:"totals"`
		MerkleRoot string          `json:"merkle_root,omitempty"`
	}{d.Agent, d.Chain, d.Account, d.Entries, d.Totals, d.MerkleRoot}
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
