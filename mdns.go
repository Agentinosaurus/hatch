package hatch

import (
	"crypto/rand"
	"encoding/binary"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/miekg/dns"
)

// Legacy unicast replies (RFC 6762 §6.7) avoid taking over the host's
// shared mDNS port. The only follow-ups are SRV and A for the same peer.
type dnsRequest struct {
	name     string
	typ      uint16
	peer     netip.Addr
	instance string
	port     uint16
	kind     Kind
	metadata dnsMetadata
}

// Only normalized claims follow the PTR -> SRV -> A chain. No raw TXT,
// paths, passwords or service-defined connection parameters are retained.
type dnsMetadata struct {
	product  product
	uuid     string
	conflict bool
}

func dnsClaims(txt []string) dnsMetadata {
	var f facts
	var brand, model string
	seen := map[string]string{}
	for i, entry := range txt {
		if i >= 24 {
			break
		}
		k, v, ok := strings.Cut(entry, "=")
		k = strings.ToLower(k)
		if !ok || len(v) > 96 {
			continue
		}
		switch k {
		case "manufacturer", "vendor", "brand", "model", "product", "server", "uuid":
			if previous, ok := seen[k]; ok && !strings.EqualFold(previous, v) {
				f.conflict = true
				continue
			}
			seen[k] = v
		}
		switch k {
		case "manufacturer", "vendor", "brand":
			if b := products.brands[label(v)]; b != "" {
				brand = b
				f.include(product{brand: b})
			}
		case "model":
			model = v
		case "product", "server":
			if p := products.models[label(v)]; p.role == MediaServer || k == "product" {
				f.include(p)
			}
		case "uuid":
			f.identify(v)
		}
	}
	f.include(recognize(brand, model, ""))
	return dnsMetadata{f.product, f.uuid, f.conflict}
}

type browser struct {
	pending   map[uint16]dnsRequest
	truncated bool
}

func (b *browser) ask(r dnsRequest) []byte {
	for _, old := range b.pending {
		if old == r {
			return nil
		}
	}
	if len(b.pending) >= 18 {
		b.truncated = true
		return nil
	}
	var id uint16
	for id == 0 || b.pending[id].typ != 0 {
		var key [2]byte
		rand.Read(key[:])
		id = binary.BigEndian.Uint16(key[:])
	}
	// Keep DNS presentation escapes in the pending request so a literal
	// period stays in the same label on subsequent SRV and A questions.
	m := dns.Msg{MsgHdr: dns.MsgHdr{Id: id}, Question: []dns.Question{{Name: r.name, Qtype: r.typ, Qclass: dns.ClassINET}}}
	raw, err := m.Pack()
	if err != nil {
		return nil
	}
	b.pending[id] = r
	return raw
}

func mdnsQuery() query {
	return serviceQuery(false)
}

func serviceQuery(iot bool) query {
	b := browser{pending: make(map[uint16]dnsRequest)}
	var packets [][]byte
	kinds := []Kind{RTSP, RTSPS}
	if iot {
		kinds = append(kinds, ShellyRPC, HomeAssistant)
	}
	for _, kind := range kinds {
		packets = append(packets, b.ask(dnsRequest{name: "_" + string(kind) + "._tcp.local.", typ: dns.TypePTR, kind: kind}))
	}
	return query{destination: netip.MustParseAddrPort("224.0.0.251:5353"), packets: packets, parse: b.parse, truncated: &b.truncated}
}

type dnsService struct {
	target string
	port   uint16
}
type dnsRecords struct {
	names    []string
	services map[string][]dnsService
	hosts    map[string]bool
	metadata map[string]dnsMetadata
}

