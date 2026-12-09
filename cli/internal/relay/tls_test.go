package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/client"
	"github.com/thesubh213/codypaste/cli/internal/identity"
)

// startTLSRelay hosts a TLS relay whose certificate is keyed by the device
// identity, exactly as Start does in production. It returns the relay and the
// identity it was keyed by.
func startTLSRelay(t *testing.T) (*Server, *identity.Identity) {
	t.Helper()
	id := testIdentity(t)
	srv, err := New(Config{
		Mode:      ModeOffline,
		SessionID: "TLSTRUST01",
		HostName:  "tls-host",
		Docs:      []DocConfig{{ID: "d1", Name: "s.txt", Language: "text", Initial: "hello\n"}},
		Bind:      "127.0.0.1",
		TLS:       true,
		MaxPeers:  4,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetIdentity(id)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Stop() })
	return srv, id
}

// A TLS relay is trusted by fingerprint alone: the certificate must carry the
// identity key, so no CA file is required and a wrong pinned key is refused.
func TestRelayTLSVerifiesPinnedIdentity(t *testing.T) {
	srv, id := startTLSRelay(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// First contact: no pin yet, the observed key is cross-checked against the
	// fingerprint the relay reports.
	rc, err := client.NewRelayClient(srv.URL(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	info, err := rc.Info(ctx)
	if err != nil {
		t.Fatalf("first contact over TLS: %v", err)
	}
	if !info.TLS || info.Fingerprint == "" {
		t.Fatalf("info = %+v", info)
	}
	if info.Fingerprint != id.Fingerprint() {
		t.Fatal("the relay did not report its own identity")
	}

	// A pinned fingerprint that belongs to a different key must fail the
	// handshake outright.
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherFP, err := identity.FingerprintOf(base64.StdEncoding.EncodeToString(otherPub))
	if err != nil {
		t.Fatal(err)
	}
	rc2, err := client.NewRelayClient(srv.URL(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	rc2.Fingerprint = otherFP
	if _, err := rc2.Info(ctx); err == nil {
		t.Fatal("a mismatched pinned fingerprint must refuse the TLS handshake")
	}

	// The correct pin succeeds.
	rc3, err := client.NewRelayClient(srv.URL(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	rc3.Fingerprint = id.Fingerprint()
	if _, err := rc3.Info(ctx); err != nil {
		t.Fatalf("correct pin refused: %v", err)
	}
}
