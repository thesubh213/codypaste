// Package store persists local session metadata, last-synced content, active
// process registrations, and named snapshots.
package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/fsutil"
)

// Session is durable metadata about a session the CLI has seen.
type Session struct {
	ID        string `json:"id"`
	ShortID   string `json:"shortId,omitempty"`
	File      string `json:"file,omitempty"`
	FileID    string `json:"fileId,omitempty"`
	Language  string `json:"language,omitempty"`
	Mode      string `json:"mode"`
	Role      string `json:"role,omitempty"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
	Published bool   `json:"published,omitempty"`

	// ShareURL and RelayURL can embed single-use tokens, so they carry
	// json:"-" and are never emitted in --json or logs. They stay in memory
	// for the process that owns them.
	ShareURL string `json:"-"`
	RelayURL string `json:"-"`
}

// Active is a running session's registry entry, including its loopback control
// endpoint. ControlToken never appears in output.
type Active struct {
	ID           string `json:"id"`
	ShortID      string `json:"shortId,omitempty"`
	PID          int    `json:"pid"`
	ControlURL   string `json:"controlUrl"`
	ControlToken string `json:"controlToken"`
	SessionID    string `json:"sessionId"`
	File         string `json:"file,omitempty"`
	Language     string `json:"language,omitempty"`
	Mode         string `json:"mode"`
	Role         string `json:"role,omitempty"`
	StartedAt    string `json:"startedAt"`
}

// Snapshot is a named point-in-time copy of one session's text.
type Snapshot struct {
	ID          string `json:"id"`
	SessionID   string `json:"sessionId"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	CreatedAt   string `json:"createdAt"`
	Bytes       int64  `json:"bytes"`
	SHA256      string `json:"sha256"`
}

// Store roots all local state.
type Store struct {
	Dir string
}

// New builds a store rooted at dir.
func New(dir string) *Store { return &Store{Dir: dir} }

func (s *Store) sessionsDir() string  { return filepath.Join(s.Dir, "sessions") }
func (s *Store) activeDir() string    { return filepath.Join(s.Dir, "active") }
func (s *Store) snapshotsDir() string { return filepath.Join(s.Dir, "snapshots") }

