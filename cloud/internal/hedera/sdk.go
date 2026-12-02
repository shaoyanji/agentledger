package hedera

import (
	"context"
	"fmt"

	hiero "github.com/hiero-ledger/hiero-sdk-go/v2/sdk"
)

// SDKSubmitter submits topic messages with the Hiero (Hedera) Go SDK.
type SDKSubmitter struct {
	client *hiero.Client
	topic  hiero.TopicID
}

// NewSDKSubmitter builds a client for network with the operator account.
// The operator key accepts the SDK's string formats (DER or raw hex).
func NewSDKSubmitter(network, operatorID, operatorKey, topicID string) (*SDKSubmitter, error) {
	client, err := hiero.ClientForName(network)
	if err != nil {
		return nil, fmt.Errorf("hedera: network %q: %w", network, err)
	}
	acct, err := hiero.AccountIDFromString(operatorID)
	if err != nil {
		return nil, fmt.Errorf("hedera: HEDERA_OPERATOR_ID: %w", err)
	}
	key, err := hiero.PrivateKeyFromString(operatorKey)
	if err != nil {
		return nil, fmt.Errorf("hedera: HEDERA_OPERATOR_KEY is not a valid private key")
	}
	topic, err := hiero.TopicIDFromString(topicID)
	if err != nil {
		return nil, fmt.Errorf("hedera: HEDERA_TOPIC_ID: %w", err)
	}
	client.SetOperator(acct, key)
	return &SDKSubmitter{client: client, topic: topic}, nil
}

// Submit implements Submitter. It waits for the receipt so the returned id
// refers to a message that reached consensus.
func (s *SDKSubmitter) Submit(ctx context.Context, message []byte) (string, error) {
	type result struct {
		id  string
		err error
	}
	done := make(chan result, 1)
	go func() {
		resp, err := hiero.NewTopicMessageSubmitTransaction().
			SetTopicID(s.topic).
			SetMessage(message).
			Execute(s.client)
		if err != nil {
			done <- result{err: err}
			return
		}
		if _, err := resp.GetReceipt(s.client); err != nil {
			done <- result{err: err}
			return
		}
		done <- result{id: resp.TransactionID.String()}
	}()
	select {
	case r := <-done:
		return r.id, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// Close releases the client.
func (s *SDKSubmitter) Close() error { return s.client.Close() }
