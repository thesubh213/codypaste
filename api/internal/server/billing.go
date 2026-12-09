package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// BillingProvider abstracts the payment gateway.
type BillingProvider interface {
	CreateCheckout(ctx context.Context, user *User, planID string) (checkoutURL string, err error)
	CreatePortal(ctx context.Context, user *User) (portalURL string, err error)
}

// StripeBilling talks to the Stripe REST API with a restricted key and maps
// configured Stripe Price IDs to CodyPaste plans.
type StripeBilling struct {
	SecretKey        string
	PriceProMonthly  string
	PriceProYearly   string
	PriceTeamMonthly string
	PriceTeamYearly  string
	BaseURL          string // defaults to https://api.stripe.com
	HTTP             *http.Client
}

// NewStripeBilling builds the adapter from env values.
func NewStripeBilling(secret, proMonthly, teamMonthly string) *StripeBilling {
	return &StripeBilling{
		SecretKey:        secret,
		PriceProMonthly:  proMonthly,
		PriceTeamMonthly: teamMonthly,
	}
}

// Available reports whether billing is configured.
func (s *StripeBilling) Available() bool {
	return s != nil && s.SecretKey != ""
}

func (s *StripeBilling) apiBase() string {
	if s != nil && s.BaseURL != "" {
		return strings.TrimSuffix(s.BaseURL, "/")
	}
	return "https://api.stripe.com"
}

func (s *StripeBilling) priceFor(planID string) string {
	switch planID {
	case "pro":
		return firstNonEmpty(s.PriceProMonthly, s.PriceProYearly)
	case "team":
		return firstNonEmpty(s.PriceTeamMonthly, s.PriceTeamYearly)
	}
	return ""
}

// planForPrice maps a configured Stripe price ID back to a CodyPaste plan.
func (s *StripeBilling) planForPrice(priceID string) string {
	if s == nil || priceID == "" {
		return ""
	}
	switch priceID {
	case s.PriceProMonthly, s.PriceProYearly:
		if priceID != "" {
			return "pro"
		}
	case s.PriceTeamMonthly, s.PriceTeamYearly:
		if priceID != "" {
			return "team"
		}
	}
	return ""
}

func (s *StripeBilling) hasConfiguredPrices() bool {
	return s != nil && (s.PriceProMonthly != "" || s.PriceProYearly != "" || s.PriceTeamMonthly != "" || s.PriceTeamYearly != "")
}

func (s *StripeBilling) client() *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// CreateCheckout opens a Stripe Checkout session for the plan's price.
func (s *StripeBilling) CreateCheckout(ctx context.Context, user *User, planID string) (string, error) {
	price := s.priceFor(planID)
	if price == "" {
		return "", fmt.Errorf("no price configured for %q", planID)
	}
	form := url.Values{}
	form.Set("mode", "subscription")
	form.Set("line_items[0][price]", price)
	form.Set("line_items[0][quantity]", "1")
	form.Set("client_reference_id", user.ID)
	if user.StripeCustomerID != "" {
		form.Set("customer", user.StripeCustomerID)
	} else {
		form.Set("customer_email", user.Email)
	}
	form.Set("success_url", "https://codypaste.link/welcome")
	form.Set("cancel_url", "https://codypaste.link/pricing")
	return s.postForm(ctx, "/v1/checkout/sessions", form, "url")
}

// CreatePortal opens the Stripe customer portal for the user's Stripe customer ID.
func (s *StripeBilling) CreatePortal(ctx context.Context, user *User) (string, error) {
	if user.StripeCustomerID == "" {
		return "", fmt.Errorf("no Stripe customer on this account")
	}
	form := url.Values{}
	form.Set("customer", user.StripeCustomerID)
	return s.postForm(ctx, "/v1/billing_portal/sessions", form, "url")
}

