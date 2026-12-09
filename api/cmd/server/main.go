// Command server runs the CodyPaste hosted API. Configuration comes from the
// environment only; secrets never live in the repo.
//
// Environment variables:
//
//	LISTEN_ADDR             listen host:port (default 127.0.0.1:8080)
//	DATABASE_URL            Postgres DSN (else in-memory, dev only)
//	LEASE_SIGNING_KEY       base64 Ed25519 private key (else ephemeral, dev only)
//	LEASE_SIGNING_NEXT_KEY  optional staged rotation key published in /v1/keys
//	STRIPE_SECRET_KEY       restricted Stripe key (checkout/portal/subscription lookup)
//	STRIPE_WEBHOOK_SECRET   Stripe webhook signature secret
//	STRIPE_PRICE_PRO_MONTHLY / STRIPE_PRICE_PRO_YEARLY
//	STRIPE_PRICE_TEAM_MONTHLY / STRIPE_PRICE_TEAM_YEARLY
//	TURNSTILE_SITE_KEY / TURNSTILE_SECRET_KEY  optional Cloudflare Turnstile
//	TRUST_PROXY             1|true to trust X-Forwarded-For / X-Real-IP
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/thesubh213/codypaste/api/internal/server"
)

func main() {
	addr := strings.TrimSpace(os.Getenv("LISTEN_ADDR"))
	if addr == "" {
		addr = "127.0.0.1:8080"
	}

	var store server.Store
	if dsn := strings.TrimSpace(os.Getenv("DATABASE_URL")); dsn != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		pg, err := server.NewPostgresStore(ctx, dsn)
		cancel()
		if err != nil {
			log.Fatalf("postgres: %v", err)
		}
		defer pg.Close()
		store = pg
		log.Printf("persistence: PostgreSQL connected and migrations applied")
	} else {
		log.Printf("WARNING: DATABASE_URL is unset; using in-memory store (dev only — state will be lost on restart)")
		store = server.NewMemoryStore()
	}

	var signer *server.LeaseSigner
	if raw := strings.TrimSpace(os.Getenv("LEASE_SIGNING_KEY")); raw != "" {
		var err error
		signer, err = server.LoadSigningKeys(raw, os.Getenv("LEASE_SIGNING_NEXT_KEY"))
		if err != nil {
			log.Fatalf("signing key: %v", err)
		}
	} else {
		if strings.TrimSpace(os.Getenv("LEASE_SIGNING_NEXT_KEY")) != "" {
			log.Fatalf("LEASE_SIGNING_NEXT_KEY cannot be set without LEASE_SIGNING_KEY")
		}
		log.Printf("WARNING: LEASE_SIGNING_KEY is unset; generating ephemeral signing key (dev only — leases will fail verification after restart)")
	}

	billing := &server.StripeBilling{
		SecretKey:        strings.TrimSpace(os.Getenv("STRIPE_SECRET_KEY")),
		PriceProMonthly:  strings.TrimSpace(os.Getenv("STRIPE_PRICE_PRO_MONTHLY")),
		PriceProYearly:   strings.TrimSpace(os.Getenv("STRIPE_PRICE_PRO_YEARLY")),
		PriceTeamMonthly: strings.TrimSpace(os.Getenv("STRIPE_PRICE_TEAM_MONTHLY")),
		PriceTeamYearly:  strings.TrimSpace(os.Getenv("STRIPE_PRICE_TEAM_YEARLY")),
	}
	trustProxy := parseBoolEnv(os.Getenv("TRUST_PROXY"))

	cfg := server.Config{
		Store:              store,
		Billing:            billing,
		Signer:             signer,
		WebhookSecret:      strings.TrimSpace(os.Getenv("STRIPE_WEBHOOK_SECRET")),
		TrustProxy:         trustProxy,
		TurnstileSiteKey:   strings.TrimSpace(os.Getenv("TURNSTILE_SITE_KEY")),
		TurnstileSecretKey: strings.TrimSpace(os.Getenv("TURNSTILE_SECRET_KEY")),
	}
	srv, err := server.New(cfg)
	if err != nil {
		log.Fatalf("server: %v", err)
	}
	log.Printf("codypaste api listening on %s (billing=%v trustProxy=%v turnstile=%v)",
		addr, cfg.Billing.Available(), trustProxy, cfg.TurnstileSecretKey != "")
	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	sigCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-sigCtx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}()
	// Hourly hygiene: expired login states, codes, and sessions accumulate
	// fastest at the unauthenticated registration endpoint. Sweep once at
	// startup, then hourly, until shutdown.
	go func() {
		runCleanup := func() {
			n, err := store.CleanupExpired(time.Now().UTC())
			if err != nil {
				log.Printf("cleanup: %v", err)
			} else if n > 0 {
				log.Printf("cleanup: removed %d expired rows", n)
			}
		}
		runCleanup()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-sigCtx.Done():
				return
			case <-ticker.C:
				runCleanup()
			}
		}
	}()
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func parseBoolEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}
