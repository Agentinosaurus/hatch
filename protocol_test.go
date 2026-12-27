package hatch

import (
	"fmt"
	"net/netip"
	"strings"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

var peer = netip.MustParseAddr("192.168.42.23")

func envelope(id, body string) string {
	return fmt.Sprintf(`<s:Envelope xmlns:s="%s" xmlns:a="%s" xmlns:w="%s"><s:Header><a:RelatesTo>%s</a:RelatesTo></s:Header><s:Body><w:ProbeMatches>%s</w:ProbeMatches></s:Body></s:Envelope>`, envelopeNS, addressNS, discoveryNS, id, body)
}

func match(name, addrs string) string {
	return "<w:ProbeMatch><w:Scopes>onvif://www.onvif.org/name/" + name + "</w:Scopes><w:XAddrs>" + addrs + "</w:XAddrs></w:ProbeMatch>"
}

func TestProbeCorrelationAndAddresses(t *testing.T) {
	a := "http://" + peer.String() + "/onvif/device_service"
	b := "https://" + peer.String() + ":8043/profile"
	data := envelope("uuid:round", match("Front%20Door", a+" "+b)+match("Side%0A%EF%BB%BF", b))
	hits := parseMatches([]byte(data), "uuid:round", peer)
	if len(hits) != 3 || hits[0].name != "Front Door" || hits[1].service.URL != b || hits[2].name != "Side" {
		t.Fatal(hits)
	}
	for _, bad := range []string{
		strings.Replace(data, "uuid:round", "uuid:other", 1), data + "<", data + data, strings.Replace(data, discoveryNS, "urn:other", 1),
		"<!DOCTYPE foo>" + data, strings.Replace(data, "<w:Scopes>", strings.Repeat("<a:x>", 32)+"<w:Scopes>"+strings.Repeat("</a:x>", 32), 1),
	} {
		if len(parseMatches([]byte(bad), "uuid:round", peer)) > 0 {
			t.Fatal("accepted invalid probe response")
		}
	}
	for _, raw := range []string{
		"http://127.0.0.1/x", "http://192.168.42.24/", "http://example.invalid/x", "file:///tmp/x",
		"http://user:pass@192.168.42.23/", a + "?token=hidden", a + "#", a + "/%00", a + "/%2e%2e/x",
		"http://192.168.42.23:0", "http://192.168.42.23:65536", "http://[192.168.42.23]/",
		"http://192.168.42.23:/", "http://169.254.1.1/", "http://192.168.42.23%2fother/",
		a + strings.Repeat("x", 513),
	} {
		if serviceURL(raw, peer) != "" {
			t.Errorf("accepted %q", raw)
		}
	}
}

func ssdpReply() string {
	return "HTTP/1.1 200 OK\r\nSt: " + cameraURN + "\r\nUSN: uuid:demo::" + cameraURN + "\r\nlocation: http://" + peer.String() + "/desc.xml\r\n\r\n"
}

func TestOnlyCameraDescriptions(t *testing.T) {
	raw := ssdpReply()
	parse := func(s string) []sighting { r, _ := parseSSDP(netip.AddrPortFrom(peer, 1900), []byte(s)); return r }
	if r := parse(raw); len(r) != 1 || r[0].service.Kind != CameraDescription {
		t.Fatal(r)
	}
	for _, v := range []string{
		strings.ReplaceAll(raw, cameraURN, "upnp:rootdevice"), strings.Replace(raw, "200 OK", "302 Found", 1),
		strings.Replace(raw, "location:", "LOCATION: http://example.invalid\r\nlocation:", 1),
		strings.Replace(raw, peer.String(), "example.invalid", 1), raw + "extra", strings.Replace(raw, "uuid:", "", 1),
	} {
		if len(parse(v)) > 0 {
			t.Error("accepted invalid camera description")
		}
	}
}

func dnsResponse(req []byte, ip netip.Addr, complete bool) []byte {
	return dnsServiceResponse(req, ip, complete, "_rtsp._tcp.local.")
}
func dnsServiceResponse(req []byte, ip netip.Addr, complete bool, service string) []byte {
	var m dnsmessage.Message
	if err := m.Unpack(req); err != nil {
		panic(err)
	}
	q := m.Questions[0]
	m.Response = true
	m.Authoritative = true
	header := func(name string, kind dnsmessage.Type) dnsmessage.ResourceHeader {
		return dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName(name), Class: dnsmessage.ClassINET, TTL: 120, Type: kind}
	}
	instance := "Garden." + service
	const target = "garden.local."
	ptr := dnsmessage.Resource{Header: header(service, dnsmessage.TypePTR), Body: &dnsmessage.PTRResource{PTR: dnsmessage.MustNewName(instance)}}
	srv := dnsmessage.Resource{Header: header(instance, dnsmessage.TypeSRV), Body: &dnsmessage.SRVResource{Target: dnsmessage.MustNewName(target), Port: 8554}}
	addr := dnsmessage.Resource{Header: header(target, dnsmessage.TypeA), Body: &dnsmessage.AResource{A: ip.As4()}}
	switch q.Type {
	case dnsmessage.TypePTR:
		m.Answers = []dnsmessage.Resource{ptr}
		if complete {
			m.Additionals = []dnsmessage.Resource{srv, addr, {Header: header(instance, dnsmessage.TypeTXT), Body: &dnsmessage.TXTResource{TXT: []string{"path=http://example.invalid/private"}}}}
		}
	case dnsmessage.TypeSRV:
		m.Answers = []dnsmessage.Resource{srv}
	case dnsmessage.TypeA:
		m.Answers = []dnsmessage.Resource{addr}
	}
	data, err := m.Pack()
	if err != nil {
		panic(err)
	}
	return data
}

