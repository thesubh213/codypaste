package discovery

import (
	"context"
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/shortid"
)

// mdnsGroup is the IPv4 multicast group and port reserved for mDNS.
var mdnsGroup = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}

const (
	// advertiseTTL is the DNS TTL hosts publish. Browsers cache it briefly, so
	// the advertiser refreshes well before it expires.
	advertiseTTL = 120
	refreshEvery = 90 * time.Second
)

// Advertiser publishes one session over mDNS until Close.
type Advertiser struct {
	svc      Service
	instance string
	target   string
	addrs    []net.IP
	conns    []*net.UDPConn

	closed atomic.Bool
	stop   chan struct{}
	wg     sync.WaitGroup

	mu        sync.Mutex
	lastReply map[string]time.Time
}

// Advertise starts publishing svc. A failure to open a multicast socket is
// returned to the caller, which should treat it as best effort.
func Advertise(svc Service) (*Advertiser, error) {
	code := shortid.Normalize(svc.ShortID)
	if !shortid.Valid(code) {
		return nil, fmt.Errorf("discovery: invalid short id %q", svc.ShortID)
	}
	if svc.Port <= 0 {
		return nil, fmt.Errorf("discovery: port is required")
	}
	svc.ShortID = code
	addrs := advertisedAddrs(svc.Host)
	conns, err := openMulticast()
	if err != nil {
		return nil, err
	}
	a := &Advertiser{
		svc:       svc,
		instance:  strings.ToLower(code) + "." + ServiceType,
		target:    hostLabel() + ".local.",
		addrs:     addrs,
		conns:     conns,
		stop:      make(chan struct{}),
		lastReply: map[string]time.Time{},
	}
	a.announce(advertiseTTL)
	for _, c := range conns {
		a.wg.Add(1)
		go func(c *net.UDPConn) {
			defer a.wg.Done()
			a.readLoop(c)
		}(c)
	}
	a.wg.Add(1)
	go a.refresh()
	return a, nil
}

// Close withdraws the advertisement and releases sockets.
func (a *Advertiser) Close() error {
	if a.closed.Swap(true) {
		return nil
	}
	close(a.stop)
	// RFC 6762 goodbye: a TTL of 0 with the previous records.
	a.announce(0)
	a.announce(0)
	for _, c := range a.conns {
		_ = c.Close()
	}
	a.wg.Wait()
	return nil
}

// Service returns the advertised service.
func (a *Advertiser) Service() Service { return a.svc }

func (a *Advertiser) announce(ttl uint32) {
	txt := []string{
		"code=" + a.svc.ShortID,
		"name=" + a.svc.Name,
		"mode=" + a.svc.Mode,
		"file=" + a.svc.File,
		"lang=" + a.svc.Language,
		"ver=" + a.svc.Version,
		"url=" + a.svc.URL,
		"tls=" + boolField(a.svc.TLS),
		"pin=" + boolField(a.svc.PinRequired),
	}
	packet := buildAnnouncement(a.instance, ServiceType, a.target, uint16(a.svc.Port), ttl, txt, a.addrs)
	for _, c := range a.conns {
		_, _ = c.WriteToUDP(packet, mdnsGroup)
	}
}

