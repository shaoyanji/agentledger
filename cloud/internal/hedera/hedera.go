// Package hedera publishes Merkle roots to a Hedera Consensus Service topic.
// It implements anchor.Publisher; the SDK call sits behind Submitter so the
// rest is tested without a network.
package hedera

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/shaoyanji/agentledger/pkg/anchor"
	"github.com/shaoyanji/agentledger/pkg/chain"
)

// Submitter sends one message to the configured topic and returns the
// consensus transaction id once the network has reached consensus.
type Submitter interface {
	Submit(ctx context.Context, message []byte) (txID string, err error)
}

// Message is the on-chain payload. It is small, versioned and contains only
// public commitments.
type Message struct {
	V       int    `json:"v"`
	Type    string `json:"type"`
	Root    string `json:"root"`
	Entries int    `json:"entries"`
	Agent   string `json:"agent,omitempty"`
}

// Publisher implements anchor.Publisher on Hedera.
type Publisher struct {
	Submitter Submitter
	Network   string // mainnet | testnet | previewnet
	TopicID   string
	Timeout   time.Duration
	// Agent, when set, is included in the message (an opaque agent id).
	Agent string
	Now   func() time.Time
}

var hexRoot = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Name implements anchor.Publisher.
func (p *Publisher) Name() string { return "hedera" }

// Publish implements anchor.Publisher.
func (p *Publisher) Publish(root string, entries int) (anchor.Receipt, error) {
	if p.Submitter == nil {
		return anchor.Receipt{}, errors.New("hedera: publisher is not configured")
	}
	if !hexRoot.MatchString(root) || entries <= 0 {
		return anchor.Receipt{}, fmt.Errorf("hedera: refusing to anchor root %q over %d entries", root, entries)
	}
	msg, err := json.Marshal(Message{V: 1, Type: "agentledger.anchor", Root: root, Entries: entries, Agent: p.Agent})
	if err != nil {
		return anchor.Receipt{}, err
	}
	timeout := p.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	txID, err := p.Submitter.Submit(ctx, msg)
	if err != nil {
		return anchor.Receipt{}, fmt.Errorf("hedera: submit: %w", err)
	}
	if txID == "" {
		return anchor.Receipt{}, errors.New("hedera: empty transaction id")
	}
	now := time.Now
	if p.Now != nil {
		now = p.Now
	}
	return anchor.Receipt{
		Version:     "0.1.0",
		Root:        root,
		Entries:     entries,
		Chain:       "hedera",
		Network:     "hedera-" + p.Network,
		TxID:        txID,
		ExplorerURL: chain.HashScanURL(p.Network, txID),
		AnchoredAt:  now().UTC(),
	}, nil
}

// WithAgent returns a copy that tags messages with an agent id.
func (p *Publisher) WithAgent(agent string) *Publisher {
	cp := *p
	cp.Agent = agent
	return &cp
}
