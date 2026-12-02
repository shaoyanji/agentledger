// Package sign provides detached ed25519 signing over ledger entry hashes.
package sign

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Keypair is an ed25519 identity used to sign ledger exports.
type Keypair struct {
	Public  ed25519.PublicKey
	Private ed25519.PrivateKey
}

// Generate creates a new random keypair.
func Generate() (*Keypair, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &Keypair{Public: pub, Private: priv}, nil
}

// PublicHex returns the public key as hex.
func (k *Keypair) PublicHex() string { return hex.EncodeToString(k.Public) }

// Sign returns the hex signature over msg.
func (k *Keypair) Sign(msg []byte) string {
	return hex.EncodeToString(ed25519.Sign(k.Private, msg))
}

// Verify checks a hex signature over msg against a hex public key.
func Verify(pubHex string, msg []byte, sigHex string) error {
	pub, err := hex.DecodeString(pubHex)
	if err != nil {
		return fmt.Errorf("sign: bad public key: %w", err)
	}
	if len(pub) != ed25519.PublicKeySize {
		return errors.New("sign: public key has wrong length")
	}
	sig, err := hex.DecodeString(sigHex)
	if err != nil {
		return fmt.Errorf("sign: bad signature: %w", err)
	}
	if !ed25519.Verify(ed25519.PublicKey(pub), msg, sig) {
		return errors.New("sign: signature does not verify")
	}
	return nil
}

// Save writes the private key seed to path with 0600 permissions.
func (k *Keypair) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(hex.EncodeToString(k.Private.Seed())), 0o600)
}

// Load reads a keypair from a seed file written by Save.
func Load(path string) (*Keypair, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	seed, err := hex.DecodeString(string(trimSpace(b)))
	if err != nil {
		return nil, fmt.Errorf("sign: bad seed file: %w", err)
	}
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("sign: seed has wrong length")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	return &Keypair{Public: priv.Public().(ed25519.PublicKey), Private: priv}, nil
}

func trimSpace(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r' || b[len(b)-1] == ' ') {
		b = b[:len(b)-1]
	}
	return b
}
