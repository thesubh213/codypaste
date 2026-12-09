// Package api implements the CLI's client for the CodyPaste HTTP API.
//
// Transport rules enforced here: TLS only (plaintext solely for loopback with
// an explicit flag), certificate errors are fatal, no skip-verify path exists,
// and tokens never appear in URLs, logs, or JSON output.
package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/credentials"
	"github.com/thesubh213/codypaste/cli/internal/entitlements"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/fsutil"
	"github.com/thesubh213/codypaste/cli/internal/machineid"
)

// Client is an authenticated API client.
type Client struct {
	Base     string
	Profile  string
	Insecure bool
	Timeout  time.Duration
	HTTP     *http.Client
	Creds    *credentials.Credentials
	Store    *credentials.Store

	anonymous string
}

// Problem is an RFC 9457 problem-details body.
type Problem struct {
	Type      string `json:"type"`
	Title     string `json:"title"`
	Status    int    `json:"status"`
	Detail    string `json:"detail"`
	Code      string `json:"code"`
	RequestID string `json:"requestId"`
}

func (p *Problem) Error() string {
	msg := p.Detail
	if msg == "" {
		msg = p.Title
	}
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d", p.Status)
	}
	if p.Code != "" {
		return fmt.Sprintf("%s (%s)", msg, p.Code)
	}
	return msg
}

// New builds a client, enforcing the transport policy.
func New(base, profile string, insecure bool, timeout time.Duration) (*Client, error) {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	base = strings.TrimSuffix(base, "/")
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return nil, exitcode.Usagef("invalid API URL %q", base)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !insecure || !isLoopback(u.Hostname()) {
			return nil, exitcode.Refusedf("refusing plaintext HTTP to %s; TLS is required (plaintext is allowed only for loopback with --insecure-localhost)", u.Host)
		}
	default:
		return nil, exitcode.Usagef("unsupported API scheme %q", u.Scheme)
	}
	return &Client{
		Base:     base,
		Profile:  profile,
		Insecure: insecure,
		Timeout:  timeout,
		HTTP: &http.Client{
			Timeout: timeout,
			Jar:     newJar(),
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
				DialContext:     (&net.Dialer{Timeout: timeout}).DialContext,
			},
		},
	}, nil
}

func newJar() http.CookieJar {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil
	}
	return jar
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// SetStore attaches credential storage and loads existing credentials.
func (c *Client) SetStore(s *credentials.Store) error {
	c.Store = s
	creds, err := s.Load()
	if err != nil {
		return err
	}
	c.Creds = creds
	if creds == nil {
		c.anonymous = c.loadAnonymous()
	}
	return nil
}

func (c *Client) anonymousPath() string {
	// Defense in depth (config validation already rejects separators): the
	// profile name must never escape the credential directory.
	name := strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(c.Profile)
	return fmt.Sprintf("%s/anon-%s.json", c.Store.Dir, name)
}

