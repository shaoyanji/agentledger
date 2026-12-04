// Package secure holds the small cryptographic primitives the service relies
// on: random tokens, API keys, password hashing and sealed signing keys.
package secure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// Token returns n random bytes encoded as unpadded base64url.
func Token(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("secure: crypto/rand failed: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Hash is sha256 of s. Used for values that are already high-entropy
// (API keys, session tokens), where a slow KDF adds nothing.
func Hash(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

// Equal compares two strings in constant time.
func Equal(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// APIKeyPrefix starts every live API key.
const APIKeyPrefix = "alg_live_"

// apiKeyBodyLen is the length of the base64url body (32 random bytes).
const apiKeyBodyLen = 43

// NewAPIKey returns a fresh key, the short display prefix kept in the
// database, and the sha256 that is the only thing stored.
func NewAPIKey() (key, display string, hash []byte) {
	key = APIKeyPrefix + Token(32)
	return key, key[:len(APIKeyPrefix)+4], Hash(key)
}

// WellFormedAPIKey rejects obviously malformed keys before touching the DB.
func WellFormedAPIKey(key string) bool {
	body, ok := strings.CutPrefix(key, APIKeyPrefix)
	if !ok || len(body) != apiKeyBodyLen {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(body)
	return err == nil
}

// Box seals small secrets (agent signing seeds) with AES-256-GCM.
type Box struct{ aead cipher.AEAD }

// ErrOpen is returned when a sealed value fails authentication.
var ErrOpen = errors.New("secure: cannot open sealed value")

// NewBox builds a Box from a base64 (std or url) 32-byte key.
func NewBox(keyB64 string) (*Box, error) {
	key, err := decodeKey(keyB64)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

func decodeKey(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil && len(b) == 32 {
			return b, nil
		}
	}
	return nil, fmt.Errorf("secure: master key must be 32 bytes, base64 encoded")
}

// Seal encrypts plaintext bound to aad (e.g. the agent id).
func (b *Box) Seal(plaintext, aad []byte) []byte {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic("secure: crypto/rand failed: " + err.Error())
	}
	return b.aead.Seal(nonce, nonce, plaintext, aad)
}

// Open decrypts a value produced by Seal with the same aad.
func (b *Box) Open(sealed, aad []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n {
		return nil, ErrOpen
	}
	out, err := b.aead.Open(nil, sealed[:n], sealed[n:], aad)
	if err != nil {
		return nil, ErrOpen
	}
	return out, nil
}

// UUID returns a random RFC 4122 version 4 UUID.
func UUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("secure: crypto/rand failed: " + err.Error())
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
