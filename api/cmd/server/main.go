// Command server runs the CodyPaste hosted API. Configuration comes from the
// environment only; secrets never live in the repo.
//
// Required for full operation:
//
//	STRIPES_WEBHOOK_SECRET  webhook signature secret (billing security)
//	STRIPE_SECRET_KEY       restricted Stripe key (checkout/portal)
//	STRIPE_PRICE_PRO_*      Stripe price ids for Pro/Team
//	LEASE_SIGNING_KEY       base64 Ed25519 private key (else generated, dev only)
//	DATABASE_URL            Postgres DSN (else in-memory, dev only)
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/thesubh213/codypaste/api/internal/server"
)

func main() {
	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	cfg := server.Config{
		Store:         server.NewMemoryStore(),
		Billing:       server.NewStripeBilling(os.Getenv("STRIPE_SECRET_KEY"), os.Getenv("STRIPE_PRICE_PRO_MONTHLY"), os.Getenv("STRIPE_PRICE_TEAM_MONTHLY")),
		WebhookSecret: os.Getenv("STRIPE_WEBHOOK_SECRET"),
		LeaseTTL:      8 * time.Hour,
	}
	if raw := strings.TrimSpace(os.Getenv("LEASE_SIGNING_KEY")); raw != "" {
		key, err := base64.StdEncoding.DecodeString(raw)
		if err != nil || len(key) != ed25519.PrivateKeySize {
			log.Fatalf("LEASE_SIGNING_KEY is not a valid base64 Ed25519 private key")
		}
	}
	srv, err := server.New(cfg)
	if err != nil {
		log.Fatalf("server: %v", err)
	}
	log.Printf("codypaste api listening on %s (billing %v)", addr, cfg.Billing.Available())
	if err := (&http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}).ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
