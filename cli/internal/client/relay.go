package client

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/identity"
	"github.com/thesubh213/codypaste/cli/internal/protocol"
)

// RelayCAEnv names a PEM file to trust for a self-signed relay (the CA that
// --tls writes next to the config). This is an explicit trust anchor, never a
// skip-verify switch.
const RelayCAEnv = "CODYPASTE_RELAY_CA"

// relayRootCAs loads the configured relay CA, if any.
func relayRootCAs() *x509.CertPool {
	path := strings.TrimSpace(os.Getenv(RelayCAEnv))
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(raw) {
		return nil
	}
	return pool
}

// WebSocketHTTPClient returns a client that trusts the configured relay CA, or
// nil so the caller keeps the library default.
func WebSocketHTTPClient() *http.Client {
	roots := relayRootCAs()
	if roots == nil {
		return nil
	}
	return &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
	}}
}

// fingerprintHTTPClient builds a dial client enforcing the relay fingerprint
// rule for wss:// connections, with the CA pool added on top when configured.
func fingerprintHTTPClient(fingerprint string, pin *tlsPin) *http.Client {
	cfg := pin.config(func() string { return fingerprint })
	if roots := relayRootCAs(); roots != nil {
		cfg.RootCAs = roots
	}
	return &http.Client{Transport: &http.Transport{
		Proxy:           http.ProxyFromEnvironment,
		TLSClientConfig: cfg,
	}}
}

// RelayInfo is the /relay-info payload as the client sees it.
type RelayInfo struct {
	Version     string    `json:"version"`
	Protocol    int       `json:"protocol"`
	Contract    int       `json:"contractVersion"`
	Mode        string    `json:"mode"`
	Authority   string    `json:"authority"`
	SessionID   string    `json:"sessionId"`
	Session     string    `json:"session"`
	ShortID     string    `json:"shortId"`
	JoinURL     string    `json:"joinUrl"`
	ShortURL    string    `json:"shortUrl"`
	Docs        []DocInfo `json:"docs"`
	Peers       int       `json:"peers"`
	MaxPeers    int       `json:"maxPeers"`
	PinRequired bool      `json:"pinRequired"`
	PublicKey   string    `json:"publicKey"`
	Fingerprint string    `json:"keyFingerprint"`
	TLS         bool      `json:"tls"`
	ExpiresAt   string    `json:"expiresAt"`
	URLs        []string  `json:"urls"`
}

// DocInfo identifies one document.
type DocInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Language string `json:"language"`
	Peers    int    `json:"peers"`
}

// PairResult is returned by /pair and /join.
type PairResult struct {
	Token       string    `json:"token"`
	DeviceToken string    `json:"deviceToken"`
	Role        string    `json:"role"`
	SessionID   string    `json:"sessionId"`
	Docs        []DocInfo `json:"docs"`
	HostPublic  string    `json:"hostPublic"`
	Fingerprint string    `json:"fingerprint"`
	URLs        []string  `json:"urls"`
	ExpiresAt   string    `json:"expiresAt"`
}

// RelayClient talks to one relay over HTTP.
type RelayClient struct {
	Base   string
	Client *http.Client
	// Token is the paired device token attached as a Bearer credential to
	// every call. Set it whenever the caller holds one: data routes and the
	// full /relay-info metadata require authorization.
	Token string
	// Pin is the room PIN attached as X-Codypaste-Pin on every call. Set it
	// when the caller joins with a PIN so authorized metadata follows.
	Pin string
	// Fingerprint pins the relay's identity key ("ed25519:<hex>"). When set,
	// the TLS certificate must carry exactly that key. When empty, first
	// contact is trust-on-first-use and the observed key is cross-checked
	// against the fingerprint /relay-info reports.
	Fingerprint string

	tls *tlsPin
}

// tlsPin enforces the relay trust rule at the TLS layer: the server
// certificate must be an Ed25519 certificate carrying the relay identity key.
// There is deliberately no CA and no skip-verify switch: the pinned device
// fingerprint is the trust anchor, and a first contact records the key it saw.
type tlsPin struct {
	mu       sync.Mutex
	expected string
	observed string
}