func (c *Client) loadAnonymous() string {
	raw, err := os.ReadFile(c.anonymousPath())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func (c *Client) saveAnonymous(cookie string) {
	c.anonymous = cookie
	if c.Store == nil {
		return
	}
	_ = fsutil.WriteFileAtomic(c.anonymousPath(), []byte(cookie+"\n"), 0o600)
}

// LoggedIn reports whether an account token is present.
func (c *Client) LoggedIn() bool {
	return c.Creds != nil && c.Creds.Token != ""
}

// Actor is the /v1/me payload.
type Actor struct {
	UserID       string                     `json:"userId"`
	Email        string                     `json:"email"`
	Name         string                     `json:"name"`
	Anonymous    bool                       `json:"anonymous"`
	Plan         string                     `json:"plan"`
	Entitlements *entitlements.Entitlements `json:"entitlements"`
}

// Me fetches the current actor.
func (c *Client) Me(ctx context.Context) (*Actor, error) {
	var out Actor
	if err := c.do(ctx, http.MethodGet, "/v1/me", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Entitlements fetches the effective plan snapshot. Without an identity there
// is no server answer; the caller falls back to its local defaults.
func (c *Client) Entitlements(ctx context.Context) (*entitlements.Entitlements, error) {
	if !c.LoggedIn() && c.anonymous == "" {
		return nil, fmt.Errorf("no identity: local defaults apply")
	}
	actor, err := c.Me(ctx)
	if err != nil {
		return nil, err
	}
	if actor.Entitlements == nil {
		e := entitlements.Free()
		e.Plan = firstNonEmpty(actor.Plan, "free")
		return &e, nil
	}
	e := actor.Entitlements
	if e.Plan == "" {
		e.Plan = firstNonEmpty(actor.Plan, "free")
	}
	e.Source = "server"
	if e.FetchedAt.IsZero() {
		e.FetchedAt = time.Now().UTC()
	}
	if e.Features == nil {
		e.Features = map[string]bool{}
	}
	return e, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// LeaseResponse is the POST /v1/leases payload: a short-lived Ed25519-signed
// plan lease the CLI verifies offline until it expires.
type LeaseResponse struct {
	Lease     string `json:"lease"`
	Plan      string `json:"plan"`
	ExpiresAt string `json:"expiresAt,omitempty"`
}

// RefreshLease requests a fresh plan lease bound to this device's fingerprint.
// The lease is verified against pinned publisher keys by the entitlements
// package; the server never needs to be reachable again until it expires.
func (c *Client) RefreshLease(ctx context.Context) (*LeaseResponse, error) {
	if !c.LoggedIn() {
		return nil, exitcode.Refusedf("sign in first: codypaste auth login")
	}
	fp, err := machineid.Fingerprint()
	if err != nil {
		fp = machineid.FingerprintOrHostname()
	}
	var out LeaseResponse
	if err := c.do(ctx, http.MethodPost, "/v1/leases", map[string]string{"fp": fp}, &out); err != nil {
		return nil, err
	}
	if out.Lease == "" {
		return nil, fmt.Errorf("the API returned an empty lease")
	}
	return &out, nil
}

// Pad mirrors the normative pad payload.
type Pad struct {
	PadID     string    `json:"padId"`
	FileID    string    `json:"fileId"`
	ShareURL  string    `json:"shareUrl"`
	Role      string    `json:"role"`
	Language  string    `json:"language"`
	ExpiresAt string    `json:"expiresAt"`
	Limits    PadLimits `json:"limits"`
}

// PadLimits is the capacity block.
type PadLimits struct {
	Editors                int `json:"editors"`
	Files                  int `json:"files"`
	ExecutionMinutesPerDay int `json:"executionMinutesPerDay"`
}

// CreatePad creates an anonymous or authenticated pad.
func (c *Client) CreatePad(ctx context.Context, language string) (*Pad, error) {
	return c.CreatePadOptions(ctx, PadOptions{Language: language})
}

// PadOptions are the create-pad inputs.
type PadOptions struct {
	Language   string
	TemplateID string
	TTLDays    int
}

// CreatePadOptions creates a pad with template and TTL options.
func (c *Client) CreatePadOptions(ctx context.Context, opts PadOptions) (*Pad, error) {
	body := map[string]any{"language": opts.Language}
	if opts.TemplateID != "" {
		body["templateId"] = opts.TemplateID
	}
	if opts.TTLDays > 0 {
		body["ttlDays"] = opts.TTLDays
	}
	var out Pad
	if err := c.do(ctx, http.MethodPost, "/v1/pads", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetPad resolves a pad by share ID.
func (c *Client) GetPad(ctx context.Context, padID string) (*Pad, error) {
	var out Pad
	if err := c.do(ctx, http.MethodGet, "/v1/pads/"+url.PathEscape(padID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ClaimPad upgrades a pad into a workspace.
func (c *Client) ClaimPad(ctx context.Context, padID, workspaceName string) (string, error) {
	var out struct {
		WorkspaceID string `json:"workspaceId"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/pads/"+url.PathEscape(padID)+"/claim", map[string]any{"workspaceName": workspaceName}, &out); err != nil {
		return "", err
	}
	return out.WorkspaceID, nil
}

// Workspace is a workspace record.
type Workspace struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Role      string `json:"role"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

// ListWorkspaces lists memberships.
func (c *Client) ListWorkspaces(ctx context.Context) ([]Workspace, error) {
	var out struct {
		Data []Workspace `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/workspaces", nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// Snapshot is a history entry.
type Snapshot struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	CreatedAt   string `json:"createdAt"`
	CreatedBy   string `json:"createdBy"`
	FileCount   int    `json:"fileCount"`
	Bytes       int64  `json:"bytes"`
}

// ListSnapshots lists a project's snapshots.
func (c *Client) ListSnapshots(ctx context.Context, projectID string) ([]Snapshot, error) {
	var out struct {
		Data []Snapshot `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/snapshots", nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// CreateSnapshot creates a named snapshot.
func (c *Client) CreateSnapshot(ctx context.Context, projectID, name, description string) (*Snapshot, error) {
	var out Snapshot
	if err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/snapshots",
		map[string]any{"name": name, "description": description}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DiffHunk mirrors the normative diff payload.
type DiffHunk struct {
	Type     string   `json:"type"`
	OldStart int      `json:"oldStart"`
	NewStart int      `json:"newStart"`
	Lines    []string `json:"lines"`
}

// DiffFile is one file's diff.
type DiffFile struct {
	FileID string     `json:"fileId"`
	Path   string     `json:"path"`
	Status string     `json:"status"`
	Hunks  []DiffHunk `json:"hunks"`
}

// DiffResponse is the diff endpoint payload.
type DiffResponse struct {
	Left      map[string]any `json:"left"`
	Right     map[string]any `json:"right"`
	Files     []DiffFile     `json:"files"`
	Truncated bool           `json:"truncated"`
}

// Diff computes a snapshot diff server-side.
func (c *Client) Diff(ctx context.Context, projectID, left, right, fileID string) (*DiffResponse, error) {
	q := url.Values{}
	q.Set("left", left)
	q.Set("right", right)
	if fileID != "" {
		q.Set("fileId", fileID)
	}
	var out DiffResponse
	if err := c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/diff?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RestoreSnapshot restores a snapshot, creating a safety snapshot first.
func (c *Client) RestoreSnapshot(ctx context.Context, projectID, snapshotID string) (string, error) {
	var out struct {
		NewSnapshotID string `json:"newSnapshotId"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/restore",
		map[string]any{"snapshotId": snapshotID, "createSafetySnapshot": true}, &out); err != nil {
		return "", err
	}
	return out.NewSnapshotID, nil
}

// RunLimits is the execution quota block.
type RunLimits struct {
	WallMs   int `json:"wallMs"`
	CPUMs    int `json:"cpuMs"`
	MemMb    int `json:"memMb"`
	OutputKb int `json:"outputKb"`
}

// RunChannel identifies the realtime channel for a run.
type RunChannel struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Run is the normative execution payload.
type Run struct {
	RunID    string     `json:"runId"`
	Tier     string     `json:"tier"`
	Language string     `json:"language"`
	Status   string     `json:"status"`
	Limits   RunLimits  `json:"limits"`
	Channel  RunChannel `json:"channel"`
	QueuedAt string     `json:"queuedAt"`
	ExitCode *int       `json:"exitCode,omitempty"`
	Chunks   []RunChunk `json:"chunks,omitempty"`
}

// RunChunk is one streamed output record.
type RunChunk struct {
	Seq    int    `json:"seq"`
	Stream string `json:"stream"`
	Data   string `json:"data"`
}

// StartRun queues a sandboxed execution for a cloud file.
func (c *Client) StartRun(ctx context.Context, fileID, language, tier, stdin string) (*Run, error) {
	body := map[string]any{"fileId": fileID, "language": language}
	if tier != "" {
		body["tier"] = tier
	}
	if stdin != "" {
		body["stdin"] = stdin
	}
	var out Run
	if err := c.do(ctx, http.MethodPost, "/v1/runs", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetRun fetches run state, optionally with all chunks so far.
func (c *Client) GetRun(ctx context.Context, runID string, includeChunks bool) (*Run, error) {
	path := "/v1/runs/" + url.PathEscape(runID)
	if includeChunks {
		path += "?include=chunks"
	}
	var out Run
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetRunChunks fetches chunks after the given sequence number. A negative
// after asks for the log from the beginning (the optional query is omitted).
func (c *Client) GetRunChunks(ctx context.Context, runID string, after int) ([]RunChunk, error) {
	var out []RunChunk
	path := "/v1/runs/" + url.PathEscape(runID) + "/chunks"
	if after >= 0 {
		path += fmt.Sprintf("?after=%d", after)
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CancelRun asks the platform to stop a run.
func (c *Client) CancelRun(ctx context.Context, runID string) error {
	return c.do(ctx, http.MethodPost, "/v1/runs/"+url.PathEscape(runID)+"/cancel", nil, nil)
}

// RunFinished reports whether a status is terminal.
func RunFinished(status string) bool {
	switch strings.ToLower(status) {
	case "succeeded", "failed", "canceled", "cancelled", "timed_out", "timeout", "error", "killed":
		return true
	}
	return false
}

// ChatMessage is one workspace chat message.
type ChatMessage struct {
	ID     string `json:"id"`
	Author string `json:"author"`
	Body   string `json:"body"`
	TS     string `json:"createdAt"`
}

// ListChat lists recent chat messages.
func (c *Client) ListChat(ctx context.Context, workspaceID string, limit int) ([]ChatMessage, error) {
	if limit <= 0 {
		limit = 50
	}
	var out struct {
		Data []ChatMessage `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/v1/workspaces/%s/chat?limit=%d", url.PathEscape(workspaceID), limit), nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// PostChat sends a chat message.
func (c *Client) PostChat(ctx context.Context, workspaceID, body string) (*ChatMessage, error) {
	var out ChatMessage
	if err := c.do(ctx, http.MethodPost, "/v1/workspaces/"+url.PathEscape(workspaceID)+"/chat", map[string]any{"body": body}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Member is a workspace member.
type Member struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
	Role  string `json:"role"`
}

// ListMembers lists workspace members.
func (c *Client) ListMembers(ctx context.Context, workspaceID string) ([]Member, error) {
	var out []Member
	if err := c.do(ctx, http.MethodGet, "/v1/workspaces/"+url.PathEscape(workspaceID)+"/members", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateInvite creates a share invite.
func (c *Client) CreateInvite(ctx context.Context, workspaceID, role, email, expiresIn string) (string, error) {
	body := map[string]any{"role": role}
	if email != "" {
		body["email"] = email
	}
	if expiresIn != "" {
		body["expiresIn"] = expiresIn
	}
	var out struct {
		InviteURL string `json:"inviteUrl"`
		InviteID  string `json:"inviteId"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/workspaces/"+url.PathEscape(workspaceID)+"/invites", body, &out); err != nil {
		return "", err
	}
	return firstNonEmpty(out.InviteURL, out.InviteID), nil
}

// SetMemberRole changes a member's role.
func (c *Client) SetMemberRole(ctx context.Context, workspaceID, memberID, role string) error {
	return c.do(ctx, http.MethodPatch,
		"/v1/workspaces/"+url.PathEscape(workspaceID)+"/members/"+url.PathEscape(memberID),
		map[string]any{"role": role}, nil)
}

// Logout revokes the session server-side.
func (c *Client) Logout(ctx context.Context) error {
	if !c.LoggedIn() {
		return nil
	}
	err := c.do(ctx, http.MethodPost, "/v1/auth/logout", nil, nil)
	if c.Store != nil {
		_ = c.Store.Delete()
	}
	c.Creds = nil
	return err
}

// do performs one request with the session cookie or bearer token.
func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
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
		return exitcode.Usagef("invalid request: %v", err)
	}
	req.Header.Set("User-Agent", buildinfo.UserAgent)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	if c.Creds != nil && c.Creds.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Creds.Token)
	}
	if c.anonymous != "" {
		req.Header.Set("Cookie", "__Host-codypaste-session="+c.anonymous)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return exitcode.Networkf("cannot reach %s: %v", c.Base, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return exitcode.Networkf("failed reading response: %v", err)
	}
	if resp.StatusCode >= 400 {
		return c.mapError(resp, raw)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return exitcode.Networkf("invalid response from the API: %v", err)
	}
	return nil
}

func (c *Client) mapError(resp *http.Response, raw []byte) error {
	var p Problem
	_ = json.Unmarshal(raw, &p)
	if p.Status == 0 {
		p.Status = resp.StatusCode
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return exitcode.Authf("not signed in or the session expired; run `codypaste auth login`")
	case resp.StatusCode == http.StatusPaymentRequired:
		return exitcode.Premiumf("%s", p.Error())
	case resp.StatusCode == http.StatusTooManyRequests:
		return exitcode.Networkf("rate limited by the API; retry after %s", firstNonEmpty(resp.Header.Get("Retry-After"), "a moment"))
	case resp.StatusCode == http.StatusNotFound:
		return exitcode.NotFoundf("%s", p.Error())
	case resp.StatusCode == http.StatusRequestEntityTooLarge:
		return exitcode.Constraintf("%s", p.Error())
	case resp.StatusCode == http.StatusConflict:
		return exitcode.Refusedf("%s", p.Error())
	case resp.StatusCode == http.StatusForbidden:
		return exitcode.Refusedf("%s", p.Error())
	case resp.StatusCode >= 500:
		return exitcode.Networkf("the API is unavailable (HTTP %d); %s", resp.StatusCode, p.Error())
	default:
		return exitcode.New(exitcode.Generic, "%s", p.Error())
	}
}

// LoginFlow runs the browser device flow against /v1/auth/cli.
//
// It starts a loopback listener, opens the browser at the CLI auth URL with a
// loopback redirect, and waits for the one-time code. No token is ever pasted.
func (c *Client) LoginFlow(ctx context.Context, openBrowser func(string) error, out io.Writer) (*credentials.Credentials, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, exitcode.Networkf("cannot open a loopback listener: %v", err)
	}
	defer ln.Close()

	redirect := "http://" + ln.Addr().String() + "/callback"
	state := fsutil.RandomHex(16)
	loginURL := c.Base + "/v1/auth/cli?" + url.Values{"redirect": {redirect}, "state": {state}}.Encode()

	type result struct {
		token    string
		exchange bool
		err      error
	}
	got := make(chan result, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("state") != state {
			// Not our browser returning: a stray local request (scanner,
			// favicon probe, another app's callback guess) must not abort
			// the login the user is completing in their browser.
			http.Error(w, "state mismatch", http.StatusBadRequest)
			return
		}
		if e := q.Get("error"); e != "" {
			http.Error(w, e, http.StatusBadRequest)
			select {
			case got <- result{err: fmt.Errorf("%s", e)}:
			default:
			}
			return
		}
		token := q.Get("code")
		if token == "" {
			token = q.Get("token")
		}
		if token == "" {
			http.Error(w, "missing code", http.StatusBadRequest)
			select {
			case got <- result{err: fmt.Errorf("missing code")}:
			default:
			}
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<!doctype html><title>Signed in</title><p>Signed in. You can close this tab and return to the terminal.")
		select {
		case got <- result{token: token, exchange: q.Get("exchange") == "1"}:
		default:
		}
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(shutdownCtx)
		cancel()
	}()

	if out != nil {
		fmt.Fprintf(out, "Opening %s\n", loginURL)
		fmt.Fprintf(out, "If your browser does not open, visit that URL and approve the CLI.\n")
	}
	if openBrowser != nil {
		if err := openBrowser(loginURL); err != nil && out != nil {
			fmt.Fprintf(out, "Could not open a browser: %v\n", err)
		}
	}

	select {
	case <-ctx.Done():
		return nil, exitcode.Networkf("login cancelled")
	case res := <-got:
		if res.err != nil {
			return nil, exitcode.Authf("login failed: %v", res.err)
		}
		token := res.token
		if res.exchange {
			var ex struct {
				Token string `json:"token"`
			}
			if err := c.do(ctx, http.MethodPost, "/v1/auth/exchange", map[string]string{
				"code":  res.token,
				"state": state,
			}, &ex); err != nil {
				return nil, err
			}
			if ex.Token == "" {
				return nil, exitcode.Authf("login failed: API returned an empty session token")
			}
			token = ex.Token
		}
		creds := &credentials.Credentials{Token: token, API: c.Base}
		if c.Store != nil {
			if err := c.Store.Save(creds); err != nil {
				return nil, exitcode.Refusedf("could not store credentials: %v", err)
			}
			if !c.Store.FallbackProtected() {
				if out != nil {
					fmt.Fprintf(out, "warning: credentials are stored in an unencrypted file; install a keyring (or Windows DPAPI) for protected storage\n")
				}
			}
		}
		c.Creds = creds
		return creds, nil
	case <-time.After(5 * time.Minute):
		return nil, exitcode.Authf("login timed out after 5 minutes")
	}
}

// Ping verifies DNS, TLS, and that the API answers. It also returns the
// server's Date header when present so `doctor` can report clock skew.
func (c *Client) Ping(ctx context.Context) (time.Duration, time.Time, error) {
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/healthz", nil)
	if err != nil {
		return 0, time.Time{}, err
	}
	req.Header.Set("User-Agent", buildinfo.UserAgent)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("%w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 500 {
		return 0, time.Time{}, fmt.Errorf("API health check returned HTTP %d", resp.StatusCode)
	}
	serverTime, _ := http.ParseTime(resp.Header.Get("Date"))
	return time.Since(start), serverTime, nil
}

// WSUrl derives the WebSocket base for this API (`/sync` uses the same host).
func (c *Client) WSUrl() string {
	u, err := url.Parse(c.Base)
	if err != nil {
		return ""
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	default:
		u.Scheme = "ws"
	}
	return u.String()
}

// CookieHeader returns the session cookies for the API host, for the WebSocket
// handshake.
func (c *Client) CookieHeader() string {
	if c.HTTP == nil || c.HTTP.Jar == nil {
		return ""
	}
	u, err := url.Parse(c.Base)
	if err != nil {
		return ""
	}
	var parts []string
	for _, cookie := range c.HTTP.Jar.Cookies(u) {
		parts = append(parts, cookie.Name+"="+cookie.Value)
	}
	return strings.Join(parts, "; ")
}

// ShareToken extracts a pad token from a share URL fragment or query.
func ParseShareURL(raw string) (padID, token string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", exitcode.Usagef("a session URL or id is required")
	}
	if !strings.Contains(raw, "://") {
		if strings.Contains(raw, "/") {
			raw = "https://" + raw
		} else {
			return raw, "", nil
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", exitcode.Usagef("invalid session URL %q", raw)
	}
	padID = strings.TrimPrefix(u.Path, "/")
	padID = strings.TrimPrefix(padID, "p/")
	padID = strings.Trim(padID, "/")
	if padID == "" {
		return "", "", exitcode.Usagef("session URL has no session id")
	}
	if frag := u.Fragment; strings.HasPrefix(frag, "lease=") {
		token = strings.TrimPrefix(frag, "lease=")
	} else if frag != "" {
		token = frag
	}
	if token == "" {
		token = u.Query().Get("token")
	}
	return padID, token, nil
}
