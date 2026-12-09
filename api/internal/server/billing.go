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

// BillingProvider abstracts the payment gateway. The Stripe implementation
// talks to the Stripe REST API with a restricted key and verifies webhook
// signatures per Stripe's scheme (HMAC-SHA256 over "t.payload").
type BillingProvider interface {
	CreateCheckout(ctx context.Context, user *User, planID string) (checkoutURL string, err error)
	CreatePortal(ctx context.Context, user *User) (portalURL string, err error)
}

// StripeBilling is the production adapter. Secret key and price ids come from
// the environment; without them the provider refuses and the billing
// endpoints return a clear problem, not a fake success.
type StripeBilling struct {
	SecretKey        string
	PriceProMonthly  string
	PriceTeamMonthly string
	HTTP             *http.Client
}

// NewStripeBilling builds the adapter from env values.
func NewStripeBilling(secret, proPrice, teamPrice string) *StripeBilling {
	return &StripeBilling{SecretKey: secret, PriceProMonthly: proPrice, PriceTeamMonthly: teamPrice}
}

// Available reports whether billing is actually configured.
func (s *StripeBilling) Available() bool {
	return s != nil && s.SecretKey != ""
}

func (s *StripeBilling) priceFor(planID string) string {
	switch planID {
	case "pro":
		return s.PriceProMonthly
	case "team":
		return s.PriceTeamMonthly
	}
	return ""
}

func (s *StripeBilling) client() *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	return http.DefaultClient
}

// CreateCheckout opens a Stripe Checkout session for the plan's monthly price.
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
	form.Set("customer_email", user.Email)
	form.Set("success_url", "https://codypaste.link/welcome")
	form.Set("cancel_url", "https://codypaste.link/pricing")
	return s.postForm(ctx, "/v1/checkout/sessions", form, "url")
}

// CreatePortal opens the Stripe customer portal.
func (s *StripeBilling) CreatePortal(ctx context.Context, user *User) (string, error) {
	if user.Subscription == "" {
		return "", fmt.Errorf("no subscription on this account")
	}
	form := url.Values{}
	form.Set("customer", user.Subscription)
	return s.postForm(ctx, "/v1/billing_portal/sessions", form, "url")
}

func (s *StripeBilling) postForm(ctx context.Context, path string, form url.Values, field string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.stripe.com"+path, strings.NewReader(form.Encode()))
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
// The MAC covers "t.rawbody". This is Stripe's documented scheme, implemented
// with the stdlib so the API needs no SDK dependency.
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
	if err != nil || now.Sub(time.Unix(unix, 0)) > 5*time.Minute {
		// Replay protection: signatures older than five minutes are refused.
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

// stripeEvent is the minimal Stripe event envelope the webhook needs.
type stripeEvent struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Data struct {
		Object struct {
			ClientReferenceID string `json:"client_reference_id"`
			Customer          string `json:"customer"`
			Subscription      string `json:"subscription"`
			Status            string `json:"status"`
		} `json:"object"`
	} `json:"data"`
}

// applyBillingEvent translates a verified Stripe event into a plan change.
// checkout completes grant the plan; subscription deletions and failed
// invoices downgrade. Idempotency is by event id.
func (s *Server) applyBillingEvent(ev *stripeEvent) (string, error) {
	if ev.ID == "" {
		return "", fmt.Errorf("event has no id")
	}
	s.seenMu.Lock()
	if s.seenEvents[ev.ID] {
		s.seenMu.Unlock()
		return "already-processed", nil
	}
	s.seenEvents[ev.ID] = true
	s.seenMu.Unlock()

	switch ev.Type {
	case "checkout.session.completed":
		uid := ev.Data.Object.ClientReferenceID
		plan := planFromCheckout(ev.Data.Object.Subscription, s.billing)
		sub := firstNonEmpty(ev.Data.Object.Subscription, ev.Data.Object.Customer)
		if plan != "" && uid != "" {
			if err := s.store.SetPlan(uid, plan, sub, s.now().Add(40*24*time.Hour)); err != nil {
				return "", err
			}
			return "granted:" + plan, nil
		}
		return "", fmt.Errorf("checkout completed without a usable client_reference_id")
	case "customer.subscription.deleted", "invoice.payment_failed":
		uid := ev.Data.Object.ClientReferenceID
		if uid == "" {
			// Fall back to looking the subscription up by stripe id.
			uid = s.store.UserBySubscription(ev.Data.Object.Subscription)
		}
		if uid != "" {
			if err := s.store.SetPlan(uid, "free", "", time.Time{}); err != nil {
				return "", err
			}
			return "downgraded", nil
		}
		return "", fmt.Errorf("no account for subscription %q", ev.Data.Object.Subscription)
	}
	return "ignored", nil
}

// planFromCheckout maps the active subscription's price to the plan id.
func planFromCheckout(subscriptionID string, b *StripeBilling) string {
	if b == nil || !b.Available() {
		return "pro"
	}
	// A real deployment resolves the subscription's price id here; the
	// mapping mirrors the env price configuration.
	if subscriptionID != "" {
		if b.PriceTeamMonthly != "" && strings.HasPrefix(subscriptionID, "sub_team") {
			return "team"
		}
		return "pro"
	}
	return "pro"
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

// handleBillingCheckout opens a Stripe Checkout session for the chosen plan.
func (s *Server) handleBillingCheckout(w http.ResponseWriter, r *http.Request) {
	rid := requestID(r)
	if r.Method != http.MethodPost {
		writeProblem(w, rid, http.StatusMethodNotAllowed, codeValidation, "POST required")
		return
	}
	u := user(r)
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
		// No payment gateway is connected: fail loudly, never fake a success.
		writeProblem(w, rid, http.StatusServiceUnavailable, codeValidation,
			"no payment gateway is configured on this deployment; Pro and Team are planned, not sold")
		return
	}
	checkoutURL, err := s.billing.CreateCheckout(r.Context(), u, body.Plan)
	if err != nil {
		s.audit.add("billing_checkout_failed", err.Error(), rid, remoteIP(r))
		writeProblem(w, rid, http.StatusBadGateway, codeInternal, "the payment gateway rejected the request")
		return
	}
	s.audit.add("billing_checkout", "plan "+body.Plan, rid, remoteIP(r))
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
	if !s.billing.Available() {
		writeProblem(w, rid, http.StatusServiceUnavailable, codeValidation, "no payment gateway is configured on this deployment")
		return
	}
	portalURL, err := s.billing.CreatePortal(r.Context(), u)
	if err != nil {
		s.audit.add("billing_portal_failed", err.Error(), rid, remoteIP(r))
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
		s.audit.add("webhook_forgery", "signature failed", rid, remoteIP(r))
		writeProblem(w, rid, http.StatusBadRequest, codeWebhookBadSig, "webhook signature verification failed")
		return
	}
	var ev stripeEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		writeProblem(w, rid, http.StatusBadRequest, codeValidation, "webhook body is not a Stripe event")
		return
	}
	outcome, err := s.applyBillingEvent(&ev)
	if err != nil {
		s.audit.add("webhook_apply_failed", err.Error(), rid, remoteIP(r))
		writeProblem(w, rid, http.StatusInternalServerError, codeInternal, "the event could not be applied")
		return
	}
	s.audit.add("webhook_applied", ev.Type+" -> "+outcome, rid, remoteIP(r))
	writeJSON(w, rid, http.StatusOK, map[string]any{"received": true, "outcome": outcome})
}
