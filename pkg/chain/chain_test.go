package chain

import "testing"

func TestParseSpec(t *testing.T) {
	a, err := ParseSpec("hedera:testnet:0.0.1234")
	if err != nil {
		t.Fatal(err)
	}
	if a.Name() != "hedera" || a.AccountID() != "0.0.1234" {
		t.Errorf("got %s/%s", a.Name(), a.AccountID())
	}

	l, err := ParseSpec("local:agent-7")
	if err != nil {
		t.Fatal(err)
	}
	if l.Name() != "local" || l.AccountID() != "agent-7" {
		t.Errorf("got %s/%s", l.Name(), l.AccountID())
	}

	if _, err := ParseSpec("hedera:testnet"); err == nil {
		t.Error("expected an error for an incomplete hedera spec")
	}
	if _, err := ParseSpec("solana:devnet:x"); err == nil {
		t.Error("expected an error for an unknown adapter")
	}
}

func TestHederaReceiptBuildsExplorerURL(t *testing.T) {
	h := Hedera{Network: "testnet", Account: "0.0.1234"}
	r, err := h.Receipt("0.0.1234@1700000000.000000000")
	if err != nil {
		t.Fatal(err)
	}
	want := "https://hashscan.io/testnet/transaction/0.0.1234@1700000000.000000000"
	if r.ExplorerURL != want {
		t.Errorf("explorer url = %q, want %q", r.ExplorerURL, want)
	}
	if r.Network != "hedera-testnet" {
		t.Errorf("network = %q", r.Network)
	}
}

func TestHederaRequiresAccount(t *testing.T) {
	if _, err := (Hedera{Network: "testnet"}).Receipt("0.0.1@1.1"); err == nil {
		t.Error("expected an error when the account id is missing")
	}
}