// fetchSubscription queries Stripe for a subscription's primary price ID and current_period_end.
func (s *StripeBilling) fetchSubscription(ctx context.Context, subID string) (priceID string, periodEnd time.Time, err error) {
	if !s.Available() || subID == "" {
		return "", time.Time{}, fmt.Errorf("stripe unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.apiBase()+"/v1/subscriptions/"+url.PathEscape(subID), nil)
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("Authorization", "Bearer "+s.SecretKey)
	resp, err := s.client().Do(req)
	if err != nil {
		return "", time.Time{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return "", time.Time{}, fmt.Errorf("stripe subscription lookup HTTP %d", resp.StatusCode)
	}
	var sub struct {
		CurrentPeriodEnd int64 `json:"current_period_end"`
		Items            struct {
			Data []struct {
				Price struct {
					ID string `json:"id"`
				} `json:"price"`
			} `json:"data"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &sub); err != nil {
		return "", time.Time{}, err
	}
	if len(sub.Items.Data) > 0 {
		priceID = sub.Items.Data[0].Price.ID
	}
	if sub.CurrentPeriodEnd > 0 {
		periodEnd = time.Unix(sub.CurrentPeriodEnd, 0).UTC()
	}
	return priceID, periodEnd, nil
}

func (s *StripeBilling) postForm(ctx context.Context, path string, form url.Values, field string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.apiBase()+path, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+s.SecretKey)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("stripe %s returned HTTP %d", path, resp.StatusCode)
	}
	u, _ := body[field].(string)
	if u == "" {
		return "", fmt.Errorf("stripe %s returned no %s", path, field)
	}
	return u, nil
}

// VerifyStripeWebhook checks Stripe's signature header: "t=<unix>,v1=<hex>".
// Both stale (>5m old) and future (>5m ahead) timestamps are refused.
func VerifyStripeWebhook(payload []byte, header, secret string, now time.Time) bool {
	if header == "" || secret == "" {
		return false
	}
	var ts string
	sigs := []string{}
	for _, part := range strings.Split(header, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "t":
			ts = kv[1]
		case "v1":
			sigs = append(sigs, kv[1])
		}
	}
	if ts == "" || len(sigs) == 0 {
		return false
	}
	unix, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	delta := now.Sub(time.Unix(unix, 0))
	if delta > 5*time.Minute || delta < -5*time.Minute {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(payload)
	want := mac.Sum(nil)
	for _, s := range sigs {
		got, err := hex.DecodeString(s)
		if err != nil {
			continue
		}
		if hmac.Equal(want, got) {
			return true
		}
	}
	return false
}

// stripeEvent is the Stripe event envelope the webhook processes.
type stripeEvent struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Data struct {
		Object struct {
			ID                string            `json:"id"`
			ClientReferenceID string            `json:"client_reference_id"`
			Customer          string            `json:"customer"`
			Subscription      string            `json:"subscription"`
			Status            string            `json:"status"`
			CurrentPeriodEnd  int64             `json:"current_period_end"`
			PriceID           string            `json:"price_id"`
			Metadata          map[string]string `json:"metadata"`
			Items             struct {
				Data []struct {
					Price struct {
						ID string `json:"id"`
					} `json:"price"`
				} `json:"data"`
			} `json:"items"`
			Lines struct {
				Data []struct {
					Price struct {
						ID string `json:"id"`
					} `json:"price"`
				} `json:"data"`
			} `json:"lines"`
		} `json:"object"`
	} `json:"data"`
}

func (e *stripeEvent) priceID() string {
	obj := e.Data.Object
	if obj.PriceID != "" {
		return obj.PriceID
	}
	if len(obj.Items.Data) > 0 && obj.Items.Data[0].Price.ID != "" {
		return obj.Items.Data[0].Price.ID
	}
	if len(obj.Lines.Data) > 0 && obj.Lines.Data[0].Price.ID != "" {
		return obj.Lines.Data[0].Price.ID
	}
	if obj.Metadata != nil {
		if p := obj.Metadata["price_id"]; p != "" {
			return p
		}
	}
	return ""
}

// applyBillingEvent persists webhook idempotency (claim -> apply -> complete,
// or release on error so Stripe retries succeed) and applies plan changes.
func (s *Server) applyBillingEvent(ctx context.Context, ev *stripeEvent) (string, error) {
	if ev.ID == "" {
		return "", fmt.Errorf("event has no id")
	}
	already, err := s.store.ClaimStripeEvent(ev.ID, ev.Type, s.now())
	if err != nil {
		return "", err
	}
	if already {
		return "already-processed", nil
	}
	outcome, applyErr := s.applyBillingEventBody(ctx, ev)
	if applyErr != nil {
		_ = s.store.ReleaseStripeEvent(ev.ID)
		return "", applyErr
	}
	if err := s.store.CompleteStripeEvent(ev.ID, s.now()); err != nil {
		return "", err
	}
	return outcome, nil
}

func (s *Server) applyBillingEventBody(ctx context.Context, ev *stripeEvent) (string, error) {
	obj := ev.Data.Object
	switch ev.Type {
	case "checkout.session.completed":
		uid := obj.ClientReferenceID
		if uid == "" && obj.Customer != "" {
			uid = s.store.UserByStripeCustomer(obj.Customer)
		}
		if uid == "" {
			return "", fmt.Errorf("checkout completed without a usable client_reference_id")
		}
		priceID := ev.priceID()
		var periodEnd time.Time
		if obj.CurrentPeriodEnd > 0 {
			periodEnd = time.Unix(obj.CurrentPeriodEnd, 0).UTC()
		}
		if (priceID == "" || periodEnd.IsZero()) && s.billing != nil && s.billing.Available() && obj.Subscription != "" {
			if fetchedPrice, fetchedEnd, err := s.billing.fetchSubscription(ctx, obj.Subscription); err == nil {
				if priceID == "" {
					priceID = fetchedPrice
				}
				if periodEnd.IsZero() {
					periodEnd = fetchedEnd
				}
			}
		}
		plan, err := s.resolvePlanFromCheckout(priceID, obj.Metadata)
		if err != nil {
			return "", err
		}
		if periodEnd.IsZero() {
			periodEnd = s.now().Add(31 * 24 * time.Hour).UTC()
		}
		sub := obj.Subscription
		cust := obj.Customer
		if err := s.store.SetPlan(uid, plan, cust, sub, "active", periodEnd, time.Time{}); err != nil {
			return "", err
		}
		return "granted:" + plan, nil

	case "customer.subscription.updated":
		uid := obj.ClientReferenceID
		if uid == "" && obj.ID != "" {
			uid = s.store.UserBySubscription(obj.ID)
		}
		if uid == "" && obj.Subscription != "" {
			uid = s.store.UserBySubscription(obj.Subscription)
		}
		if uid == "" && obj.Customer != "" {
			uid = s.store.UserByStripeCustomer(obj.Customer)
		}
		if uid == "" {
			return "ignored", nil
		}
		subID := firstNonEmpty(obj.Subscription, obj.ID)
		if obj.Status == "canceled" || obj.Status == "unpaid" {
			if err := s.store.SetPlan(uid, "free", obj.Customer, "", "canceled", time.Time{}, time.Time{}); err != nil {
				return "", err
			}
			return "downgraded", nil
		}
		plan := ""
		if p := s.billing.planForPrice(ev.priceID()); p != "" {
			plan = p
		} else if existing, ok := s.store.UserByID(uid); ok {
			plan = existing.Plan
		}
		if plan == "" {
			plan = "pro"
		}
		periodEnd := time.Time{}
		if obj.CurrentPeriodEnd > 0 {
			periodEnd = time.Unix(obj.CurrentPeriodEnd, 0).UTC()
		}
		grace := time.Time{}
		status := firstNonEmpty(obj.Status, "active")
		if status == "past_due" {
			grace = s.now().Add(s.pastDueGrace).UTC()
			if periodEnd.After(grace) {
				grace = periodEnd
			}
		}
		if err := s.store.SetPlan(uid, plan, obj.Customer, subID, status, periodEnd, grace); err != nil {
			return "", err
		}
		return "updated:" + plan, nil

	case "invoice.payment_failed":
		uid := obj.ClientReferenceID
		if uid == "" && obj.Subscription != "" {
			uid = s.store.UserBySubscription(obj.Subscription)
		}
		if uid == "" && obj.Customer != "" {
			uid = s.store.UserByStripeCustomer(obj.Customer)
		}
		if uid == "" {
			return "", fmt.Errorf("no account for failed invoice (subscription %q)", obj.Subscription)
		}
		u, ok := s.store.UserByID(uid)
		if !ok {
			return "", fmt.Errorf("unknown user %q", uid)
		}
		if u.Plan == "free" {
			return "ignored", nil
		}
		grace := s.now().Add(s.pastDueGrace).UTC()
		if u.PlanExpiresAt.After(grace) {
			grace = u.PlanExpiresAt
		}
		if err := s.store.SetPlan(uid, u.Plan, firstNonEmpty(obj.Customer, u.StripeCustomerID), firstNonEmpty(obj.Subscription, u.Subscription), "past_due", u.PlanExpiresAt, grace); err != nil {
			return "", err
		}
		return "past_due", nil

	case "customer.subscription.deleted":
		uid := obj.ClientReferenceID
		sub := firstNonEmpty(obj.Subscription, obj.ID)
		if uid == "" && sub != "" {
			uid = s.store.UserBySubscription(sub)
		}
		if uid == "" && obj.Customer != "" {
			uid = s.store.UserByStripeCustomer(obj.Customer)
		}
		if uid == "" {
			return "", fmt.Errorf("no account for subscription %q", sub)
		}
		if err := s.store.SetPlan(uid, "free", obj.Customer, "", "canceled", time.Time{}, time.Time{}); err != nil {
			return "", err
		}
		return "downgraded", nil
	}
	return "ignored", nil
}

func (s *Server) resolvePlanFromCheckout(priceID string, metadata map[string]string) (string, error) {
	if s.billing != nil && s.billing.hasConfiguredPrices() {
		if plan := s.billing.planForPrice(priceID); plan != "" {
			return plan, nil
		}
		if priceID != "" {
			return "", fmt.Errorf("unknown Stripe price %q", priceID)
		}
		return "", fmt.Errorf("checkout missing recognizable Stripe price_id")
	}
	// Dev/test mode without configured Stripe price IDs: allow explicit metadata
	// or default to pro.
	if metadata != nil {
		if p := metadata["plan"]; p == "pro" || p == "team" {
			return p, nil
		}
	}
	return "pro", nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// handleBillingPlans answers the plan table (no auth; it is public pricing).
func (s *Server) handleBillingPlans(w http.ResponseWriter, r *http.Request) {
	rid := requestID(r)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeProblem(w, rid, http.StatusMethodNotAllowed, codeValidation, "GET required")
		return
	}
	type planRow struct {
		ID           string          `json:"id"`
		Name         string          `json:"name"`
		PriceMonthly int             `json:"priceMonthly"`
		Limits       Limits          `json:"limits"`
		Features     map[string]bool `json:"features"`
	}
	rows := []planRow{}
	for _, id := range []string{"free", "pro", "team"} {
		p := Plans[id]
		features := map[string]bool{}
		for _, f := range featureOrder {
			features[f] = p.Features[f]
		}
		rows = append(rows, planRow{ID: p.ID, Name: p.Name, PriceMonthly: p.PriceMonthly, Limits: p.Limits, Features: features})
	}
	writeJSON(w, rid, http.StatusOK, map[string]any{"plans": rows})
}

// handleBillingSubscription returns the caller's active subscription state.
func (s *Server) handleBillingSubscription(w http.ResponseWriter, r *http.Request) {
	rid := requestID(r)
	if r.Method != http.MethodGet {
		writeProblem(w, rid, http.StatusMethodNotAllowed, codeValidation, "GET required")
		return
	}
	u := user(r)
	if u == nil {
		writeProblem(w, rid, http.StatusUnauthorized, codeUnauthorized, "sign in first")
		return
	}
	out := map[string]any{
		"plan":            u.Plan,
		"status":          firstNonEmpty(u.SubscriptionStatus, "free"),
		"customerId":      u.StripeCustomerID,
		"subscriptionId":  u.Subscription,
		"portalAvailable": s.billing != nil && s.billing.Available() && u.StripeCustomerID != "",
	}
	if !u.PlanExpiresAt.IsZero() {
		out["currentPeriodEnd"] = u.PlanExpiresAt.UTC().Format(time.RFC3339)
	}
	if !u.GraceUntil.IsZero() {
		out["graceUntil"] = u.GraceUntil.UTC().Format(time.RFC3339)
	}
	writeJSON(w, rid, http.StatusOK, out)
}

// handleBillingCheckout opens a Stripe Checkout session for the chosen plan.
func (s *Server) handleBillingCheckout(w http.ResponseWriter, r *http.Request) {
	rid := requestID(r)
	if r.Method != http.MethodPost {
		writeProblem(w, rid, http.StatusMethodNotAllowed, codeValidation, "POST required")
		return
	}
	u := user(r)
	if u == nil {
		writeProblem(w, rid, http.StatusUnauthorized, codeUnauthorized, "sign in first")
		return
	}
	var body struct {
		Plan string `json:"plan"`
	}
	if !bodyJSON(w, r, &body, 4*1024) {
		return
	}
	if body.Plan != "pro" && body.Plan != "team" {
		writeProblem(w, rid, http.StatusBadRequest, codeValidation, "plan must be pro or team")
		return
	}
	if !s.billing.Available() {
		writeProblem(w, rid, http.StatusServiceUnavailable, codeValidation,
			"no payment gateway is configured on this deployment; Pro and Team are planned, not sold")
		return
	}
	checkoutURL, err := s.billing.CreateCheckout(r.Context(), u, body.Plan)
	if err != nil {
		s.recordAudit("billing_checkout_failed", err.Error(), rid, r)
		writeProblem(w, rid, http.StatusBadGateway, codeInternal, "the payment gateway rejected the request")
		return
	}
	s.recordAudit("billing_checkout", "plan "+body.Plan, rid, r)
	writeJSON(w, rid, http.StatusOK, map[string]any{"checkoutUrl": checkoutURL})
}

// handleBillingPortal opens the Stripe customer portal.
func (s *Server) handleBillingPortal(w http.ResponseWriter, r *http.Request) {
	rid := requestID(r)
	if r.Method != http.MethodPost {
		writeProblem(w, rid, http.StatusMethodNotAllowed, codeValidation, "POST required")
		return
	}
	u := user(r)
	if u == nil {
		writeProblem(w, rid, http.StatusUnauthorized, codeUnauthorized, "sign in first")
		return
	}
	if !s.billing.Available() {
		writeProblem(w, rid, http.StatusServiceUnavailable, codeValidation, "no payment gateway is configured on this deployment")
		return
	}
	portalURL, err := s.billing.CreatePortal(r.Context(), u)
	if err != nil {
		s.recordAudit("billing_portal_failed", err.Error(), rid, r)
		writeProblem(w, rid, http.StatusBadGateway, codeInternal, "the payment gateway rejected the request")
		return
	}
	writeJSON(w, rid, http.StatusOK, map[string]any{"portalUrl": portalURL})
}

// handleBillingWebhook receives Stripe events. The signature is verified
// against STRIPE_WEBHOOK_SECRET before anything else happens; a forgery is a
// 400 and an audit entry, never a plan change.
func (s *Server) handleBillingWebhook(w http.ResponseWriter, r *http.Request) {
	rid := requestID(r)
	if r.Method != http.MethodPost {
		writeProblem(w, rid, http.StatusMethodNotAllowed, codeValidation, "POST required")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil || len(raw) == 0 {
		writeProblem(w, rid, http.StatusBadRequest, codeValidation, "empty webhook body")
		return
	}
	if !VerifyStripeWebhook(raw, r.Header.Get("Stripe-Signature"), s.webhookSecret, s.now()) {
		s.recordAudit("webhook_forgery", "signature failed", rid, r)
		writeProblem(w, rid, http.StatusBadRequest, codeWebhookBadSig, "webhook signature verification failed")
		return
	}
	var ev stripeEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		writeProblem(w, rid, http.StatusBadRequest, codeValidation, "webhook body is not a Stripe event")
		return
	}
	outcome, err := s.applyBillingEvent(r.Context(), &ev)
	if err != nil {
		s.recordAudit("webhook_apply_failed", err.Error(), rid, r)
		writeProblem(w, rid, http.StatusInternalServerError, codeInternal, "the event could not be applied")
		return
	}
	s.recordAudit("webhook_applied", ev.Type+" -> "+outcome, rid, r)
	writeJSON(w, rid, http.StatusOK, map[string]any{"received": true, "outcome": outcome})
}
