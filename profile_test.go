package hatch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

const sampleUUID = "acaf5467-60d0-491b-94fd-42facb860610"

func TestServerRoleRequiresMatchingStream(t *testing.T) {
	if len(ssdpQuery(false).packets) != 1 || len(ssdpQuery(true).packets) != 2 {
		t.Fatal("unexpected searches")
	}
	raw := strings.ReplaceAll(ssdpReply(), cameraURN, serverURN)
	rows, _ := parseSSDP(netip.AddrPortFrom(peer, 1900), []byte(raw))
	if len(rows) != 1 {
		t.Fatal("expected a role claim")
	}
	server := rows[0]
	if len(devices(server)) != 0 {
		t.Fatal("unrelated home media server listed")
	}
	q := mdnsQuery()
	media, _ := q.parse(netip.AddrPortFrom(peer, 5353), dnsResponse(q.packets[0], peer, true))
	if p := devices(server, media[0])[0].Profile; p.Class != MediaServer || p.Compatibility != Unknown {
		t.Fatal(p)
	}
	if p := devices(server, media[0], probeClaims(peer, sampleUUID, "hardware/RLC-811A"))[0].Profile; p.Class != Camera || p.Ambiguous {
		t.Fatal("server hint masked a camera")
	}
	server.addr = peer.Next()
	if d := devices(server, media[0]); len(d) != 1 || d[0].Profile.Class != Unclassified {
		t.Fatal("merged unrelated device")
	}
}

func probeClaims(ip netip.Addr, id string, claims ...string) sighting {
	var scopes []string
	for _, c := range claims {
		scopes = append(scopes, "onvif://www.onvif.org/"+c)
	}
	raw := fmt.Sprintf(`<w:ProbeMatch><a:EndpointReference><a:Address>urn:uuid:%s</a:Address></a:EndpointReference><w:Scopes>%s</w:Scopes><w:XAddrs>https://%s/device</w:XAddrs></w:ProbeMatch>`, id, strings.Join(scopes, " "), ip)
	return parseMatches([]byte(envelope("trial", raw)), "trial", ip)[0]
}

func devices(rows ...sighting) []Device {
	var report Report
	collect(rows, &report, nil)
	return report.Devices
}

func TestProfileFromONVIF(t *testing.T) {
	s := probeClaims(peer, sampleUUID, "hardware/RLC-811A", "name/Front%20Door", "type/ptz", "type/video_encoder", "type/audio_encoder", "Profile/Streaming", "location/private", "serial/secret")
	d := devices(s, s)[0]
	p := d.Profile
	if d.Name != "Front Door" || p.Manufacturer != "Reolink" || p.Model != "RLC-811A" || p.Class != Camera || p.Compatibility != Likely || p.Reason != "setup-and-video" || len(p.Capabilities) != 6 {
		t.Fatal(d)
	}
	for _, c := range []Capability{Setup, SecureSetup, PanTiltZoom, VideoEncoder, AudioEncoder, StreamingProfile} {
		if !p.Has(c) {
			t.Fatal(c)
		}
	}
	if p.Has(Stream) || p.Has(Recording) {
		t.Fatal("inferred unadvertised feature")
	}
	data, _ := json.Marshal(d)
	for _, x := range []string{"private", "secret", sampleUUID, d.ID, deviceUUID(sampleUUID)} {
		if bytes.Contains(data, []byte(x)) {
			t.Fatal("unexpected identifier in JSON")
		}
	}
}

func TestLocalIdentityAndAmbiguity(t *testing.T) {
	a := probeClaims(peer, sampleUUID, "name/Hall")
	b := probeClaims(peer.Next(), strings.ToUpper(sampleUUID), "name/Other")
	d1, d2 := devices(a)[0], devices(b)[0]
	if d1.ID == "" || d1.ID != d2.ID || d1.IdentitySource != ONVIF {
		t.Fatal("identity depends on IP or label")
	}
	var one, two Report
	collect([]sighting{a}, &one, bytes.Repeat([]byte{1}, 32))
	collect([]sighting{a}, &two, bytes.Repeat([]byte{2}, 32))
	if one.Devices[0].ID == two.Devices[0].ID {
		t.Fatal("lost installation scoping")
	}
	if _, err := Discover(t.Context(), Options{IdentityKey: []byte("short")}); err != ErrOptions {
		t.Fatal("invalid key accepted")
	}
	for _, bad := range []string{"", "door", "192.168.42.23", "00000000-0000-0000-0000-000000000000", "FFFFFFFF-FFFF-FFFF-FFFF-FFFFFFFFFFFF", "00:11:22:33:44:55", "aabbccdd-ffff-****-1234-543213456789"} {
		if devices(probeClaims(peer, bad, "name/Hall"))[0].ID != "" {
			t.Fatal("used a weak identifier")
		}
	}
	c := probeClaims(peer, "5bd36e62-6846-413e-9346-468596761173", "name/Hall")
	for _, rows := range [][]sighting{{a, b}, {a, c}, {a, b, c}, {c, b, a}} {
		for _, d := range devices(rows...) {
			if d.ID != "" || !d.Profile.Ambiguous || d.Profile.Compatibility != Unknown {
				t.Fatal("ambiguous device recognized")
			}
		}
	}
	limited := Report{Truncated: true}
	collect([]sighting{a}, &limited, nil)
	if limited.Devices[0].ID != "" {
		t.Fatal("partial report treated as unique")
	}
}

