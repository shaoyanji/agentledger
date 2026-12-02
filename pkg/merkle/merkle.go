// Package merkle builds Merkle roots over ledger entry hashes and produces
// inclusion proofs for individual entries.
//
// The construction follows RFC 6962 (Certificate Transparency): leaves are
// domain-separated with a 0x00 prefix and internal nodes with 0x01, and an
// unpaired node is promoted rather than duplicated. That rules out the classic
// second-preimage attack where a forged tree reuses an internal node as a leaf.
package merkle

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
)

// ErrEmptyTree is returned when a root is requested for no leaves.
var ErrEmptyTree = errors.New("merkle: tree has no leaves")

// ErrBadProof is returned when an inclusion proof does not verify.
var ErrBadProof = errors.New("merkle: inclusion proof does not verify")

// leafHash domain-separates a leaf.
func leafHash(entryHash string) [32]byte {
	h := sha256.New()
	h.Write([]byte{0x00})
	h.Write([]byte(entryHash))
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// nodeHash domain-separates an internal node.
func nodeHash(l, r [32]byte) [32]byte {
	h := sha256.New()
	h.Write([]byte{0x01})
	h.Write(l[:])
	h.Write(r[:])
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// Step is one level of an audit path: the sibling hash and which side it sits
// on. Recording the side explicitly (rather than inferring it from the index)
// keeps proofs correct when an unpaired node is promoted up a level.
type Step struct {
	Hash string `json:"hash"`
	// Left is true when the sibling is the left child, i.e. the running hash
	// is the right child at this level.
	Left bool `json:"left"`
}

// Proof is the audit path for one leaf, ordered from the leaf upward.
type Proof struct {
	// Index is the leaf's position in the tree.
	Index int `json:"index"`
	// Leaf is the hex entry hash at that position.
	Leaf string `json:"leaf"`
	// Path is the audit path from the leaf to the root.
	Path []Step `json:"path"`
	// Root is the root the proof was built against.
	Root string `json:"root"`
}

// Root computes the Merkle root over the given entry hashes (hex strings, as
// stored in ledger.Entry.Hash).
func Root(entryHashes []string) (string, error) {
	if len(entryHashes) == 0 {
		return "", ErrEmptyTree
	}
	level := make([][32]byte, len(entryHashes))
	for i, h := range entryHashes {
		level[i] = leafHash(h)
	}
	for len(level) > 1 {
		next := make([][32]byte, 0, (len(level)+1)/2)
		for i := 0; i < len(level); i += 2 {
			if i+1 == len(level) {
				// Promote the unpaired node unchanged.
				next = append(next, level[i])
				continue
			}
			next = append(next, nodeHash(level[i], level[i+1]))
		}
		level = next
	}
	return hex.EncodeToString(level[0][:]), nil
}

// BuildProof returns an inclusion proof for the leaf at index.
func BuildProof(entryHashes []string, index int) (*Proof, error) {
	if len(entryHashes) == 0 {
		return nil, ErrEmptyTree
	}
	if index < 0 || index >= len(entryHashes) {
		return nil, fmt.Errorf("merkle: index %d out of range [0,%d)", index, len(entryHashes))
	}
	level := make([][32]byte, len(entryHashes))
	for i, h := range entryHashes {
		level[i] = leafHash(h)
	}
	var path []Step
	idx := index
	for len(level) > 1 {
		next := make([][32]byte, 0, (len(level)+1)/2)
		for i := 0; i < len(level); i += 2 {
			if i+1 == len(level) {
				next = append(next, level[i])
				continue
			}
			next = append(next, nodeHash(level[i], level[i+1]))
		}
		// Record the sibling of idx at this level, when it has one.
		if idx%2 == 0 {
			if idx+1 < len(level) {
				path = append(path, Step{Hash: hex.EncodeToString(level[idx+1][:]), Left: false})
			}
		} else {
			path = append(path, Step{Hash: hex.EncodeToString(level[idx-1][:]), Left: true})
		}
		idx /= 2
		level = next
	}
	root, err := Root(entryHashes)
	if err != nil {
		return nil, err
	}
	return &Proof{Index: index, Leaf: entryHashes[index], Path: path, Root: root}, nil
}

// Verify checks that the proof reconstructs the root it claims.
func (p *Proof) Verify() error {
	if p.Root == "" {
		return fmt.Errorf("%w: proof has no root", ErrBadProof)
	}
	cur := leafHash(p.Leaf)
	for _, step := range p.Path {
		b, err := hex.DecodeString(step.Hash)
		if err != nil || len(b) != 32 {
			return fmt.Errorf("%w: malformed sibling hash", ErrBadProof)
		}
		var sib [32]byte
		copy(sib[:], b)
		if step.Left {
			cur = nodeHash(sib, cur)
		} else {
			cur = nodeHash(cur, sib)
		}
	}
	if hex.EncodeToString(cur[:]) != p.Root {
		return ErrBadProof
	}
	return nil
}
