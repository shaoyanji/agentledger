package sign

import (
	"path/filepath"
	"testing"
)

func TestGenerateAndSignVerify(t *testing.T) {
	kp, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("hello ledger")
	sig := kp.Sign(msg)
	if err := Verify(kp.PublicHex(), msg, sig); err != nil {
		t.Fatalf("signature should verify: %v", err)
	}
}

func TestVerifyRejectsWrongMessage(t *testing.T) {
	kp, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	sig := kp.Sign([]byte("original"))
	if err := Verify(kp.PublicHex(), []byte("tampered"), sig); err == nil {
		t.Fatal("expected verification to fail for a different message")
	}
}

func TestVerifyRejectsWrongKey(t *testing.T) {
	a, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	b, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	sig := a.Sign([]byte("msg"))
	if err := Verify(b.PublicHex(), []byte("msg"), sig); err == nil {
		t.Fatal("expected verification to fail under a different key")
	}
}

func TestVerifyRejectsMalformedInput(t *testing.T) {
	kp, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	sig := kp.Sign([]byte("msg"))
	if err := Verify("not-hex", []byte("msg"), sig); err == nil {
		t.Error("expected an error for a non-hex public key")
	}
	if err := Verify("abcd", []byte("msg"), sig); err == nil {
		t.Error("expected an error for a short public key")
	}
	if err := Verify(kp.PublicHex(), []byte("msg"), "zzzz"); err == nil {
		t.Error("expected an error for a non-hex signature")
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	kp, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "sub", "identity.key")
	if err := kp.Save(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.PublicHex() != kp.PublicHex() {
		t.Fatalf("public key changed across save/load")
	}
	// A signature from the loaded key must verify under the original public key.
	sig := loaded.Sign([]byte("msg"))
	if err := Verify(kp.PublicHex(), []byte("msg"), sig); err != nil {
		t.Fatalf("loaded key signs differently: %v", err)
	}
}

func TestLoadRejectsBadSeed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.key")
	if err := writeTestFile(path, "not-a-seed"); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected an error for a malformed seed")
	}
	if _, err := Load(filepath.Join(dir, "missing.key")); err == nil {
		t.Fatal("expected an error for a missing file")
	}
}