func TestRecognitionIsConservative(t *testing.T) {
	for _, tc := range []struct {
		claims       []string
		class        Class
		brand, model string
	}{
		{[]string{"name/Porch", "hardware/C230"}, Unclassified, "", ""},
		{[]string{"manufacturer/Tapo", "hardware/C230"}, Camera, "TP-Link Tapo", "C230"},
		{[]string{"name/AXIS", "hardware/M3085-V"}, Camera, "Axis", "M3085-V"},
		{[]string{"name/AXIS"}, Unclassified, "", ""},
		{[]string{"hardware/VIGI%20C230"}, Camera, "TP-Link VIGI", "C230"},
		{[]string{"hardware/RLN8-410"}, Recorder, "Reolink", "RLN8-410"},
		{[]string{"hardware/DS-7608NI-K2"}, Recorder, "Hikvision", "DS-7608NI-K2"},
		{[]string{"type/nvr"}, Recorder, "", ""},
		{[]string{"name/NVR%20family%20room", "type/network_video_storage", "Profile/G"}, Unclassified, "", ""},
		{[]string{"name/Camera", "hardware/unknown/private", "manufacturer/Axis"}, Unclassified, "Axis", ""},
		{[]string{"hardware/RLC-811A-serial-0001", "type/video_encoder"}, Unclassified, "", ""},
		{[]string{"hardware/Tapo_C200", "manufacturer/Hikvision"}, Unclassified, "", ""},
	} {
		p := devices(probeClaims(peer, sampleUUID, tc.claims...))[0].Profile
		if p.Class != tc.class || p.Manufacturer != tc.brand || p.Model != tc.model {
			t.Fatalf("%v: %+v", tc.claims, p)
		}
		if p.Class == Recorder && (p.Compatibility != Possible || p.Reason != "channel-required") {
			t.Fatal("implicit first channel")
		}
	}
}

func withTXT(packet []byte, name string, values ...string) []byte {
	var msg dnsmessage.Message
	if err := msg.Unpack(packet); err != nil {
		panic(err)
	}
	out := msg.Additionals[:0]
	for _, r := range msg.Additionals {
		if r.Header.Type != dnsmessage.TypeTXT {
			out = append(out, r)
		}
	}
	msg.Additionals = append(out, dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName(name), Class: dnsmessage.ClassINET, TTL: 120, Type: dnsmessage.TypeTXT}, Body: &dnsmessage.TXTResource{TXT: values}})
	data, err := msg.Pack()
	if err != nil {
		panic(err)
	}
	return data
}

func TestDNSProfilesAndFollowUps(t *testing.T) {
	const instance = "Garden._rtsp._tcp.local."
	for _, split := range []bool{false, true} {
		q := mdnsQuery()
		packet := q.packets[0]
		var rows []sighting
		for i := range 3 {
			data := dnsResponse(packet, peer, !split)
			if i == 0 {
				data = withTXT(data, instance, "manufacturer=Tapo", "MODEL=C200", "uuid="+sampleUUID, "password=secret", "path=/private", "serial=hidden")
			}
			var next [][]byte
			rows, next = q.parse(netip.AddrPortFrom(peer, 5353), data)
			if len(next) == 0 {
				break
			}
			packet = next[0]
		}
		if len(rows) != 1 {
			t.Fatal("missing responder")
		}
		d := devices(rows...)[0]
		if d.Profile.Class != Camera || d.Profile.Manufacturer != "TP-Link Tapo" || d.Profile.Model != "C200" || d.Profile.Compatibility != Possible || d.IdentitySource != MDNS || d.ID == "" || !d.Profile.Has(Stream) || !d.Profile.CanPrefill() {
			t.Fatal(d)
		}
		data, _ := json.Marshal(d)
		for _, x := range []string{"secret", "private", "hidden", sampleUUID} {
			if bytes.Contains(data, []byte(x)) {
				t.Fatal("untrusted TXT retained")
			}
		}
	}
	for _, tc := range []struct {
		name, value string
		class       Class
	}{
		{instance, "server=MediaMTX", MediaServer}, {instance, "server=go2rtc", MediaServer},
		{"Other._rtsp._tcp.local.", "server=MediaMTX", Unclassified},
		{instance, "model=someone's private label", Unclassified}, {instance, "path=rtsp://example.invalid", Unclassified},
	} {
		q := mdnsQuery()
		data := withTXT(dnsResponse(q.packets[0], peer, true), tc.name, tc.value)
		rows, _ := q.parse(netip.AddrPortFrom(peer, 5353), data)
		d := devices(rows...)[0]
		if d.Profile.Class != tc.class || d.ID != "" || (tc.class == MediaServer && d.Profile.Compatibility != Unknown) {
			t.Fatal("unexpected classification", d)
		}
	}
}

func TestMultipleSourcesPreserveUncertainty(t *testing.T) {
	raw := strings.Replace(ssdpReply(), "uuid:demo", "uuid:"+sampleUUID, 1)
	rows, _ := parseSSDP(netip.AddrPortFrom(peer, 1900), []byte(raw))
	upnp := devices(rows...)[0]
	if upnp.Profile.Class != Camera || upnp.Profile.Compatibility != Unknown || upnp.Profile.Has(Stream) || upnp.IdentitySource != SSDP {
		t.Fatal("description treated as stream")
	}
	onvif := probeClaims(peer, sampleUUID, "name/Camera")
	if devices(onvif)[0].Profile.Compatibility != Possible {
		t.Fatal("assumed media support")
	}
	q := mdnsQuery()
	stream, _ := q.parse(netip.AddrPortFrom(peer, 5353), dnsResponse(q.packets[0], peer, true))
	combined := []sighting{stream[0], rows[0], onvif}
	forward := devices(slices.Clone(combined)...)
	slices.Reverse(combined)
	reverse := devices(combined...)
	if len(forward) != 1 || !reflect.DeepEqual(forward, reverse) || forward[0].ID != upnp.ID || forward[0].Profile.Compatibility != Likely || forward[0].IdentitySource != ONVIF {
		t.Fatal("protocol order affected result")
	}
}