func TestDNSAssociation(t *testing.T) {
	q := mdnsQuery()
	addr := netip.AddrPortFrom(peer, 5353)
	reply := dnsResponse(q.packets[0], peer, true)
	check := func(s []sighting) {
		t.Helper()
		if len(s) != 1 || s[0].name != "Garden" || s[0].service.URL != "rtsp://192.168.42.23:8554" {
			t.Fatal(s)
		}
	}
	hits, next := q.parse(addr, reply)
	check(hits)
	if len(next) != 0 {
		t.Fatal("unnecessary query")
	}
	wrongID := append([]byte(nil), reply...)
	wrongID[0], wrongID[1] = 0, 0
	for _, bad := range [][]byte{wrongID, dnsResponse(q.packets[0], peer.Next(), true), reply[:3], q.packets[0], reply[:len(reply)-1]} {
		if badHits, _ := q.parse(addr, bad); len(badHits) > 0 {
			t.Fatal("bad DNS-SD answer")
		}
	}
	if badHits, _ := q.parse(netip.AddrPortFrom(peer, 80), reply); len(badHits) > 0 {
		t.Fatal("wrong port")
	}
	packet := q.packets[0]
	for i := range 3 {
		partial := dnsResponse(packet, peer, false)
		if i > 0 {
			if h, more := q.parse(netip.AddrPortFrom(peer.Next(), 5353), partial); len(h)+len(more) != 0 {
				t.Fatal("mixed peers")
			}
		}
		h, more := q.parse(addr, partial)
		if i == 2 {
			check(h)
			break
		}
		if len(h) > 0 || len(more) != 1 {
			t.Fatal("missing bounded follow-up", i)
		}
		if _, dup := q.parse(addr, partial); len(dup) > 0 {
			t.Fatal("repeated follow-up")
		}
		packet = more[0]
	}
}

