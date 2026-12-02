package merkle

import (
	"encoding/hex"
	"testing"
)

func hashes(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = hex.EncodeToString([]byte{byte(i), byte(i >> 8), 0xaa, 0xbb})
	}
	return out
}

func TestRootIsDeterministic(t *testing.T) {
	h := hashes(5)
	a, err := Root(h)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Root(h)
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatalf("root not deterministic: %s vs %s", a, b)
	}
	if len(a) != 64 {
		t.Fatalf("root length = %d, want 64 hex chars", len(a))
	}
}

func TestRootRejectsEmpty(t *testing.T) {
	if _, err := Root(nil); err == nil {
		t.Fatal("expected an error for an empty tree")
	}
}

func TestSingleLeafRootIsLeafHash(t *testing.T) {
	h := hashes(1)
	root, err := Root(h)
	if err != nil {
		t.Fatal(err)
	}
	want := leafHash(h[0])
	if root != hex.EncodeToString(want[:]) {
		t.Fatalf("single-leaf root = %s, want the leaf hash", root)
	}
}

func TestRootChangesWithAnyLeaf(t *testing.T) {
	base, err := Root(hashes(8))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		h := hashes(8)
		h[i] = hex.EncodeToString([]byte("tampered"))
		got, err := Root(h)
		if err != nil {
			t.Fatal(err)
		}
		if got == base {
			t.Fatalf("root unchanged after tampering with leaf %d", i)
		}
	}
}

func TestProofsVerifyForEveryLeaf(t *testing.T) {
	// Cover even and odd sizes, including the promoted-node case.
	for _, n := range []int{1, 2, 3, 4, 5, 7, 8, 9, 16, 17} {
		h := hashes(n)
		for i := 0; i < n; i++ {
			p, err := BuildProof(h, i)
			if err != nil {
				t.Fatalf("n=%d i=%d: %v", n, i, err)
			}
			if err := p.Verify(); err != nil {
				t.Fatalf("n=%d i=%d: proof failed: %v", n, i, err)
			}
		}
	}
}

func TestProofRejectsWrongLeaf(t *testing.T) {
	h := hashes(6)
	p, err := BuildProof(h, 2)
	if err != nil {
		t.Fatal(err)
	}
	p.Leaf = hex.EncodeToString([]byte("not-the-leaf"))
	if err := p.Verify(); err == nil {
		t.Fatal("expected a forged leaf to fail")
	}
}

func TestProofRejectsTamperedPath(t *testing.T) {
	h := hashes(6)
	p, err := BuildProof(h, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Path) == 0 {
		t.Fatal("expected a non-empty path")
	}
	p.Path[0].Hash = hex.EncodeToString(make([]byte, 32))
	if err := p.Verify(); err == nil {
		t.Fatal("expected a tampered path to fail")
	}
}

func TestProofRejectsFlippedSide(t *testing.T) {
	h := hashes(6)
	p, err := BuildProof(h, 2)
	if err != nil {
		t.Fatal(err)
	}
	p.Path[0].Left = !p.Path[0].Left
	if err := p.Verify(); err == nil {
		t.Fatal("expected a flipped sibling side to fail")
	}
}

func TestProofRejectsWrongRoot(t *testing.T) {
	h := hashes(6)
	p, err := BuildProof(h, 1)
	if err != nil {
		t.Fatal(err)
	}
	p.Root = hex.EncodeToString(make([]byte, 32))
	if err := p.Verify(); err == nil {
		t.Fatal("expected a wrong root to fail")
	}
}

func TestBuildProofOutOfRange(t *testing.T) {
	h := hashes(3)
	if _, err := BuildProof(h, 3); err == nil {
		t.Fatal("expected an out-of-range error")
	}
	if _, err := BuildProof(h, -1); err == nil {
		t.Fatal("expected an out-of-range error")
	}
}
