package hatch

import (
	"crypto/rand"
	"encoding/binary"
	"net/netip"
	"strconv"
	"strings"

	"golang.org/x/net/dns/dnsmessage"
)

// Legacy unicast replies (RFC 6762 §6.7) avoid taking over the host's
// shared mDNS port. The only follow-ups are SRV and A for the same peer.
type dnsRequest struct {
	name     string
	typ      dnsmessage.Type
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
	name, err := dnsmessage.NewName(r.name)
	if err != nil {
		return nil
	}
	question := dnsmessage.Question{Name: name, Type: r.typ, Class: dnsmessage.ClassINET}
	m := dnsmessage.Message{Header: dnsmessage.Header{ID: id}, Questions: []dnsmessage.Question{question}}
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
		packets = append(packets, b.ask(dnsRequest{name: "_" + string(kind) + "._tcp.local.", typ: dnsmessage.TypePTR, kind: kind}))
	}
	return query{destination: netip.MustParseAddrPort("224.0.0.251:5353"), packets: packets, parse: b.parse, truncated: &b.truncated}
}

type dnsService struct {
	target string
	port   uint16
}
type dnsRecords struct {
	names    []string
	services map[string]dnsService
	hosts    map[string]bool
	metadata map[string]dnsMetadata
}

// The declared counts are untrusted. Parse a bounded number of records
// and only use TXT belonging to the matching service instance.
func records(p *dnsmessage.Parser, r dnsRequest, peer netip.Addr) (dnsRecords, bool) {
	var rr dnsRecords
	rr.services = make(map[string]dnsService)
	rr.hosts = make(map[string]bool)
	rr.metadata = make(map[string]dnsMetadata)
	count := 0
	for _, section := range []struct {
		header func() (dnsmessage.ResourceHeader, error)
		skip   func() error
	}{{p.AnswerHeader, p.SkipAnswer}, {p.AuthorityHeader, p.SkipAuthority}, {p.AdditionalHeader, p.SkipAdditional}} {
		for {
			h, err := section.header()
			if err == dnsmessage.ErrSectionDone {
				break
			}
			count++
			if err != nil || count > 96 {
				return rr, false
			}
			name := strings.ToLower(h.Name.String())
			switch {
			case h.Class&0x7fff != dnsmessage.ClassINET || h.TTL == 0:
				if section.skip() != nil {
					return rr, false
				}
			case h.Type == dnsmessage.TypePTR && r.typ == dnsmessage.TypePTR && name == r.name:
				v, e := p.PTRResource()
				if e != nil {
					return rr, false
				}
				instance := v.PTR.String()
				if strings.HasSuffix(strings.ToLower(instance), "."+r.name) && len(instance) > len(r.name)+1 {
					rr.names = append(rr.names, instance)
				}
			case h.Type == dnsmessage.TypeTXT && h.Length <= 768 && strings.HasSuffix(name, "._"+string(r.kind)+"._tcp.local."):
				v, e := p.TXTResource()
				if e != nil {
					return rr, false
				}
				m := dnsClaims(v.TXT)
				if prev, ok := rr.metadata[name]; ok && prev != m {
					m = dnsMetadata{conflict: true}
				}
				rr.metadata[name] = m
			case h.Type == dnsmessage.TypeSRV:
				v, e := p.SRVResource()
				if e != nil {
					return rr, false
				}
				target := strings.ToLower(v.Target.String())
				if v.Port != 0 && strings.HasSuffix(target, ".local.") {
					rr.services[name] = dnsService{target, v.Port}
				}
			case h.Type == dnsmessage.TypeA:
				v, e := p.AResource()
				if e != nil {
					return rr, false
				}
				rr.hosts[name] = rr.hosts[name] || netip.AddrFrom4(v.A) == peer
			default:
				if section.skip() != nil {
					return rr, false
				}
			}
		}
	}
	return rr, true
}

func (b *browser) parse(from netip.AddrPort, data []byte) ([]sighting, [][]byte) {
	if from.Port() != 5353 || len(data) > maxPacket {
		return nil, nil
	}
	var p dnsmessage.Parser
	h, err := p.Start(data)
	if err != nil || !h.Response || h.Truncated || h.OpCode != 0 || h.RCode != dnsmessage.RCodeSuccess {
		return nil, nil
	}
	r, ok := b.pending[h.ID]
	peer := from.Addr()
	if !ok || r.peer.IsValid() && r.peer != peer {
		return nil, nil
	}
	q, err := p.Question()
	if err != nil || q.Type != r.typ || q.Class != dnsmessage.ClassINET || !strings.EqualFold(q.Name.String(), r.name) {
		return nil, nil
	}
	if _, err = p.Question(); err != dnsmessage.ErrSectionDone {
		return nil, nil
	}
	rr, ok := records(&p, r, peer)
	if !ok {
		return nil, nil
	}
	var found []sighting
	var follow [][]byte
	ask := func(next dnsRequest) {
		if packet := b.ask(next); packet != nil {
			follow = append(follow, packet)
		}
	}
	if r.typ != dnsmessage.TypePTR {
		rr.names = []string{r.instance}
	}
	for _, instance := range rr.names {
		key := strings.ToLower(instance)
		label, _, _ := strings.Cut(instance, ".")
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
		srv, known := rr.services[key]
		if r.typ == dnsmessage.TypeA {
			srv = dnsService{r.name, r.port}
		} else if !known {
			if r.typ == dnsmessage.TypePTR {
				ask(dnsRequest{name: key, typ: dnsmessage.TypeSRV, peer: peer, instance: instance, kind: r.kind, metadata: meta})
			}
			continue
		}
		if valid, announced := rr.hosts[srv.target]; !valid {
			if !announced && r.typ != dnsmessage.TypeA {
				ask(dnsRequest{name: srv.target, typ: dnsmessage.TypeA, peer: peer, instance: instance, kind: r.kind, port: srv.port, metadata: meta})
			}
			continue
		}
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
		endpoint := scheme + "://" + peer.String() + ":" + strconv.Itoa(int(srv.port))
		found = append(found, sighting{addr: peer, name: cleanName(label), service: Service{MDNS, r.kind, endpoint}, facts: f})
	}
	return found, follow
}
