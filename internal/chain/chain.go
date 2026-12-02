// Package chain defines the settlement adapter interface.
//
// v0.0.1 ships two adapters: a local file-backed one for development and a
// Hedera adapter that records transaction ids and builds HashScan explorer
// links. The Hedera adapter does not submit transactions yet; it is the seam
// where a real SDK-backed submitter drops in without touching the ledger.
package chain

import (
	"errors"
	"fmt"
	"strings"
)

// Receipt is what an adapter returns after settling a payment or cost.
type Receipt struct {
	// TxID is the on-chain transaction id, if any.
	TxID string `json:"tx_id,omitempty"`
	// ExplorerURL is a human-verifiable link to the transaction.
	ExplorerURL string `json:"explorer_url,omitempty"`
	// AccountID is the agent's own account on this chain.
	AccountID string `json:"account_id,omitempty"`
	// Network is the network name, e.g. "hedera-testnet".
	Network string `json:"network,omitempty"`
}

// Adapter settles and reports on an agent's account.
type Adapter interface {
	// Name identifies the adapter, e.g. "hedera".
	Name() string
	// AccountID returns the agent's own account identifier.
	AccountID() string
	// Receipt builds a receipt for a transaction id.
	Receipt(txID string) (Receipt, error)
}

// ErrNotConfigured is returned when an adapter lacks required configuration.
var ErrNotConfigured = errors.New("chain: adapter is not configured")

// Hedera is a HashScan-link-building adapter for Hedera.
//
// HashScan URLs are deterministic from (network, tx id), so a ledger entry can
// carry a link a judge can click without this tool ever holding a key.
type Hedera struct {
	// Network is "mainnet", "testnet" or "previewnet".
	Network string
	// Account is the agent's own Hedera account id, e.g. "0.0.1234567".
	Account string
}

// Name implements Adapter.
func (h Hedera) Name() string { return "hedera" }

// AccountID implements Adapter.
func (h Hedera) AccountID() string { return h.Account }

// Receipt implements Adapter.
func (h Hedera) Receipt(txID string) (Receipt, error) {
	if h.Account == "" {
		return Receipt{}, fmt.Errorf("%w: hedera account id is empty", ErrNotConfigured)
	}
	if txID == "" {
		return Receipt{}, errors.New("chain: tx id is empty")
	}
	net := h.Network
	if net == "" {
		net = "testnet"
	}
	return Receipt{
		TxID:        txID,
		ExplorerURL: HashScanURL(net, txID),
		AccountID:   h.Account,
		Network:     "hedera-" + net,
	}, nil
}

// HashScanURL builds a HashScan transaction URL.
func HashScanURL(network, txID string) string {
	host := "hashscan.io"
	switch network {
	case "mainnet":
		host = "hashscan.io"
	case "previewnet":
		host = "hashscan.io"
	}
	// HashScan uses /{network}/transaction/{id} for non-mainnet networks.
	path := "/transaction/" + txID
	if network != "" && network != "mainnet" {
		path = "/" + network + "/transaction/" + txID
	}
	return "https://" + host + path
}

// Local is a development adapter that records nothing on chain.
type Local struct {
	Account string
}

// Name implements Adapter.
func (l Local) Name() string { return "local" }

// AccountID implements Adapter.
func (l Local) AccountID() string { return l.Account }

// Receipt implements Adapter.
func (l Local) Receipt(txID string) (Receipt, error) {
	return Receipt{
		TxID:      txID,
		AccountID: l.Account,
		Network:   "local",
	}, nil
}

// ParseSpec parses an adapter spec of the form "hedera:testnet:0.0.1234" or
// "local:agent-1".
func ParseSpec(spec string) (Adapter, error) {
	parts := strings.Split(spec, ":")
	switch parts[0] {
	case "local":
		acct := "local-agent"
		if len(parts) > 1 && parts[1] != "" {
			acct = parts[1]
		}
		return Local{Account: acct}, nil
	case "hedera":
		if len(parts) < 3 {
			return nil, fmt.Errorf("chain: hedera spec must be hedera:<network>:<account>, got %q", spec)
		}
		return Hedera{Network: parts[1], Account: strings.Join(parts[2:], ":")}, nil
	default:
		return nil, fmt.Errorf("chain: unknown adapter %q", parts[0])
	}
}
