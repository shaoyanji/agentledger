// Package billing talks to Stripe over its REST API (form-encoded, no SDK)
// and verifies webhook signatures. Prices are never in this code: plans and
// Stripe price ids come from the plans file.
package billing

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client is what the server needs from Stripe.
type Client interface {
	CreateCustomer(ctx context.Context, email, orgID string) (string, error)
	CheckoutURL(ctx context.Context, p CheckoutParams) (string, error)
	PortalURL(ctx context.Context, customerID, returnURL string) (string, error)
	ReportUsage(ctx context.Context, eventName, customerID string, quantity int64, identifier string, at time.Time) error
	// Subscription fetches the current state of a subscription object.
	Subscription(ctx context.Context, id string) (json.RawMessage, error)
}

// CheckoutParams configures a subscription Checkout Session.
type CheckoutParams struct {
	CustomerID, OrgID       string
	PriceID, MeteredPriceID string
	SuccessURL, CancelURL   string
}

// Stripe is the HTTP implementation of Client.
type Stripe struct {
	Key     string
	BaseURL string
	HTTP    *http.Client
}

// NewStripe returns a client for secretKey.
func NewStripe(secretKey, baseURL string) *Stripe {
	return &Stripe{Key: secretKey, BaseURL: strings.TrimRight(baseURL, "/"), HTTP: &http.Client{Timeout: 20 * time.Second}}
}

func (s *Stripe) post(ctx context.Context, path string, form url.Values, idem string, out any) error {
	return s.do(ctx, http.MethodPost, path, form, idem, out)
}

func (s *Stripe) do(ctx context.Context, method, path string, form url.Values, idem string, out any) error {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, s.BaseURL+path, body)
	if err != nil {
		return err
	}
	req.SetBasicAuth(s.Key, "")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error struct{ Message, Type string } `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		return fmt.Errorf("stripe %s: %d %s", path, resp.StatusCode, e.Error.Message)
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// Subscription implements Client.
func (s *Stripe) Subscription(ctx context.Context, id string) (json.RawMessage, error) {
	if id == "" || strings.ContainsAny(id, "/?#") {
		return nil, fmt.Errorf("stripe: invalid subscription id %q", id)
	}
	var out json.RawMessage
	return out, s.do(ctx, http.MethodGet, "/v1/subscriptions/"+url.PathEscape(id), nil, "", &out)
}

// CreateCustomer implements Client.
func (s *Stripe) CreateCustomer(ctx context.Context, email, orgID string) (string, error) {
	var out struct{ ID string }
	f := url.Values{"email": {email}, "metadata[org_id]": {orgID}}
	err := s.post(ctx, "/v1/customers", f, "customer-"+orgID, &out)
	return out.ID, err
}

// CheckoutURL implements Client.
func (s *Stripe) CheckoutURL(ctx context.Context, p CheckoutParams) (string, error) {
	f := url.Values{
		"mode":                                {"subscription"},
		"customer":                            {p.CustomerID},
		"client_reference_id":                 {p.OrgID},
		"success_url":                         {p.SuccessURL},
		"cancel_url":                          {p.CancelURL},
		"line_items[0][price]":                {p.PriceID},
		"line_items[0][quantity]":             {"1"},
		"subscription_data[metadata][org_id]": {p.OrgID},
	}
	if p.MeteredPriceID != "" {
		f.Set("line_items[1][price]", p.MeteredPriceID)
	}
	var out struct{ URL string }
	err := s.post(ctx, "/v1/checkout/sessions", f, "", &out)
	return out.URL, err
}

// PortalURL implements Client.
func (s *Stripe) PortalURL(ctx context.Context, customerID, returnURL string) (string, error) {
	var out struct{ URL string }
	err := s.post(ctx, "/v1/billing_portal/sessions", url.Values{"customer": {customerID}, "return_url": {returnURL}}, "", &out)
	return out.URL, err
}

// ReportUsage sends one Billing Meter event. identifier is deterministic per
// batch of usage_events, so a retried report is deduplicated by Stripe.
func (s *Stripe) ReportUsage(ctx context.Context, eventName, customerID string, quantity int64, identifier string, at time.Time) error {
	f := url.Values{
		"event_name":                  {eventName},
		"payload[stripe_customer_id]": {customerID},
		"payload[value]":              {strconv.FormatInt(quantity, 10)},
		"identifier":                  {identifier},
		"timestamp":                   {strconv.FormatInt(at.Unix(), 10)},
	}
	return s.post(ctx, "/v1/billing/meter_events", f, identifier, nil)
}

// Webhook signature errors.
var (
	ErrNoSignature  = errors.New("billing: missing Stripe-Signature")
	ErrBadSignature = errors.New("billing: signature mismatch")
	ErrStale        = errors.New("billing: webhook timestamp outside tolerance")
)

// VerifySignature checks a Stripe-Signature header (t=…,v1=…) over payload.
func VerifySignature(payload []byte, header, secret string, now time.Time, tolerance time.Duration) error {
	if header == "" || secret == "" {
		return ErrNoSignature
	}
	var ts int64
	var sigs []string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			ts, _ = strconv.ParseInt(v, 10, 64)
		case "v1":
			sigs = append(sigs, v)
		}
	}
	if ts == 0 || len(sigs) == 0 {
		return ErrNoSignature
	}
	if d := now.Sub(time.Unix(ts, 0)); d > tolerance || d < -tolerance {
		return ErrStale
	}
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d.", ts)
	mac.Write(payload)
	want := mac.Sum(nil)
	for _, s := range sigs {
		got, err := hex.DecodeString(s)
		if err == nil && hmac.Equal(got, want) {
			return nil
		}
	}
	return ErrBadSignature
}

// Sign produces a Stripe-Signature header; used by tests and local tooling.
func Sign(payload []byte, secret string, at time.Time) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d.", at.Unix())
	mac.Write(payload)
	return fmt.Sprintf("t=%d,v1=%s", at.Unix(), hex.EncodeToString(mac.Sum(nil)))
}

// Event is the subset of a Stripe event the service uses.
type Event struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Created int64  `json:"created"`
	Data    struct {
		Object json.RawMessage `json:"object"`
	} `json:"data"`
}

// SubscriptionObject is the subset of a Stripe subscription the service uses.
type SubscriptionObject struct {
	ID                string `json:"id"`
	Customer          string `json:"customer"`
	Status            string `json:"status"`
	CancelAtPeriodEnd bool   `json:"cancel_at_period_end"`
	StartDate         int64  `json:"start_date"`
	CurrentPeriodEnd  int64  `json:"current_period_end"`
	Items             struct {
		Data []struct {
			CurrentPeriodEnd int64 `json:"current_period_end"`
			Price            struct {
				ID string `json:"id"`
			} `json:"price"`
		} `json:"data"`
	} `json:"items"`
}

// PeriodEnd returns the current period end from the subscription or, on
// newer API versions, its first item.
func (s SubscriptionObject) PeriodEnd() int64 {
	if s.CurrentPeriodEnd != 0 {
		return s.CurrentPeriodEnd
	}
	for _, it := range s.Items.Data {
		if it.CurrentPeriodEnd != 0 {
			return it.CurrentPeriodEnd
		}
	}
	return 0
}

// PriceIDs lists the subscription's price ids.
func (s SubscriptionObject) PriceIDs() []string {
	var out []string
	for _, it := range s.Items.Data {
		out = append(out, it.Price.ID)
	}
	return out
}
