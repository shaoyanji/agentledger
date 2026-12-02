package secure

import (
	"bytes"
	"strings"
	"testing"
)

var fast = Argon2Params{MemoryKiB: 64, Time: 1, Threads: 1}

func TestPasswordRoundTrip(t *testing.T) {
	h, err := HashPassword("correct horse battery", fast)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Fatalf("unexpected PHC string %q", h)
	}
	if ok, err := CheckPassword("correct horse battery", h); !ok || err != nil {
		t.Fatalf("want match, got %v %v", ok, err)
	}
	if ok, _ := CheckPassword("correct horse batterz", h); ok {
		t.Fatal("wrong password matched")
	}
	h2, _ := HashPassword("correct horse battery", fast)
	if h == h2 {
		t.Fatal("salt not random")
	}
}

func TestPasswordPolicy(t *testing.T) {
	if _, err := HashPassword("short", fast); err == nil {
		t.Fatal("short password accepted")
	}
	if _, err := HashPassword(strings.Repeat("a", MaxPasswordLen+1), fast); err == nil {
		t.Fatal("huge password accepted")
	}
}

func TestCheckPasswordRejectsMalformed(t *testing.T) {
	for _, h := range []string{"", "$bcrypt$x", "$argon2id$v=19$m=0,t=1,p=1$AAAA$AAAA", "$argon2id$v=19$m=99999999,t=1,p=1$AAAA$AAAA", "$argon2id$v=18$m=64,t=1,p=1$AAAA$AAAA"} {
		if ok, err := CheckPassword("whatever-long", h); ok || err == nil {
			t.Errorf("%q: want error", h)
		}
	}
}

func TestAPIKey(t *testing.T) {
	k, display, h := NewAPIKey()
	if !strings.HasPrefix(k, "alg_live_") || len(k) != len("alg_live_")+43 {
		t.Fatalf("bad key %q", k)
	}
	if !strings.HasPrefix(k, display) || len(display) != 13 {
		t.Fatalf("bad display %q", display)
	}
	if !bytes.Equal(h, Hash(k)) || len(h) != 32 {
		t.Fatal("hash mismatch")
	}
	if !WellFormedAPIKey(k) {
		t.Fatal("fresh key not well formed")
	}
	for _, bad := range []string{"", "alg_live_", "alg_test_" + k[9:], k + "x", k[:len(k)-1] + "!"} {
		if WellFormedAPIKey(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
	k2, _, _ := NewAPIKey()
	if k == k2 {
		t.Fatal("keys not random")
	}
}

func TestBox(t *testing.T) {
	if _, err := NewBox("dG9vIHNob3J0"); err == nil {
		t.Fatal("short key accepted")
	}
	b, err := NewBox("AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=")
	if err != nil {
		t.Fatal(err)
	}
	s := b.Seal([]byte("seed"), []byte("agent-1"))
	got, err := b.Open(s, []byte("agent-1"))
	if err != nil || string(got) != "seed" {
		t.Fatalf("open: %q %v", got, err)
	}
	if _, err := b.Open(s, []byte("agent-2")); err == nil {
		t.Fatal("opened with wrong associated data")
	}
	s[len(s)-1] ^= 1
	if _, err := b.Open(s, []byte("agent-1")); err == nil {
		t.Fatal("opened tampered ciphertext")
	}
	if _, err := b.Open([]byte{1, 2}, nil); err == nil {
		t.Fatal("opened short ciphertext")
	}
}

func TestEqual(t *testing.T) {
	if !Equal("abc", "abc") || Equal("abc", "abd") || Equal("abc", "ab") {
		t.Fatal("Equal broken")
	}
}

func TestUUID(t *testing.T) {
	u := UUID()
	if len(u) != 36 || u[14] != '4' || !strings.ContainsAny(u[19:20], "89ab") || u == UUID() {
		t.Fatalf("bad uuid %q", u)
	}
}