func safeID(id string) error {
	if id == "" || len(id) > 64 {
		return fmt.Errorf("invalid id")
	}
	for _, r := range id {
		if !(r >= 'A' && r <= 'Z') && !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '-' && r != '_' {
			return fmt.Errorf("invalid id %q", id)
		}
	}
	return nil
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

// NewID returns a new 12-character session identifier.
func NewID() string { return fsutil.Token(12) }

// NewID returns a new session identifier (method form for convenience).
func (s *Store) NewID() string { return NewID() }

// SaveSession writes session metadata.
func (s *Store) SaveSession(sess Session) error {
	if err := safeID(sess.ID); err != nil {
		return err
	}
	if sess.CreatedAt == "" {
		sess.CreatedAt = now()
	}
	sess.UpdatedAt = now()
	raw, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(filepath.Join(s.sessionsDir(), sess.ID+".json"), append(raw, '\n'), 0o600)
}

// LoadSession reads session metadata.
func (s *Store) LoadSession(id string) (*Session, error) {
	if err := safeID(id); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(s.sessionsDir(), id+".json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	var sess Session
	if err := json.Unmarshal(raw, &sess); err != nil {
		return nil, err
	}
	return &sess, nil
}

// ListSessions returns sessions sorted by most recently updated.
func (s *Store) ListSessions() ([]Session, error) {
	entries, err := os.ReadDir(s.sessionsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Session
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.sessionsDir(), e.Name()))
		if err != nil {
			continue
		}
		var sess Session
		if json.Unmarshal(raw, &sess) == nil && sess.ID != "" {
			out = append(out, sess)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	return out, nil
}

// SaveContent stores the canonical (LF) text last seen for a session.
func (s *Store) SaveContent(id, text string) error {
	if err := safeID(id); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(filepath.Join(s.sessionsDir(), id+".content"), []byte(text), 0o600)
}

// LoadContent reads a session's saved content.
func (s *Store) LoadContent(id string) (string, error) {
	if err := safeID(id); err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Join(s.sessionsDir(), id+".content"))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// DeleteSession removes metadata, content, snapshots, and any stale registry entry.
func (s *Store) DeleteSession(id string) error {
	if err := safeID(id); err != nil {
		return err
	}
	var first error
	for _, p := range []string{
		filepath.Join(s.sessionsDir(), id+".json"),
		filepath.Join(s.sessionsDir(), id+".content"),
		filepath.Join(s.activeDir(), id+".json"),
		filepath.Join(s.snapshotsDir(), id),
	} {
		if err := os.RemoveAll(p); err != nil && !os.IsNotExist(err) && first == nil {
			first = err
		}
	}
	return first
}

// RegisterActive records a running session.
func (s *Store) RegisterActive(a Active) error {
	if err := safeID(a.ID); err != nil {
		return err
	}
	if a.StartedAt == "" {
		a.StartedAt = now()
	}
	raw, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(filepath.Join(s.activeDir(), a.ID+".json"), append(raw, '\n'), 0o600)
}

// UnregisterActive removes a running session registration.
func (s *Store) UnregisterActive(id string) error {
	if err := safeID(id); err != nil {
		return err
	}
	err := os.Remove(filepath.Join(s.activeDir(), id+".json"))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// ListActive returns registered sessions (stale entries included).
func (s *Store) ListActive() ([]Active, error) {
	entries, err := os.ReadDir(s.activeDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Active
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.activeDir(), e.Name()))
		if err != nil {
			continue
		}
		var a Active
		if json.Unmarshal(raw, &a) == nil && a.ID != "" {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt < out[j].StartedAt })
	return out, nil
}

// SnapshotDir is the directory holding one session's snapshots.
func (s *Store) SnapshotDir(sessionID string) string {
	return filepath.Join(s.snapshotsDir(), sessionID)
}

// SaveSnapshot stores content and metadata, returning the snapshot record.
func (s *Store) SaveSnapshot(snapshotID, sessionID, name, description, text string) (Snapshot, error) {
	snap := Snapshot{
		ID:          snapshotID,
		SessionID:   sessionID,
		Name:        name,
		Description: description,
		CreatedAt:   now(),
		Bytes:       int64(len(text)),
		SHA256:      sha256Hex(text),
	}
	if err := s.RestoreSnapshot(snap, text); err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}

// RestoreSnapshot writes a snapshot record and its content under its original
// identifier, for imports and restores.
func (s *Store) RestoreSnapshot(snap Snapshot, text string) error {
	if err := safeID(snap.ID); err != nil {
		return err
	}
	if err := safeID(snap.SessionID); err != nil {
		return err
	}
	dir := s.SnapshotDir(snap.SessionID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if snap.CreatedAt == "" {
		snap.CreatedAt = now()
	}
	if snap.Bytes == 0 && text != "" {
		snap.Bytes = int64(len(text))
	}
	if snap.SHA256 == "" {
		snap.SHA256 = sha256Hex(text)
	}
	raw, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(filepath.Join(dir, snap.ID+".txt"), []byte(text), 0o600); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(filepath.Join(dir, snap.ID+".json"), append(raw, '\n'), 0o600)
}

// ListSnapshots returns snapshots for a session, newest first.
func (s *Store) ListSnapshots(sessionID string) ([]Snapshot, error) {
	if err := safeID(sessionID); err != nil {
		return nil, err
	}
	dir := s.SnapshotDir(sessionID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Snapshot
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var snap Snapshot
		if json.Unmarshal(raw, &snap) == nil && snap.ID != "" {
			out = append(out, snap)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}

// LoadSnapshot reads a snapshot record.
func (s *Store) LoadSnapshot(sessionID, snapshotID string) (*Snapshot, error) {
	if err := safeID(sessionID); err != nil {
		return nil, err
	}
	if err := safeID(snapshotID); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(s.SnapshotDir(sessionID), snapshotID+".json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	var snap Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

// LoadSnapshotContent reads the text of a snapshot.
func (s *Store) LoadSnapshotContent(sessionID, snapshotID string) (string, error) {
	if err := safeID(sessionID); err != nil {
		return "", err
	}
	if err := safeID(snapshotID); err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Join(s.SnapshotDir(sessionID), snapshotID+".txt"))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// FindSnapshot locates a snapshot by ID across sessions (IDs are unique).
func (s *Store) FindSnapshot(snapshotID string) (*Snapshot, string, error) {
	if err := safeID(snapshotID); err != nil {
		return nil, "", err
	}
	dirs, err := os.ReadDir(s.snapshotsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", os.ErrNotExist
		}
		return nil, "", err
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		if snap, err := s.LoadSnapshot(d.Name(), snapshotID); err == nil {
			return snap, d.Name(), nil
		}
	}
	return nil, "", os.ErrNotExist
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
