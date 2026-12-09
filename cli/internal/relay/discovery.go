package relay

import (
	"net/url"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/discovery"
)

// startDiscovery advertises the session over mDNS and records it in the local
// index. Both are best effort: a blocked multicast interface or an unwritable
// config directory must never stop the relay.
func (s *Server) startDiscovery() {
	if !s.cfg.Discover || len(s.urls) == 0 {
		return
	}
	name, lang := s.primaryDocMeta()
	host := s.host
	if host == "0.0.0.0" || host == "" {
		if u, err := url.Parse(s.URL()); err == nil {
			host = u.Hostname()
		}
	}
	svc := discovery.Service{
		ShortID:     s.cfg.ShortID,
		Name:        s.cfg.SessionName,
		Host:        host,
		Port:        s.port,
		URL:         s.URL(),
		Mode:        string(s.cfg.Mode),
		File:        name,
		Language:    lang,
		PinRequired: s.cfg.Pin != "",
		Version:     buildinfo.Version,
		TLS:         s.cfg.TLS,
		Source:      discovery.SourceMDNS,
	}
	if adv, err := discovery.Advertise(svc); err == nil {
		s.advertiser = adv
	}
	if s.cfg.DiscoveryDir != "" {
		idx := discovery.NewIndex(s.cfg.DiscoveryDir)
		rec := discovery.Record{
			ShortID:     s.cfg.ShortID,
			SessionID:   s.cfg.SessionID,
			Name:        s.cfg.SessionName,
			URL:         s.URL(),
			Mode:        string(s.cfg.Mode),
			File:        name,
			Language:    lang,
			PinRequired: s.cfg.Pin != "",
			TLS:         s.cfg.TLS,
			ExpiresAt:   s.ExpiresAt().UTC().Format(time.RFC3339),
		}
		if idx.Put(rec) == nil {
			s.index = idx
		}
	}
}

func (s *Server) primaryDocMeta() (name, language string) {
	id := s.PrimaryDoc()
	if id == "" {
		return "", ""
	}
	if d, ok := s.docs[id]; ok {
		return d.name, d.language
	}
	return "", ""
}