func TestFollowUpBudget(t *testing.T) {
	b := browser{pending: make(map[uint16]dnsRequest)}
	for i := range 18 {
		r := dnsRequest{name: fmt.Sprintf("node-%d.local.", i), typ: uint16(dnsmessage.TypeA), peer: peer}
		if b.ask(r) == nil || b.ask(r) != nil || b.truncated {
			t.Fatal("wrong follow-up count")
		}
	}
	if b.ask(dnsRequest{name: "extra.local.", typ: uint16(dnsmessage.TypeA), peer: peer}) != nil || !b.truncated {
		t.Fatal("unbounded DNS-SD follow-ups")
	}
}

func TestUnrelatedNamesStaySeparate(t *testing.T) {
	var report Report
	collect([]sighting{
		{addr: peer, name: "Private service label", service: Service{MDNS, RTSP, "rtsp://192.168.42.23:554"}},
		{addr: peer, service: Service{ONVIF, DeviceService, "https://192.168.42.23/device"}},
	}, &report, nil)
	if len(report.Devices) != 1 || report.Devices[0].Name != "" || len(report.Devices[0].Services) != 2 {
		t.Fatal("a media label was used to identify an unrelated service")
	}
}

func FuzzAdvertisements(f *testing.F) {
	f.Add([]byte(envelope("id", match("Test", "http://192.168.42.23/"))))
	f.Add([]byte(envelope("id", strings.Replace(match("Test", "https://192.168.42.23/"), "</w:Scopes>", " onvif://www.onvif.org/type/ptz onvif://www.onvif.org/hardware/RLC-811A</w:Scopes>", 1))))
	f.Add([]byte(ssdpReply()))
	f.Add([]byte(strings.ReplaceAll(ssdpReply(), cameraURN, serverURN)))
	q := mdnsQuery()
	packet := dnsResponse(q.packets[0], peer, true)
	packet[0], packet[1] = 0, 1
	f.Add(packet)
	f.Add(withTXT(packet, "Garden._rtsp._tcp.local.", "uuid="+sampleUUID, "manufacturer=Tapo", "model=C200"))
	f.Fuzz(func(t *testing.T, data []byte) {
		addr := netip.AddrPortFrom(peer, 5353)
		a := parseMatches(data, "id", peer)
		b, _ := parseSSDP(addr, data)
		d := browser{pending: map[uint16]dnsRequest{1: {name: "_rtsp._tcp.local.", typ: uint16(dnsmessage.TypePTR), kind: RTSP}}}
		c, _ := d.parse(addr, data)
		rows := append(append(a, b...), c...)
		for _, row := range rows {
			if row.addr != peer || len(row.name) > 96 || len(row.service.URL) > 512 {
				t.Fatal("invalid result")
			}
		}
		for _, device := range devices(rows...) {
			p := device.Profile
			if p.Ambiguous && (device.ID != "" || p.Compatibility != Unknown || p.Model != "") {
				t.Fatal("conflict escalated")
			}
			if p.Compatibility == Likely && !p.Has(Setup) {
				t.Fatal("missing setup service")
			}
		}
	})
}

func BenchmarkAdvertisements(b *testing.B) {
	peerAddr := netip.AddrPortFrom(peer, 5353)
	soap := []byte(envelope("id", match("Front%20Door", "http://192.168.42.23/device")))
	ssdp := []byte(ssdpReply())
	q := mdnsQuery()
	dns := dnsResponse(q.packets[0], peer, true)
	for _, tc := range []struct {
		name   string
		packet []byte
		parse  func([]byte) []sighting
	}{
		{"ONVIF", soap, func(data []byte) []sighting { return parseMatches(data, "id", peer) }},
		{"MDNS", dns, func(data []byte) []sighting { rows, _ := q.parse(peerAddr, data); return rows }},
		{"SSDP", ssdp, func(data []byte) []sighting { rows, _ := parseSSDP(netip.AddrPortFrom(peer, 1900), data); return rows }},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(tc.packet)))
			for b.Loop() {
				if len(tc.parse(tc.packet)) != 1 {
					b.Fatal("invalid fixture")
				}
			}
		})
	}
}
