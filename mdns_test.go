package hatch

import (
	"bytes"
	"encoding/binary"
	"net/netip"
	"reflect"
	"testing"

	"github.com/miekg/dns"
)

func TestDNSInstanceLabels(t *testing.T) {
	addr := netip.AddrPortFrom(peer, 5353)
	for _, name := range []string{"Garden", "Cam 01", "Cam.01", "A...B.", "Żół", `A\B.cd`} {
		t.Run(name, func(t *testing.T) {
			// Substitute only label bytes, retaining the original length
			// octet and every compression pointer in the wire fixture.
			if len(name) != len("Garden") {
				t.Fatal("fixture byte length")
			}
			q := mdnsQuery()
			answer := func(full bool) []byte {
				return bytes.ReplaceAll(dnsResponse(q.packets[0], peer, full), []byte("Garden"), []byte(name))
			}
			found, _ := q.parse(addr, answer(true))
			if len(found) != 1 || found[0].name != name {
				t.Fatal(found)
			}
			hits, follow := q.parse(addr, answer(false))
			if len(hits) != 0 || len(follow) != 1 {
				t.Fatal("missing SRV follow-up")
			}
			var msg dns.Msg
			if msg.Unpack(follow[0]) != nil || len(msg.Question) != 1 {
				t.Fatal("bad SRV question")
			}
			question := msg.Question[0]
			if question.Qtype != dns.TypeSRV || instanceLabel(question.Name) != name || dns.CountLabel(question.Name) != 4 {
				t.Fatal("label boundaries changed")
			}
			rr := &dns.SRV{Hdr: dns.RR_Header{Name: question.Name, Rrtype: dns.TypeSRV, Class: dns.ClassINET, Ttl: 60}, Port: 8554, Target: "garden.local."}
			msg.Response = true
			msg.Answer = []dns.RR{rr}
			raw, err := msg.Pack()
			if err != nil {
				t.Fatal(err)
			}
			_, follow = q.parse(addr, raw)
			if len(follow) != 1 {
				t.Fatal("missing A question")
			}
			got, _ := q.parse(addr, dnsResponse(follow[0], peer, false))
			if !reflect.DeepEqual(got, found) {
				t.Fatal("split and complete answers differ")
			}
		})
	}
}

func TestDNSConflictingSRV(t *testing.T) {
	addr := netip.AddrPortFrom(peer, 5353)
	q := mdnsQuery()
	var msg dns.Msg
	if err := msg.Unpack(withTXT(dnsResponse(q.packets[0], peer, true), "Garden._rtsp._tcp.local.", "manufacturer=Tapo", "model=C200", "uuid="+sampleUUID)); err != nil {
		t.Fatal(err)
	}
	srv := *msg.Extra[0].(*dns.SRV)
	msg.Extra = append(msg.Extra, &srv)
	parse := func() Device {
		t.Helper()
		wire, err := msg.Pack()
		if err != nil {
			t.Fatal(err)
		}
		hits, _ := q.parse(addr, wire)
		got := devices(hits...)
		if len(got) != 1 {
			t.Fatalf("devices: %d", len(got))
		}
		return got[0]
	}
	if d := parse(); !d.Profile.CanPrefill() || len(d.Services) != 1 {
		t.Fatal("identical records conflicted")
	}
	srv.Port = 554
	first := parse()
	msg.Extra[0], msg.Extra[3] = msg.Extra[3], msg.Extra[0]
	second := parse()
	if !reflect.DeepEqual(first, second) || len(first.Services) != 2 || !first.Profile.Ambiguous || first.Profile.CanPrefill() || first.Recoverable() {
		t.Fatal("wire order must not select a destination")
	}
}

func TestDNSPartialReport(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  func([]byte)
		partial bool
	}{
		{"truncated", func(b []byte) { b[2] |= 2 }, true},
		{"record limit", func(b []byte) { binary.BigEndian.PutUint16(b[6:], 97) }, true},
		{"unrelated ID", func(b []byte) { b[2] |= 2; b[0], b[1] = 0, 0 }, false},
		{"unrelated question", func(b []byte) { b[2] |= 2; b[13] = 'x' }, false},
		{"non response", func(b []byte) { b[2] = 2 }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := mdnsQuery()
			data := dnsResponse(q.packets[0], peer, true)
			tc.change(data)
			hits, follow := q.parse(netip.AddrPortFrom(peer, 5353), data)
			if len(hits)+len(follow) != 0 || *q.truncated != tc.partial {
				t.Fatal("incorrect partial round")
			}
		})
	}
}

func TestDNSPortConflictAcrossReplies(t *testing.T) {
	q := mdnsQuery()
	answer := func(port uint16) sighting {
		t.Helper()
		wire := withTXT(dnsResponse(q.packets[0], peer, true), "Garden._rtsp._tcp.local.", "manufacturer=Tapo", "model=C200", "uuid="+sampleUUID)
		var reply dns.Msg
		if err := reply.Unpack(wire); err != nil {
			t.Fatal(err)
		}
		reply.Extra[0].(*dns.SRV).Port = port
		wire, err := reply.Pack()
		if err != nil {
			t.Fatal(err)
		}
		hits, _ := q.parse(netip.AddrPortFrom(peer, 5353), wire)
		if len(hits) != 1 {
			t.Fatal("expected one service")
		}
		return hits[0]
	}
	first, second := answer(554), answer(8554)
	for _, d := range []Device{devices(first, second)[0], devices(second, first)[0]} {
		if len(d.Services) != 2 || !d.Profile.Ambiguous || d.Profile.CanPrefill() || d.Recoverable() {
			t.Fatal("separate packets resolved a conflicting transport")
		}
	}
	second.service = Service{MDNS, RTSPS, "rtsps://" + peer.String() + ":8554"}
	if d := devices(first, first, second)[0]; d.Profile.Ambiguous || !d.Profile.CanPrefill() || len(d.Services) != 2 {
		t.Fatal("duplicate records or distinct transports caused ambiguity")
	}
}
