// Package discovery finds CodyPaste sessions on the local network.
//
// Two sources are merged:
//
//   - mDNS/DNS-SD: hosts advertise _codypaste._tcp.local with a TXT record
//     carrying the short code, mode, file, and join URL. This is the same
//     mechanism printers and Chromecast use, so it needs no server and no
//     internet.
//   - A local index: hosts also write a small record under the config
//     directory, which lets `discover` work on machines where multicast is
//     blocked (guest Wi-Fi, Windows firewall, containers).
//
// Everything is best effort: a failed advertisement never fails a session.
package discovery

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/codypaste/cli/internal/fsutil"
	"github.com/codypaste/cli/internal/shortid"
)

// ServiceType is the DNS-SD service used on the LAN.
const ServiceType = "_codypaste._tcp.local."

// Sources reported in results.
const (
	SourceMDNS  = "network"
	SourceLocal = "local"
)

// Service is one discoverable session.
type Service struct {
	ShortID     string    `json:"shortId"`
	Name        string    `json:"name,omitempty"`
	Host        string    `json:"host,omitempty"`
	Port        int       `json:"port,omitempty"`
	URL         string    `json:"url,omitempty"`
	Mode        string    `json:"mode,omitempty"`
	File        string    `json:"file,omitempty"`
	Language    string    `json:"language,omitempty"`
	PinRequired bool      `json:"pinRequired"`
	Version     string    `json:"version,omitempty"`
	TLS         bool      `json:"tls,omitempty"`
	Source      string    `json:"source,omitempty"`
	Addrs       []string  `json:"addrs,omitempty"`
	Peers       int       `json:"peers"`
	MaxPeers    int       `json:"maxPeers"`
	SeenAt      time.Time `json:"seenAt,omitempty"`
}

// DisplayCode returns the grouped form used in tables.
func (s Service) DisplayCode() string { return shortid.Format(s.ShortID) }

// Record is the local-index form of a Service, durable across processes.
type Record struct {
	ShortID     string `json:"shortId"`
	SessionID   string `json:"sessionId,omitempty"`
	Name        string `json:"name,omitempty"`
	URL         string `json:"url,omitempty"`
	Mode        string `json:"mode,omitempty"`
	File        string `json:"file,omitempty"`
	Language    string `json:"language,omitempty"`
	PinRequired bool   `json:"pinRequired"`
	TLS         bool   `json:"tls,omitempty"`
	ExpiresAt   string `json:"expiresAt,omitempty"`
	UpdatedAt   string `json:"updatedAt,omitempty"`
}

// Index stores the local discovery records under <config>/discovered.
type Index struct {
	Dir string
}

// NewIndex builds an index rooted at a config directory.
func NewIndex(configDir string) *Index {
	return &Index{Dir: filepath.Join(configDir, "discovered")}
}

func (ix *Index) path(code string) string {
	return filepath.Join(ix.Dir, shortid.Normalize(code)+".json")
}

// Put writes or replaces one record.
func (ix *Index) Put(rec Record) error {
	code := shortid.Normalize(rec.ShortID)
	if !shortid.Valid(code) {
		return os.ErrInvalid
	}
	rec.ShortID = code
	rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if rec.ExpiresAt == "" {
		rec.ExpiresAt = time.Now().Add(8 * time.Hour).UTC().Format(time.RFC3339)
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(ix.path(code), append(raw, '\n'), 0o600)
}

// Remove deletes a record (used when the host stops).
func (ix *Index) Remove(code string) error {
	err := os.Remove(ix.path(code))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// List returns live records, pruning expired entries best-effort.
func (ix *Index) List() []Record {
	entries, err := os.ReadDir(ix.Dir)
	if err != nil {
		return nil
	}
	now := time.Now()
	var out []Record
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(ix.Dir, e.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var rec Record
		if json.Unmarshal(raw, &rec) != nil || !shortid.Valid(rec.ShortID) {
			_ = os.Remove(path)
			continue
		}
		if expired(rec, now) {
			_ = os.Remove(path)
			continue
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ShortID < out[j].ShortID })
	return out
}

func expired(rec Record, now time.Time) bool {
	if rec.ExpiresAt != "" {
		if t, err := time.Parse(time.RFC3339, rec.ExpiresAt); err == nil && now.After(t) {
			return true
		}
	}
	if rec.UpdatedAt != "" {
		if t, err := time.Parse(time.RFC3339, rec.UpdatedAt); err == nil && now.Sub(t) > 24*time.Hour {
			return true
		}
	}
	return false
}

// Lookup finds one live record by code.
func (ix *Index) Lookup(code string) (Record, bool) {
	code = shortid.Normalize(code)
	for _, rec := range ix.List() {
		if rec.ShortID == code {
			return rec, true
		}
	}
	return Record{}, false
}

// AsService converts a local record for display.
func (rec Record) AsService() Service {
	return Service{
		ShortID:     rec.ShortID,
		Name:        rec.Name,
		URL:         rec.URL,
		Mode:        rec.Mode,
		File:        rec.File,
		Language:    rec.Language,
		PinRequired: rec.PinRequired,
		TLS:         rec.TLS,
		Source:      SourceLocal,
	}
}