func boolField(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func (a *Advertiser) refresh() {
	defer a.wg.Done()
	ticker := time.NewTicker(refreshEvery)
	defer ticker.Stop()
	for {
		select {
		case <-a.stop:
			return
		case <-ticker.C:
			if !a.closed.Load() {
				a.announce(advertiseTTL)
			}
		}
	}
}

func (a *Advertiser) readLoop(c *net.UDPConn) {
	buf := make([]byte, 9000)
	for {
		n, src, err := c.ReadFromUDP(buf)
		if err != nil {
			return
		}
		pkt, err := parsePacket(buf[:n])
		if err != nil || pkt.Flags&dnsFlagResponse != 0 {
			continue
		}
		if !a.wanted(pkt.Questions) {
			continue
		}
		key := ""
		if len(pkt.Questions) > 0 {
			key = strings.ToLower(pkt.Questions[0].Name) + "|" + strconv.Itoa(int(pkt.Questions[0].Type))
		}
		if !a.replyAllowed(key) {
			continue
		}
		// Reply to the group: peers browsing with a shared-mode socket need it.
		a.announce(advertiseTTL)
		_ = src
	}
}

func (a *Advertiser) wanted(questions []dnsQuestion) bool {
	if len(questions) == 0 {
		return false
	}
	service := strings.ToLower(strings.TrimSuffix(ServiceType, "."))
	instance := strings.ToLower(strings.TrimSuffix(a.instance, "."))
	target := strings.ToLower(strings.TrimSuffix(a.target, "."))
	for _, q := range questions {
		name := strings.ToLower(strings.TrimSuffix(q.Name, "."))
		switch {
		case name == service && (q.Type == dnsTypePTR || q.Type == dnsTypeANY):
			return true
		case name == instance && (q.Type == dnsTypeSRV || q.Type == dnsTypeTXT || q.Type == dnsTypeANY):
			return true
		case name == target && (q.Type == dnsTypeA || q.Type == dnsTypeANY):
			return true
		}
	}
	return false
}

func (a *Advertiser) replyAllowed(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if t, ok := a.lastReply[key]; ok && time.Since(t) < 750*time.Millisecond {
		return false
	}
	a.lastReply[key] = time.Now()
	return true
}

// Browse collects advertisements for timeout. It returns an error only when no
// multicast socket could be opened at all.
func Browse(ctx context.Context, timeout time.Duration) ([]Service, error) {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	conns, err := openMulticast()
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()

	packets := make(chan []byte, 128)
	for _, c := range conns {
		go func(c *net.UDPConn) {
			buf := make([]byte, 9000)
			for {
				n, _, err := c.ReadFromUDP(buf)
				if err != nil {
					return
				}
				msg := make([]byte, n)
				copy(msg, buf[:n])
				select {
				case packets <- msg:
				default:
				}
			}
		}(c)
	}

	query := buildQuery(ServiceType, dnsTypePTR)
	send := func() {
		for _, c := range conns {
			_, _ = c.WriteToUDP(query, mdnsGroup)
		}
	}
	send()
	ticker := time.NewTicker(700 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	type partial struct {
		srv *dnsRecord
		txt []string
	}
	instances := map[string]*partial{}
	addrs := map[string]net.IP{}

collect:
	for {
		select {
		case <-ctx.Done():
			break collect
		case <-deadline.C:
			break collect
		case <-ticker.C:
			send()
		case msg := <-packets:
			pkt, perr := parsePacket(msg)
			if perr != nil || pkt.Flags&dnsFlagResponse == 0 {
				continue
			}
			for i := range pkt.Records {
				rec := pkt.Records[i]
				if rec.TTL == 0 {
					continue
				}
				name := strings.ToLower(strings.TrimSuffix(rec.Name, "."))
				switch rec.Type {
				case dnsTypePTR:
					target := strings.ToLower(strings.TrimSuffix(rec.Target, "."))
					if strings.HasSuffix(target, "."+strings.TrimSuffix(ServiceType, ".")) {
						if instances[target] == nil {
							instances[target] = &partial{}
						}
					}
				case dnsTypeSRV:
					p := instances[name]
					if p == nil {
						p = &partial{}
						instances[name] = p
					}
					recCopy := rec
					p.srv = &recCopy
				case dnsTypeTXT:
					p := instances[name]
					if p == nil {
						p = &partial{}
						instances[name] = p
					}
					p.txt = append(p.txt, rec.TXT...)
				case dnsTypeA:
					if rec.IP != nil {
						addrs[name] = rec.IP
					}
				}
			}
		}
	}

	byCode := map[string]Service{}
	for instance, p := range instances {
		if p.srv == nil {
			continue
		}
		svc := serviceFromRecords(instance, p.srv, p.txt, addrs)
		if !shortid.Valid(svc.ShortID) {
			continue
		}
		svc.ShortID = shortid.Normalize(svc.ShortID)
		svc.SeenAt = time.Now()
		if svc.URL == "" && svc.Host == "" {
			continue
		}
		if prev, ok := byCode[svc.ShortID]; !ok || svc.URL != "" || prev.URL == "" {
			byCode[svc.ShortID] = svc
		}
	}
	out := make([]Service, 0, len(byCode))
	for _, svc := range byCode {
		out = append(out, svc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ShortID < out[j].ShortID })
	return out, nil
}

// Resolve browses for one short code.
func Resolve(ctx context.Context, code string, timeout time.Duration) (Service, bool) {
	code = shortid.Normalize(code)
	services, err := Browse(ctx, timeout)
	if err != nil {
		return Service{}, false
	}
	for _, svc := range services {
		if svc.ShortID == code {
			return svc, true
		}
	}
	return Service{}, false
}

func openMulticast() ([]*net.UDPConn, error) {
	ifaces, _ := net.Interfaces()
	var conns []*net.UDPConn
	for i := range ifaces {
		iface := ifaces[i]
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagMulticast == 0 {
			continue
		}
		if iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		c, err := net.ListenMulticastUDP("udp4", &iface, mdnsGroup)
		if err != nil {
			continue
		}
		_ = c.SetReadBuffer(1 << 16)
		conns = append(conns, c)
	}
	if len(conns) == 0 {
		c, err := net.ListenMulticastUDP("udp4", nil, mdnsGroup)
		if err != nil {
			return nil, fmt.Errorf("mdns: cannot join the multicast group: %w", err)
		}
		_ = c.SetReadBuffer(1 << 16)
		conns = append(conns, c)
	}
	return conns, nil
}

// advertisedAddrs picks the A records: the explicit host if set, otherwise all
// private IPv4 addresses on up interfaces.
func advertisedAddrs(host string) []net.IP {
	if ip := net.ParseIP(strings.TrimSpace(host)); ip != nil && ip.To4() != nil {
		return []net.IP{ip.To4()}
	}
	var out []net.IP
	seen := map[string]bool{}
	for _, ip := range LocalIPv4s() {
		if seen[ip.String()] {
			continue
		}
		seen[ip.String()] = true
		out = append(out, ip)
	}
	return out
}

// LocalIPv4s returns private IPv4 addresses on active interfaces.
func LocalIPv4s() []net.IP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []net.IP
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP.To4()
			if ip == nil || !ip.IsPrivate() {
				continue
			}
			out = append(out, ip)
		}
	}
	return out
}

func hostLabel() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		return "codypaste"
	}
	if i := strings.IndexByte(host, '.'); i > 0 {
		host = host[:i]
	}
	var b strings.Builder
	for _, r := range strings.ToLower(host) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	label := strings.Trim(b.String(), "-")
	if label == "" || len(label) > 63 {
		return "codypaste"
	}
	return label
}

// Merge combines local-index records and mDNS results, preferring the live
// network entry when both describe the same code.
func Merge(local []Record, network []Service) []Service {
	byCode := map[string]Service{}
	for _, rec := range local {
		byCode[rec.ShortID] = rec.AsService()
	}
	for _, svc := range network {
		if prev, ok := byCode[svc.ShortID]; ok {
			if svc.Name == "" {
				svc.Name = prev.Name
			}
			if svc.File == "" {
				svc.File = prev.File
			}
			if svc.Mode == "" {
				svc.Mode = prev.Mode
			}
			svc.PinRequired = svc.PinRequired || prev.PinRequired
		}
		byCode[svc.ShortID] = svc
	}
	out := make([]Service, 0, len(byCode))
	for _, svc := range byCode {
		out = append(out, svc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ShortID < out[j].ShortID })
	return out
}
