package seal

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"testing"
)

type peer struct {
	ed  ed25519.PrivateKey
	xk  *ecdh.PrivateKey
	pub ed25519.PublicKey
}

func newPeer(t *testing.T) peer {
	t.Helper()
	pub, ed, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	xk, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return peer{ed: ed, xk: xk, pub: pub}
}

func handshake(t *testing.T) (host, client *Channel, clientOffer, hostAccept Hello) {
	t.Helper()
	hp := newPeer(t)
	cp := newPeer(t)
	offer, err := ClientOffer(cp.xk, cp.ed)
	if err != nil {
		t.Fatal(err)
	}
	accept, hostCh, err := HostAccept(hp.xk, hp.ed, offer, "")
	if err != nil {
		t.Fatal(err)
	}
	clientCh, err := ClientFinish(cp.xk, offer, accept, encodeKey(hp.pub))
	if err != nil {
		t.Fatal(err)
	}
	return hostCh, clientCh, offer, accept
}

func encodeKey(pub ed25519.PublicKey) string {
	return base64.StdEncoding.EncodeToString(pub)
}

func TestHandshakeDerivesMatchingChannels(t *testing.T) {
	host, client, _, _ := handshake(t)
	msg := []byte("secret sync frame")
	sealed, err := host.Seal(msg)
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.Open(sealed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, msg) {
		t.Fatalf("open = %q", got)
	}
	back, err := client.Seal(msg)
	if err != nil {
		t.Fatal(err)
	}
	got, err = host.Open(back)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, msg) {
		t.Fatalf("reverse open = %q", got)
	}
}

func TestTamperedFrameRefused(t *testing.T) {
	host, client, _, _ := handshake(t)
	sealed, err := host.Seal([]byte("payload"))
	if err != nil {
		t.Fatal(err)
	}
	sealed[len(sealed)-1] ^= 0x01
	if _, err := client.Open(sealed); err == nil {
		t.Fatal("a tampered frame must fail to open")
	}
}