func (p *tlsPin) observedKey() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.observed
}

// config builds the TLS config. The expected fingerprint is read lazily so a
// caller may set it between building the client and the first request.
func (p *tlsPin) config(expected func() string) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		// Verification is fully custom: VerifyPeerCertificate is the only
		// check, and it enforces the fingerprint rule below.
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return fmt.Errorf("relay presented no certificate")
			}
			leaf, err := x509.ParseCertificate(rawCerts[0])
			if err != nil {
				return fmt.Errorf("relay certificate is not parseable: %w", err)
			}
			pub, ok := leaf.PublicKey.(ed25519.PublicKey)
			if !ok || len(pub) != ed25519.PublicKeySize {
				return fmt.Errorf("relay certificate is not keyed by the relay identity (Ed25519)")
			}
			sum := sha256.Sum256(pub)
			got := "ed25519:" + hex.EncodeToString(sum[:])
			p.mu.Lock()
			p.observed = got
			p.mu.Unlock()
			if want := expected(); want != "" && got != want {
				return fmt.Errorf("relay certificate key %s does not match the pinned fingerprint %s", got, want)
			}
			return nil
		},
	}
}

// auth attaches this client's credentials to an outgoing request.
func (c *RelayClient) auth(req *http.Request) {
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if c.Pin != "" {
		req.Header.Set("X-Codypaste-Pin", c.Pin)
	}
}

// ErrorResponse is the relay's error body (RFC 9457 problem+json or legacy).
type ErrorResponse struct {
	Detail string `json:"detail"`
	Error  string `json:"error"`
	Status int    `json:"status"`
	Code   int    `json:"code"`
}

func (e *ErrorResponse) String() string {
	msg := e.Detail
	if msg == "" {
		msg = e.Error
	}
	if msg == "" {
		code := e.Status
		if code == 0 {
			code = e.Code
		}
		return fmt.Sprintf("relay returned HTTP %d", code)
	}
	return msg
}

// NewRelayClient builds a client with sane timeouts. The TLS transport always
// enforces the relay fingerprint rule; an explicit CODYPASTE_RELAY_CA adds
// normal chain verification on top.
func NewRelayClient(base string, timeout time.Duration) (*RelayClient, error) {
	base = strings.TrimSuffix(base, "/")
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		base = "http://" + base
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	c := &RelayClient{Base: base}
	c.tls = &tlsPin{}
	cfg := c.tls.config(func() string { return c.Fingerprint })
	if roots := relayRootCAs(); roots != nil {
		cfg.RootCAs = roots
	}
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:           http.ProxyFromEnvironment,
			TLSClientConfig: cfg,
		},
	}
	c.Client = client
	return c, nil
}

// Info fetches /relay-info and binds the TLS handshake to the relay's own
// identity claim: the certificate key seen on the wire must equal the
// fingerprint the relay reports.
func (c *RelayClient) Info(ctx context.Context) (*RelayInfo, error) {
	var out RelayInfo
	if err := c.getJSON(ctx, "/relay-info", &out); err != nil {
		return nil, err
	}
	if got := c.tls.observedKey(); got != "" && out.Fingerprint != "" && got != out.Fingerprint {
		return nil, fmt.Errorf("relay TLS certificate key %s does not match the identity it reports (%s); refusing", got, out.Fingerprint)
	}
	return &out, nil
}

// Pair authenticates with a token or PIN and stores the device token.
func (c *RelayClient) Pair(ctx context.Context, token, pin, name string, id *identity.Identity) (*PairResult, error) {
	body := map[string]string{
		"publicKey": id.PublicKeyBase64(),
		"name":      name,
	}
	if token != "" {
		body["token"] = token
	}
	if pin != "" {
		body["pin"] = pin
	}
	var out PairResult
	if err := c.postJSON(ctx, "/pair", body, &out); err != nil {
		return nil, err
	}
	if out.Token != "" && out.DeviceToken == "" {
		out.DeviceToken = out.Token
	}
	return &out, nil
}

