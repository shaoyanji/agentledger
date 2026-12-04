package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/shaoyanji/agentledger/cloud/internal/billing"
	"github.com/shaoyanji/agentledger/cloud/internal/config"
	"github.com/shaoyanji/agentledger/cloud/internal/store"
)

type billingPage struct {
	Chrome
	Org   store.Org
	Usage usageView
	Plans []config.Plan
	Sub   *store.Subscription
}

func (s *Server) handleBilling(w http.ResponseWriter, r *http.Request) {
	c, err := s.chrome(r)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	org, err := s.store.Org(r.Context(), c.Member.OrgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	u, err := s.usage(r, org)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	p := billingPage{Chrome: c, Org: org, Usage: u, Plans: s.cfg.Plans.Plans}
	if sub, err := s.store.SubscriptionFor(r.Context(), org.ID); err == nil {
		p.Sub = &sub
	} else if !errors.Is(err, store.ErrNotFound) {
		s.internalError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "billing", p)
}

func (s *Server) appURL(path string) string {
	return strings.TrimRight(s.cfg.BaseURL.String(), "/") + path
}

func (s *Server) handleCheckout(w http.ResponseWriter, r *http.Request) {
	m := memberOf(r.Context())
	if s.billing == nil {
		http.Error(w, "Billing is not configured on this server.", http.StatusServiceUnavailable)
		return
	}
	plan, ok := s.cfg.Plans.Get(r.PostFormValue("plan"))
	if !ok || !plan.Paid() {
		http.Error(w, "Unknown plan.", http.StatusUnprocessableEntity)
		return
	}
	org, err := s.store.Org(r.Context(), m.OrgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if sub, err := s.store.SubscriptionFor(r.Context(), org.ID); err == nil && sub.Active() && org.StripeCustomerID != "" {
		// A second Checkout would start a second, separately billed
		// subscription. Plan changes go through the Stripe portal, which
		// updates the existing one.
		u, err := s.billing.PortalURL(r.Context(), org.StripeCustomerID, s.appURL("/app/o/"+org.ID+"/billing"))
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		http.Redirect(w, r, u, http.StatusSeeOther)
		return
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.internalError(w, r, err)
		return
	}
	if org.StripeCustomerID == "" {
		cus, err := s.billing.CreateCustomer(r.Context(), sessionOf(r.Context()).Email, org.ID)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if err := s.store.SetStripeCustomer(r.Context(), org.ID, cus); err != nil {
			s.internalError(w, r, err)
			return
		}
		org.StripeCustomerID = cus
	}
	base := s.appURL("/app/o/" + org.ID + "/billing")
	u, err := s.billing.CheckoutURL(r.Context(), billing.CheckoutParams{
		CustomerID: org.StripeCustomerID, OrgID: org.ID, PriceID: plan.StripePriceID,
		MeteredPriceID: plan.StripeMeteredPriceID, SuccessURL: base + "?flash=Subscription+started.", CancelURL: base,
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	http.Redirect(w, r, u, http.StatusSeeOther)
}

func (s *Server) handlePortal(w http.ResponseWriter, r *http.Request) {
	m := memberOf(r.Context())
	if s.billing == nil {
		http.Error(w, "Billing is not configured on this server.", http.StatusServiceUnavailable)
		return
	}
	org, err := s.store.Org(r.Context(), m.OrgID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if org.StripeCustomerID == "" {
		http.Error(w, "No billing account yet. Choose a plan first.", http.StatusConflict)
		return
	}
	u, err := s.billing.PortalURL(r.Context(), org.StripeCustomerID, s.appURL("/app/o/"+org.ID+"/billing"))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	http.Redirect(w, r, u, http.StatusSeeOther)
}

// handleStripeWebhook verifies the signature over the raw body before
// parsing anything, deduplicates by event id, and applies the event.
func (s *Server) handleStripeWebhook(w http.ResponseWriter, r *http.Request) {
	if s.cfg.StripeWebhookSecret == "" {
		http.Error(w, "webhooks not configured", http.StatusNotFound)
		return
	}
	body, err := readAll(r)
	if err != nil {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	}
	if err := billing.VerifySignature(body, r.Header.Get("Stripe-Signature"), s.cfg.StripeWebhookSecret, s.now(), 5*time.Minute); err != nil {
		http.Error(w, "invalid signature", http.StatusBadRequest)
		return
	}
	var ev billing.Event
	if err := json.Unmarshal(body, &ev); err != nil || ev.ID == "" {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return
	}
	// Apply first, record second: ApplyEvent is idempotent and ordering-safe,
	// so a crash between the two only means a harmless re-apply on retry,
	// never a recorded event whose change was lost.
	if err := billing.ApplyEvent(r.Context(), s.store, s.billing, s.cfg.Plans, ev); err != nil {
		s.internalError(w, r, err)
		return
	}
	fresh, err := s.store.RecordWebhookEvent(r.Context(), ev.ID, ev.Type)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	status := "ok"
	if !fresh {
		status = "duplicate"
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": status})
}