// Validate the full question before treating the TC bit or an exhausted
// record budget as a partial round. Unrelated traffic cannot affect the result.
func (b *browser) answer(from netip.AddrPort, data []byte) (dnsRequest, dnsRecords, bool) {
	var rr dnsRecords
	if from.Port() != 5353 || len(data) < 12 || len(data) > maxPacket {
		return dnsRequest{}, rr, false
	}
	u16 := func(off int) uint16 { return binary.BigEndian.Uint16(data[off:]) }
	r, ok := b.pending[u16(0)]
	flags := u16(2)
	// QR=response, opcode=QUERY, RCODE=success and one question.
	if !ok || (r.peer.IsValid() && r.peer != from.Addr()) || flags&0xf80f != 0x8000 || u16(4) != 1 {
		return r, rr, false
	}
	name, off, err := dns.UnpackDomainName(data, 12)
	if err != nil || off+4 > len(data) || !strings.EqualFold(name, r.name) || u16(off) != r.typ || u16(off+2) != dns.ClassINET {
		return r, rr, false
	}
	off += 4
	count := int(u16(6)) + int(u16(8)) + int(u16(10))
	if flags&0x0200 != 0 || count > 96 {
		b.truncated = true
		return r, rr, false
	}
	rr.services = make(map[string][]dnsService)
	rr.hosts = make(map[string]bool)
	rr.metadata = make(map[string]dnsMetadata)
	for range count {
		record, next, err := dns.UnpackRR(data, off)
		if err != nil || record == nil || next <= off || next > len(data) {
			return r, rr, false
		}
		off = next
		h := record.Header()
		if h.Class&0x7fff != dns.ClassINET || h.Ttl == 0 {
			continue
		}
		key := dns.CanonicalName(h.Name)
		switch v := record.(type) {
		case *dns.PTR:
			if r.typ != dns.TypePTR || key != r.name {
				continue
			}
			// A DNS-SD instance is exactly one label, not a dot-delimited path.
			i, end := dns.NextLabel(v.Ptr, 0)
			if !end && strings.EqualFold(v.Ptr[i:], r.name) && !slices.Contains(rr.names, v.Ptr) {
				rr.names = append(rr.names, v.Ptr)
			}
		case *dns.TXT:
			if h.Rdlength > 768 || !dns.IsSubDomain("_"+string(r.kind)+"._tcp.local.", key) {
				continue
			}
			m := dnsClaims(v.Txt)
			if prev, seen := rr.metadata[key]; seen && prev != m {
				m = dnsMetadata{conflict: true}
			}
			rr.metadata[key] = m
		case *dns.SRV:
			target := dns.CanonicalName(v.Target)
			service := dnsService{target, v.Port}
			if v.Port != 0 && target != "local." && dns.IsSubDomain("local.", target) && !slices.Contains(rr.services[key], service) {
				rr.services[key] = append(rr.services[key], service)
			}
		case *dns.A:
			if ip, ok := netip.AddrFromSlice(v.A); ok {
				rr.hosts[key] = rr.hosts[key] || ip.Unmap() == from.Addr()
			}
		}
	}
	return r, rr, off == len(data)
}

// Convert the escaped DNS presentation form to the actual UTF-8 bytes only
// for display and catalogue lookup. Never reconstruct queries from this label.
func instanceLabel(instance string) string {
	var wire [255]byte
	n, err := dns.PackDomainName(instance, wire[:], 0, nil, false)
	if err != nil || n < 2 || int(wire[0])+1 >= n {
		return ""
	}
	return string(wire[1 : 1+int(wire[0])])
}

func (b *browser) parse(from netip.AddrPort, data []byte) ([]sighting, [][]byte) {
	r, rr, ok := b.answer(from, data)
	if !ok {
		return nil, nil
	}
	peer := from.Addr()
	var found []sighting
	var follow [][]byte
	ask := func(next dnsRequest) {
		if packet := b.ask(next); packet != nil {
			follow = append(follow, packet)
		}
	}
	if r.typ != dns.TypePTR {
		rr.names = []string{r.instance}
	}
	for _, instance := range rr.names {
		key := dns.CanonicalName(instance)
		label := instanceLabel(instance)
		f := facts{uuid: r.metadata.uuid, product: r.metadata.product, conflict: r.metadata.conflict}
		if m, ok := rr.metadata[key]; ok {
			f.include(m.product)
			f.conflict = f.conflict || m.conflict
			if m.uuid != "" {
				if f.uuid != "" && f.uuid != m.uuid {
					f.conflict = true
				}
				f.uuid = m.uuid
			}
		}
		meta := dnsMetadata{f.product, f.uuid, f.conflict}
		services := rr.services[key]
		if r.typ == dns.TypeA {
			expected := dnsService{r.name, r.port}
			if len(services) > 1 || len(services) == 1 && services[0] != expected {
				f.conflict = true
			}
			services = []dnsService{expected}
		} else if len(services) == 0 {
			if r.typ == dns.TypePTR {
				ask(dnsRequest{name: instance, typ: dns.TypeSRV, peer: peer, instance: instance, kind: r.kind, metadata: meta})
			}
			continue
		}
		// Never pick the last SRV record by wire order. Preserve only
		// locally corroborated endpoints and withhold automatic choices.
		f.conflict = f.conflict || len(services) > 1
		if f.model == "" {
			f.include(recognize(f.brand, "", label))
		}
		if deviceUUID(label) != "" {
			label = ""
		}
		scheme := string(r.kind)
		if r.kind == ShellyRPC {
			scheme = "http"
		} else if r.kind == HomeAssistant {
			// HTTPS is required for our bearer-token adapter. DNS-SD does
			// not prove support for TLS. Treat this URL as a hint only.
			scheme = "https"
		}
		for _, srv := range services {
			if valid, announced := rr.hosts[srv.target]; !valid {
				if !announced && !f.conflict && r.typ != dns.TypeA {
					ask(dnsRequest{name: srv.target, typ: dns.TypeA, peer: peer, instance: instance, kind: r.kind, port: srv.port, metadata: meta})
				}
				continue
			}
			endpoint := scheme + "://" + peer.String() + ":" + strconv.Itoa(int(srv.port))
			found = append(found, sighting{addr: peer, name: cleanName(label), service: Service{MDNS, r.kind, endpoint}, facts: f})
		}
	}
	return found, follow
}