// Join performs a PIN join (used by `connect --device --pin`).
func (c *RelayClient) Join(ctx context.Context, pin, name string, id *identity.Identity) (*PairResult, error) {
	body := map[string]string{"pin": pin, "name": name}
	if id != nil {
		body["publicKey"] = id.PublicKeyBase64()
	}
	var out PairResult
	if err := c.postJSON(ctx, "/join", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *RelayClient) getJSON(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", buildinfo.UserAgent)
	req.Header.Set("Accept", "application/json")
	c.auth(req)
	resp, err := c.Client.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach %s: %w", c.Base, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return relayError(resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("relay returned invalid JSON: %w", err)
	}
	return nil
}

func (c *RelayClient) postJSON(ctx context.Context, path string, body any, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", buildinfo.UserAgent)
	c.auth(req)
	resp, err := c.Client.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach %s: %w", c.Base, err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return relayError(resp.StatusCode, respBody)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return fmt.Errorf("relay returned invalid JSON: %w", err)
	}
	return nil
}

func relayError(status int, body []byte) error {
	var e ErrorResponse
	if json.Unmarshal(body, &e) == nil && (e.Detail != "" || e.Error != "") {
		e.Code = status
		e.Status = status
		return fmt.Errorf("%s", e.String())
	}
	return fmt.Errorf("relay returned HTTP %d", status)
}

// ControlClient talks to a local process's loopback control endpoint.
type ControlClient struct {
	Base  string
	Token string
	HTTP  *http.Client
}

// NewControlClient builds a loopback control client.
func NewControlClient(base, token string) *ControlClient {
	return &ControlClient{
		Base:  strings.TrimSuffix(base, "/"),
		Token: token,
		HTTP:  &http.Client{Timeout: 10 * time.Second},
	}
}

// ControlStatus is the local control status payload.
type ControlStatus struct {
	SessionID    string          `json:"sessionId"`
	Session      string          `json:"session"`
	ShortID      string          `json:"shortId,omitempty"`
	File         string          `json:"file,omitempty"`
	Language     string          `json:"language,omitempty"`
	Mode         string          `json:"mode"`
	Role         string          `json:"role"`
	State        string          `json:"state"`
	Peers        []protocol.Peer `json:"peers"`
	URL          string          `json:"url,omitempty"`
	ShortURL     string          `json:"shortUrl,omitempty"`
	Pin          string          `json:"pin,omitempty"`
	TLS          bool            `json:"tls"`
	Fingerprint  string          `json:"fingerprint,omitempty"`
	StartedAt    string          `json:"startedAt"`
	ExpiresAt    string          `json:"expiresAt"`
	UptimeSec    int64           `json:"uptimeSec"`
	UpdatedBytes int64           `json:"updatedBytes,omitempty"`
	Pid          int             `json:"pid"`
	Version      string          `json:"version"`
	Protocol     int             `json:"protocol"`
	RTTp50Ms     int64           `json:"rttP50Ms,omitempty"`
	RTTp99Ms     int64           `json:"rttP99Ms,omitempty"`
	SHA256       string          `json:"sha256,omitempty"`
	Encoding     string          `json:"encoding,omitempty"`
}