func TestReplayAndReorderRefused(t *testing.T) {
	host, client, _, _ := handshake(t)
	first, err := host.Seal([]byte("one"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := host.Seal([]byte("two"))
	if err != nil {
		t.Fatal(err)
	}
	// A gap is refused: frame 1 cannot open before frame 0.
	if _, err := client.Open(second); err == nil {
		t.Fatal("an out-of-order frame must be refused")
	}
	if _, err := client.Open(first); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Open(first); err == nil {
		t.Fatal("a replayed frame must be refused")
	}
	if _, err := client.Open(second); err != nil {
		t.Fatalf("in-order frame refused: %v", err)
	}
}

func TestChannelsArePeerSpecific(t *testing.T) {
	host, _, _, _ := handshake(t)
	_, stranger, _, _ := handshake(t)
	sealed, err := host.Seal([]byte("for the paired peer"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stranger.Open(sealed); err == nil {
		t.Fatal("another peer must not open frames sealed for a different channel")
	}
}

func TestHandshakeSignatureBinding(t *testing.T) {
	hp := newPeer(t)
	cp := newPeer(t)
	offer, err := ClientOffer(cp.xk, cp.ed)
	if err != nil {
		t.Fatal(err)
	}
	// A device-bound handshake must match the paired key.
	if _, _, err := HostAccept(hp.xk, hp.ed, offer, encodeKey(cp.pub)); err != nil {
		t.Fatalf("matching device key: %v", err)
	}
	if _, _, err := HostAccept(hp.xk, hp.ed, offer, encodeKey(hp.pub)); err == nil {
		t.Fatal("a handshake key that differs from the paired device must be rejected")
	}
	// A tampered signature is rejected.
	bad := offer
	badSig := []byte(bad.Sig)
	badSig[0] ^= 0x01
	bad.Sig = string(badSig)
	if _, _, err := HostAccept(hp.xk, hp.ed, bad, ""); err == nil {
		t.Fatal("a tampered offer signature must be rejected")
	}
	// The client refuses an accept whose signature does not verify against the
	// host identity it was given.
	accept, _, err := HostAccept(hp.xk, hp.ed, offer, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ClientFinish(cp.xk, offer, accept, encodeKey(hp.pub)); err != nil {
		t.Fatalf("valid accept refused: %v", err)
	}
	tampered := accept
	acceptSig := []byte(tampered.Sig)
	acceptSig[0] ^= 0x01
	tampered.Sig = string(acceptSig)
	if _, err := ClientFinish(cp.xk, offer, tampered, encodeKey(hp.pub)); err == nil {
		t.Fatal("a tampered accept must be refused")
	}
	// The client refuses an accept signed by the wrong host identity.
	other := newPeer(t)
	wrongAccept, _, err := HostAccept(hp.xk, other.ed, offer, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ClientFinish(cp.xk, offer, wrongAccept, encodeKey(hp.pub)); err == nil {
		t.Fatal("an accept from a different host key must be refused")
	}
}

func TestChannelExhaustsGracefully(t *testing.T) {
	_, client, _, _ := handshake(t)
	client.send = MaxSeq
	if _, err := client.Seal([]byte("x")); err != ErrChannelExhausted {
		t.Fatalf("exhausted channel: err=%v", err)
	}
}

// Identical plaintexts at seq=0 in opposite directions must produce distinct
// ciphertexts (separate directional keys/nonces), and a sender must not be able
// to open its own outbound frame.
func TestDirectionalKeysDiffer(t *testing.T) {
	host, client, _, _ := handshake(t)
	plain := []byte("identical-seq0-payload")
	fromHost, err := host.Seal(plain)
	if err != nil {
		t.Fatal(err)
	}
	fromClient, err := client.Seal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(fromHost, fromClient) {
		t.Fatal("host and client seq=0 ciphertexts are identical (directional key reuse)")
	}
	if _, err := host.Open(fromHost); err == nil {
		t.Fatal("host must not open a frame sealed with the host-to-client key")
	}
	if _, err := client.Open(fromClient); err == nil {
		t.Fatal("client must not open a frame sealed with the client-to-host key")
	}
	if got, err := client.Open(fromHost); err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("client open host frame = %q err=%v", got, err)
	}
	if got, err := host.Open(fromClient); err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("host open client frame = %q err=%v", got, err)
	}
}

// Reusing the same Ed25519 device identities across connections still yields
// independent ephemeral X25519 keys, so a captured handshake plus discarded
// ephemeral secrets cannot decrypt another session's frames.
func TestEphemeralKeysProvideSessionIndependence(t *testing.T) {
	hp := newPeer(t)
	cp := newPeer(t)

	xk1, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hxk1, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	offer1, err := ClientOffer(xk1, cp.ed)
	if err != nil {
		t.Fatal(err)
	}
	accept1, host1, err := HostAccept(hxk1, hp.ed, offer1, encodeKey(cp.pub))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ClientFinish(xk1, offer1, accept1, encodeKey(hp.pub)); err != nil {
		t.Fatal(err)
	}

	// Second connection with the exact same Ed25519 device keys uses fresh
	// ephemeral X25519 keys.
	xk2, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hxk2, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	offer2, err := ClientOffer(xk2, cp.ed)
	if err != nil {
		t.Fatal(err)
	}
	accept2, _, err := HostAccept(hxk2, hp.ed, offer2, encodeKey(cp.pub))
	if err != nil {
		t.Fatal(err)
	}
	client2, err := ClientFinish(xk2, offer2, accept2, encodeKey(hp.pub))
	if err != nil {
		t.Fatal(err)
	}
	if offer1.XPub == offer2.XPub || accept1.XPub == accept2.XPub {
		t.Fatal("ephemeral X25519 keys must differ per connection")
	}

	sealed1, err := host1.Seal([]byte("session-1-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client2.Open(sealed1); err == nil {
		t.Fatal("a new session with fresh ephemeral keys must not open a previous session's frame")
	}
	// Attempting ClientFinish with a wrong/fresh X25519 key against a captured
	// handshake cannot recover session 1's channel either.
	xkOther, _ := ecdh.X25519().GenerateKey(rand.Reader)
	badClient, err := ClientFinish(xkOther, offer1, accept1, encodeKey(hp.pub))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := badClient.Open(sealed1); err == nil {
		t.Fatal("frames captured from session 1 must stay undecryptable without session 1's ephemeral key")
	}
}
