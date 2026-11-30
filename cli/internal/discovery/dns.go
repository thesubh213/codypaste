package discovery

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// Minimal DNS wire support for RFC 6762/6763 mDNS + DNS-SD. Only the record
// types CodyPaste advertises are implemented; unknown records are skipped.

const (
	dnsTypeA   = 1
	dnsTypePTR = 12
	dnsTypeTXT = 16
	dnsTypeSRV = 33
	dnsTypeANY = 255
	dnsClassIN = 1
)

const (
	dnsFlagResponse = 0x8000
	dnsFlagAuthorit = 0x0400
)

var errMalformedDNS = errors.New("malformed mDNS packet")

type dnsQuestion struct {
	Name  string
	Type  uint16
	Class uint16
}

type dnsRecord struct {
	Name  string
	Type  uint16
	Class uint16
	TTL   uint32
	// Exactly one of these is set, by type.
	Target string // PTR
	Port   uint16 // SRV
	SRV    string // SRV target
	TXT    []string
	IP     net.IP
}

// appendName writes a domain name as length-prefixed labels, uncompressed.
func appendName(buf *bytes.Buffer, name string) {
	name = strings.TrimSuffix(name, ".")
	if name == "" {
		buf.WriteByte(0)
		return
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) > 63 {
			label = label[:63]
		}
		buf.WriteByte(byte(len(label)))
		buf.WriteString(label)
	}
	buf.WriteByte(0)
}

// parseName reads a (possibly compressed) name at off and returns it with a
// trailing dot plus the offset just past the name in the original stream.
func parseName(msg []byte, off int) (string, int, error) {
	var labels []string
	next := -1
	for jumps := 0; jumps < 64; jumps++ {
		if off < 0 || off >= len(msg) {
			return "", 0, errMalformedDNS
		}
		n := int(msg[off])
		switch n & 0xC0 {
		case 0x00:
			off++
			if n == 0 {
				if next < 0 {
					next = off
				}
				if len(labels) == 0 {
					return ".", next, nil
				}
				return strings.Join(labels, ".") + ".", next, nil
			}
			if n > 63 || off+n > len(msg) {
				return "", 0, errMalformedDNS
			}
			labels = append(labels, string(msg[off:off+n]))
			off += n
		case 0xC0:
			if off+1 >= len(msg) {
				return "", 0, errMalformedDNS
			}
			ptr := int(msg[off]&0x3F)<<8 | int(msg[off+1])
			if next < 0 {
				next = off + 2
			}
			if ptr >= len(msg) {
				return "", 0, errMalformedDNS
			}
			off = ptr
		default:
			return "", 0, errMalformedDNS
		}
	}
	return "", 0, errMalformedDNS
}

// buildQuery encodes a PTR/ANY question.
func buildQuery(name string, qtype uint16) []byte {
	var b bytes.Buffer
	var hdr [12]byte
	binary.BigEndian.PutUint16(hdr[4:6], 1) // QDCOUNT
	b.Write(hdr[:])
	appendName(&b, name)
	var tail [4]byte
	binary.BigEndian.PutUint16(tail[0:2], qtype)
	binary.BigEndian.PutUint16(tail[2:4], dnsClassIN)
	b.Write(tail[:])
	return b.Bytes()
}

// writeRecord appends one resource record. RDATA names are written
// uncompressed, which is legal and avoids offset bookkeeping.
func writeRecord(b *bytes.Buffer, name string, rtype uint16, ttl uint32, rdata []byte) {
	appendName(b, name)
	var fixed [10]byte
	binary.BigEndian.PutUint16(fixed[0:2], rtype)
	binary.BigEndian.PutUint16(fixed[2:4], 0x8001) // IN + cache-flush
	binary.BigEndian.PutUint32(fixed[4:8], ttl)
	binary.BigEndian.PutUint16(fixed[8:10], uint16(len(rdata)))
	b.Write(fixed[:])
	b.Write(rdata)
}

func ptrRData(target string) []byte {
	var b bytes.Buffer
	appendName(&b, target)
	return b.Bytes()
}

func srvRData(port uint16, target string) []byte {
	var b bytes.Buffer
	var fixed [6]byte
	binary.BigEndian.PutUint16(fixed[4:6], port)
	b.Write(fixed[:])
	appendName(&b, target)
	return b.Bytes()
}

func txtRData(fields []string) []byte {
	var b bytes.Buffer
	for _, f := range fields {
		if len(f) > 255 {
			f = f[:255]
		}
		b.WriteByte(byte(len(f)))
		b.WriteString(f)
	}
	if b.Len() == 0 {
		b.WriteByte(0)
	}
	return b.Bytes()
}

// buildAnnouncement encodes a full unsolicited response.
func buildAnnouncement(instance, service, target string, port uint16, ttl uint32, txt []string, addrs []net.IP) []byte {
	var records []struct {
		name  string
		rtype uint16
		ttl   uint32
		rdata []byte
	}
	records = append(records, struct {
		name  string
		rtype uint16
		ttl   uint32
		rdata []byte
	}{service, dnsTypePTR, ttl, ptrRData(instance)})
	records = append(records, struct {
		name  string
		rtype uint16
		ttl   uint32
		rdata []byte
	}{instance, dnsTypeSRV, ttl, srvRData(port, target)})
	records = append(records, struct {
		name  string
		rtype uint16
		ttl   uint32
		rdata []byte
	}{instance, dnsTypeTXT, ttl, txtRData(txt)})
	for _, ip := range addrs {
		ip4 := ip.To4()
		if ip4 == nil {
			continue
		}
		records = append(records, struct {
			name  string
			rtype uint16
			ttl   uint32
			rdata []byte
		}{target, dnsTypeA, ttl, append([]byte(nil), ip4...)})
	}
	var b bytes.Buffer
	var hdr [12]byte
	binary.BigEndian.PutUint16(hdr[2:4], dnsFlagResponse|dnsFlagAuthorit)
	binary.BigEndian.PutUint16(hdr[6:8], uint16(len(records))) // ANCOUNT
	b.Write(hdr[:])
	for _, r := range records {
		writeRecord(&b, r.name, r.rtype, r.ttl, r.rdata)
	}
	return b.Bytes()
}