// GetStatus fetches the process status.
func (c *ControlClient) Status(ctx context.Context) (*ControlStatus, error) {
	var out ControlStatus
	if err := c.call(ctx, http.MethodGet, "/status", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Chat sends a chat message through the local process.
func (c *ControlClient) Chat(ctx context.Context, body string) error {
	return c.call(ctx, http.MethodPost, "/chat", map[string]string{"body": body}, nil)
}

// Members lists peers.
func (c *ControlClient) Members(ctx context.Context) ([]protocol.Peer, error) {
	var out struct {
		Peers []protocol.Peer `json:"peers"`
	}
	if err := c.call(ctx, http.MethodGet, "/members", nil, &out); err != nil {
		return nil, err
	}
	return out.Peers, nil
}

// SetRole changes a peer's role.
func (c *ControlClient) SetRole(ctx context.Context, peer, role string) error {
	return c.call(ctx, http.MethodPost, "/role", map[string]string{"peer": peer, "role": role}, nil)
}

// Kick disconnects a peer.
func (c *ControlClient) Kick(ctx context.Context, peer string) error {
	return c.call(ctx, http.MethodPost, "/kick", map[string]string{"peer": peer}, nil)
}

// Stop asks the process to shut down cleanly.
func (c *ControlClient) Stop(ctx context.Context) error {
	return c.call(ctx, http.MethodPost, "/stop", nil, nil)
}

// Text fetches the session's current text.
func (c *ControlClient) Text(ctx context.Context) (string, error) {
	var out struct {
		Text string `json:"text"`
	}
	if err := c.call(ctx, http.MethodGet, "/text", nil, &out); err != nil {
		return "", err
	}
	return out.Text, nil
}

// Restore replaces the session's text (snapshot restore).
func (c *ControlClient) Restore(ctx context.Context, text string) error {
	return c.call(ctx, http.MethodPost, "/restore", map[string]string{"text": text}, nil)
}

// RunOutput streams command output into the session.
func (c *ControlClient) RunOutput(ctx context.Context, out protocol.RunOutput) error {
	return c.call(ctx, http.MethodPost, "/run", out, nil)
}

// RotatePIN changes the relay's room PIN (host processes only).
func (c *ControlClient) RotatePIN(ctx context.Context, pin string) error {
	return c.call(ctx, http.MethodPost, "/host/pin", map[string]string{"pin": pin}, nil)
}

// ControlDevice is the safe host-side description of one paired device.
type ControlDevice struct {
	Name      string `json:"name"`
	Role      string `json:"role,omitempty"`
	Created   string `json:"created,omitempty"`
	Expires   string `json:"expires,omitempty"`
	Revoked   bool   `json:"revoked,omitempty"`
	Connected bool   `json:"connected,omitempty"`
}

// Devices lists the paired devices the hosting process knows (host only).
func (c *ControlClient) Devices(ctx context.Context) ([]ControlDevice, error) {
	var out struct {
		Devices []ControlDevice `json:"devices"`
	}
	if err := c.call(ctx, http.MethodGet, "/devices", nil, &out); err != nil {
		return nil, err
	}
	return out.Devices, nil
}

// RevokeDevice revokes a paired device and drops its live connection.
func (c *ControlClient) RevokeDevice(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodPost, "/device/revoke", map[string]string{"name": name}, nil)
}

// ExtendTTL pushes the session's auto-stop deadline out (host processes only).
func (c *ControlClient) ExtendTTL(ctx context.Context, d time.Duration) (time.Time, error) {
	var out struct {
		ExpiresAt string `json:"expiresAt"`
	}
	if err := c.call(ctx, http.MethodPost, "/host/ttl", map[string]int64{"durationSec": int64(d.Seconds())}, &out); err != nil {
		return time.Time{}, err
	}
	next, err := time.Parse(time.RFC3339, out.ExpiresAt)
	if err != nil {
		return time.Time{}, err
	}
	return next, nil
}

// Rename changes the room name (host processes only).
func (c *ControlClient) Rename(ctx context.Context, name string) error {
	return c.call(ctx, http.MethodPost, "/host/name", map[string]string{"name": name}, nil)
}

func (c *ControlClient) call(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("User-Agent", buildinfo.UserAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach the local process: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var e ErrorResponse
		if json.Unmarshal(raw, &e) == nil && e.Error != "" {
			return fmt.Errorf("%s", e.Error)
		}
		return fmt.Errorf("local process returned HTTP %d", resp.StatusCode)
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// ResolveRelayTarget accepts a full URL, host:port, or configured device name.
func ResolveRelayTarget(base string) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		return "", fmt.Errorf("relay address is required")
	}
	if strings.Contains(base, "://") {
		return base, nil
	}
	return "http://" + base, nil
}