// parsedPacket is the subset of a DNS message the discovery code needs.
type parsedPacket struct {
	Flags     uint16
	Questions []dnsQuestion
	Records   []dnsRecord
}

func parsePacket(msg []byte) (*parsedPacket, error) {
	if len(msg) < 12 {
		return nil, errMalformedDNS
	}
	p := &parsedPacket{Flags: binary.BigEndian.Uint16(msg[2:4])}
	qd := int(binary.BigEndian.Uint16(msg[4:6]))
	an := int(binary.BigEndian.Uint16(msg[6:8]))
	ns := int(binary.BigEndian.Uint16(msg[8:10]))
	ar := int(binary.BigEndian.Uint16(msg[10:12]))
	off := 12
	for i := 0; i < qd; i++ {
		name, next, err := parseName(msg, off)
		if err != nil {
			return nil, err
		}
		if next+4 > len(msg) {
			return nil, errMalformedDNS
		}
		q := dnsQuestion{
			Name:  name,
			Type:  binary.BigEndian.Uint16(msg[next : next+2]),
			Class: binary.BigEndian.Uint16(msg[next+2 : next+4]),
		}
		p.Questions = append(p.Questions, q)
		off = next + 4
	}
	total := an + ns + ar
	if total > 512 {
		return nil, errMalformedDNS
	}
	for i := 0; i < total; i++ {
		name, next, err := parseName(msg, off)
		if err != nil {
			return nil, err
		}
		if next+10 > len(msg) {
			return nil, errMalformedDNS
		}
		rec := dnsRecord{
			Name:  name,
			Type:  binary.BigEndian.Uint16(msg[next : next+2]),
			Class: binary.BigEndian.Uint16(msg[next+2 : next+4]),
			TTL:   binary.BigEndian.Uint32(msg[next+4 : next+8]),
		}
		rdlen := int(binary.BigEndian.Uint16(msg[next+8 : next+10]))
		rdataOff := next + 10
		if rdataOff+rdlen > len(msg) {
			return nil, errMalformedDNS
		}
		switch rec.Type {
		case dnsTypePTR:
			target, _, perr := parseName(msg, rdataOff)
			if perr != nil {
				return nil, perr
			}
			rec.Target = target
		case dnsTypeSRV:
			if rdlen < 6 {
				return nil, errMalformedDNS
			}
			rec.Port = binary.BigEndian.Uint16(msg[rdataOff+4 : rdataOff+6])
			target, _, perr := parseName(msg, rdataOff+6)
			if perr != nil {
				return nil, perr
			}
			rec.SRV = target
		case dnsTypeTXT:
			start := rdataOff
			end := rdataOff + rdlen
			for start < end {
				l := int(msg[start])
				start++
				if start+l > end {
					return nil, errMalformedDNS
				}
				if l > 0 {
					rec.TXT = append(rec.TXT, string(msg[start:start+l]))
				}
				start += l
			}
		case dnsTypeA:
			if rdlen != 4 {
				return nil, errMalformedDNS
			}
			rec.IP = net.IPv4(msg[rdataOff], msg[rdataOff+1], msg[rdataOff+2], msg[rdataOff+3])
		default:
			// Unknown record: skip.
		}
		p.Records = append(p.Records, rec)
		off = rdataOff + rdlen
	}
	return p, nil
}

// txtFields converts DNS-SD key/value strings into a map.
func txtFields(fields []string) map[string]string {
	out := make(map[string]string, len(fields))
	for _, f := range fields {
		if k, v, ok := strings.Cut(f, "="); ok {
			out[strings.ToLower(k)] = v
		}
	}
	return out
}

// serviceFromRecords assembles one Service from an instance's SRV/TXT records.
func serviceFromRecords(instance string, srv *dnsRecord, txt []string, addrs map[string]net.IP) Service {
	fields := txtFields(txt)
	svc := Service{
		ShortID:     shortidFromInstance(instance),
		Name:        fields["name"],
		Port:        int(srv.Port),
		URL:         fields["url"],
		Mode:        fields["mode"],
		File:        fields["file"],
		Language:    fields["lang"],
		PinRequired: fields["pin"] == "1" || strings.EqualFold(fields["pin"], "true"),
		Version:     fields["ver"],
		TLS:         fields["tls"] == "1" || strings.EqualFold(fields["tls"], "true"),
		Source:      SourceMDNS,
	}
	if srv.SRV != "" {
		if ip, ok := addrs[strings.ToLower(strings.TrimSuffix(srv.SRV, "."))]; ok {
			svc.Host = ip.String()
		}
		svc.Addrs = append(svc.Addrs, strings.TrimSuffix(srv.SRV, "."))
	}
	if svc.URL == "" && svc.Host != "" && svc.Port > 0 {
		scheme := "http"
		if svc.TLS {
			scheme = "https"
		}
		svc.URL = fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(svc.Host, strconv.Itoa(svc.Port)))
	}
	return svc
}

// shortidFromInstance extracts the first label of an instance name.
func shortidFromInstance(instance string) string {
	instance = strings.TrimSuffix(instance, ".")
	if i := strings.IndexByte(instance, '.'); i > 0 {
		instance = instance[:i]
	}
	return instance
}
