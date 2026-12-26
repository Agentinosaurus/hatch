package hatch

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// All fixtures are local. Only the test adapter maps the loopback transport
// to the synthetic private link used by the source-address checks.
func fixtureLinks([]string) ([]link, error) {
	return []link{{prefix: netip.MustParsePrefix("192.168.42.1/24")}}, nil
}

type loopSocket struct {
	*net.UDPConn
	responder *net.UDPConn
	protocol  Protocol
	received  chan Protocol
}

func loopUDP() (*net.UDPConn, error) {
	return net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
}

func (s *loopSocket) Close() error {
	_ = s.responder.Close()
	return s.UDPConn.Close()
}

func (s *loopSocket) ReadFromUDPAddrPort(b []byte) (int, netip.AddrPort, error) {
	n, _, err := s.UDPConn.ReadFromUDPAddrPort(b)
	port := map[Protocol]uint16{ONVIF: 3702, SSDP: 1900, MDNS: 5353}[s.protocol]
	return n, netip.AddrPortFrom(peer, port), err
}

func (s *loopSocket) WriteToUDPAddrPort(packet []byte, dest netip.AddrPort) (int, error) {
	if !dest.Addr().IsMulticast() {
		return 0, errors.New("non-multicast destination")
	}
	n, err := s.UDPConn.WriteToUDP(packet, s.responder.LocalAddr().(*net.UDPAddr))
	if err != nil {
		return n, err
	}
	buf := make([]byte, 2048)
	size, client, err := s.responder.ReadFromUDP(buf)
	if err != nil {
		return 0, err
	}
	data := buf[:size]
	var answer []byte
	switch s.protocol {
	case ONVIF:
		_, rest, _ := strings.Cut(string(data), "<a:MessageID>")
		id, _, _ := strings.Cut(rest, "</a:MessageID>")
		if !strings.Contains(rest, "NetworkVideoTransmitter") || dest.Port() != 3702 {
			return 0, errors.New("bad probe")
		}
		body := match("Front%20Door", "http://"+peer.String()+"/device https://"+peer.String()+"/device")
		body = strings.Replace(body, "<w:Scopes>", "<a:EndpointReference><a:Address>urn:uuid:"+sampleUUID+"</a:Address></a:EndpointReference><w:Scopes>onvif://www.onvif.org/hardware/RLC-811A onvif://www.onvif.org/type/video_encoder ", 1)
		answer = []byte(envelope(id, body))
	case MDNS:
		if !strings.Contains(string(data), "_rtsp") || dest.Port() != 5353 {
			return 0, errors.New("bad DNS-SD question")
		}
		if strings.Contains(string(data), "_rtsps") {
			return n, nil
		}
		answer = dnsResponse(data, peer, true)
	case SSDP:
		if strings.Contains(string(data), "ST: "+serverURN) && dest.Port() == 1900 {
			return n, nil
		}
		if !strings.Contains(string(data), "ST: "+cameraURN) || dest.Port() != 1900 {
			return 0, errors.New("bad device type")
		}
		answer = []byte(ssdpReply())
	}
	// Simulate a device repeating its advertisement.
	for range 2 {
		if _, err = s.responder.WriteToUDP(answer, client); err != nil {
			return 0, err
		}
	}
	s.received <- s.protocol
	return n, nil
}

func TestRoundOverLoopbackUDP(t *testing.T) {
	received := make(chan Protocol, 3)
	open := func(_ context.Context, l link, p Protocol) (socket, error) {
		c, err := loopUDP()
		if err != nil {
			return nil, err
		}
		r, err := loopUDP()
		if err != nil {
			c.Close()
			return nil, err
		}
		_ = r.SetDeadline(time.Now().Add(time.Second))
		return &loopSocket{c, r, p, received}, nil
	}
	r, err := discover(t.Context(), Options{Timeout: 250 * time.Millisecond}, fixtureLinks, open)
	if err != nil || len(received) != 3 || len(r.Issues) > 0 || r.Truncated || len(r.Devices) != 1 {
		t.Fatal(r, err)
	}
	d := r.Devices[0]
	if d.Profile.Class != Camera || d.Profile.Manufacturer != "Reolink" || d.Profile.Model != "RLC-811A" || d.Profile.Compatibility != Likely || d.ID == "" || d.IdentitySource != ONVIF || !d.Profile.Has(Stream) || !d.Profile.Has(VideoEncoder) {
		t.Fatal("incomplete merged profile")
	}
	if d.Name != "Front Door" || d.Address != peer || !slices.Equal(d.Services, []Service{
		{ONVIF, DeviceService, "https://192.168.42.23/device"},
		{ONVIF, DeviceService, "http://192.168.42.23/device"},
		{MDNS, RTSP, "rtsp://192.168.42.23:8554"},
		{SSDP, CameraDescription, "http://192.168.42.23/desc.xml"},
	}) {
		t.Fatal(d)
	}
}

func TestConcurrentLinksAndPromptCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	links := func(names []string) ([]link, error) {
		if len(names) != 1 || names[0] != "fixture" {
			return nil, errors.New("missing allowlist")
		}
		ls, _ := fixtureLinks(nil)
		return append(ls, ls...), nil
	}
	started := make(chan struct{}, 6)
	done := make(chan error, 1)
	sockets := make(chan *net.UDPConn, 6)
	go func() {
		_, err := discover(ctx, Options{Timeout: 5 * time.Second, Interfaces: []string{"fixture"}}, links,
			func(_ context.Context, l link, p Protocol) (socket, error) {
				c, e := loopUDP()
				if e != nil {
					return nil, e
				}
				sockets <- c
				return &silentSocket{UDPConn: c, started: started}, nil
			})
		done <- err
	}()
	deadline := time.After(1500 * time.Millisecond)
	for range 6 {
		select {
		case <-started:
		case <-deadline:
			t.Fatal("listeners were not concurrent")
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not unblock readers")
	}
	for range 6 {
		if err := (<-sockets).SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
			t.Fatal("socket leak", err)
		}
	}
}

type silentSocket struct {
	*net.UDPConn
	started chan struct{}
	reads   int
}

func (s *silentSocket) WriteToUDPAddrPort(b []byte, _ netip.AddrPort) (int, error) {
	return len(b), nil
}
func (s *silentSocket) ReadFromUDPAddrPort(b []byte) (int, netip.AddrPort, error) {
	if s.started != nil {
		s.started <- struct{}{}
		return s.UDPConn.ReadFromUDPAddrPort(b)
	}
	s.reads++
	if s.reads == 1 {
		return maxPacket + 1, netip.AddrPortFrom(peer, 1900), nil
	}
	return copy(b, ssdpReply()), netip.AddrPortFrom(peer, 1900), nil
}

func TestLimitsAndFailures(t *testing.T) {
	var attempts atomic.Int32
	open := func(_ context.Context, _ link, p Protocol) (socket, error) {
		attempts.Add(1)
		if p != SSDP {
			return nil, errors.New("private OS details")
		}
		c, e := loopUDP()
		return &silentSocket{UDPConn: c}, e
	}
	r, err := discover(t.Context(), Options{Protocols: []Protocol{SSDP, SSDP, ONVIF}}, fixtureLinks, open)
	if err != nil || len(r.Devices) != 1 || !r.Truncated || attempts.Load() != 2 ||
		!slices.Equal(r.Issues, []Issue{{ONVIF, "open"}}) {
		t.Fatal(r, err)
	}
	if _, err = discover(t.Context(), Options{Protocols: []Protocol{MDNS}}, fixtureLinks, open); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	none := func([]string) ([]link, error) { return nil, nil }
	if r, err = discover(t.Context(), Options{}, none, open); err != nil || len(r.Devices) != 0 || len(r.Issues) != 1 {
		t.Fatal(r, err)
	}
	for _, opts := range []Options{{Timeout: -1}, {Timeout: 6 * time.Second}, {Protocols: []Protocol{"invalid"}}, {Interfaces: []string{""}}} {
		if _, err = Discover(t.Context(), opts); !errors.Is(err, ErrOptions) {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = Discover(ctx, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestLinkBudgetDoesNotMultiplyWithDuplicates(t *testing.T) {
	var calls atomic.Int32
	links := func([]string) ([]link, error) {
		fixtures, _ := fixtureLinks(nil)
		return slices.Repeat(fixtures, maxLinks+2), nil
	}
	open := func(context.Context, link, Protocol) (socket, error) {
		calls.Add(1)
		return nil, errors.New("fixture")
	}
	r, err := discover(t.Context(), Options{Protocols: []Protocol{ONVIF, MDNS, SSDP, SSDP}}, links, open)
	if !errors.Is(err, ErrUnavailable) || !r.Truncated || calls.Load() != 3*maxLinks || len(r.Issues) != 3 {
		t.Fatal("unexpected fan-out or reporting")
	}
}

func TestScope(t *testing.T) {
	ls, _ := fixtureLinks(nil)
	l := ls[0]
	l.local = map[netip.Addr]bool{peer.Next(): true}
	if !l.accepts(peer) {
		t.Fatal("valid peer")
	}
	for _, ip := range []string{"127.0.0.1", "169.254.1.1", "192.168.42.0", "192.168.42.1", "192.168.42.255", "192.168.43.2", "192.168.42.24", "::1", "224.0.0.251", "203.0.113.1"} {
		if l.accepts(netip.MustParseAddr(ip)) {
			t.Errorf("accepted %s", ip)
		}
	}
	flags := net.FlagUp | net.FlagMulticast
	if !eligible(net.Interface{Flags: flags}, l.prefix) {
		t.Fatal("private link rejected")
	}
	for _, f := range []net.Flags{0, net.FlagUp, flags | net.FlagPointToPoint, flags | net.FlagLoopback} {
		if eligible(net.Interface{Flags: f}, l.prefix) {
			t.Errorf("invalid flags %v", f)
		}
	}
	for _, raw := range []string{"192.168.42.1/32", "2001:db8::1/64", "203.0.113.1/24", "169.254.1.1/16"} {
		if eligible(net.Interface{Flags: flags}, netip.MustParsePrefix(raw)) {
			t.Fatal(raw)
		}
	}
}

// Configure sockets exactly as in a real round but never write to them.
func TestLoopbackSocketOptions(t *testing.T) {
	list, err := net.Interfaces()
	if err != nil {
		t.Fatal("cannot read interfaces")
	}
	for _, iface := range list {
		if iface.Flags&net.FlagLoopback == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			p, err := netip.ParsePrefix(addr.String())
			if err != nil || !p.Addr().Is4() || !p.Addr().IsLoopback() {
				continue
			}
			for _, proto := range []Protocol{ONVIF, MDNS, SSDP} {
				c, err := openSocket(t.Context(), link{iface: iface, prefix: p}, proto)
				if err != nil {
					t.Fatalf("%s socket setup failed (%T)", proto, err)
				}
				if err := c.Close(); err != nil {
					t.Fatal("cannot close socket")
				}
			}
			return
		}
	}
	t.Skip("IPv4 loopback unavailable")
}

func TestInterfaceAllowlistAndEnumerationFailure(t *testing.T) {
	// A NUL cannot occur in an OS interface name. No traffic is possible.
	r, err := Discover(t.Context(), Options{Interfaces: []string{"fixture\x00"}})
	if err != nil || len(r.Devices) != 0 || !slices.Equal(r.Issues, []Issue{{Code: "no-interface"}}) {
		t.Fatal("unexpected empty-interface handling")
	}
	fail := func([]string) ([]link, error) { return nil, errors.New("system details") }
	if _, err := discover(t.Context(), Options{}, fail, nil); err != ErrInterfaces {
		t.Fatal("raw enumeration error leaked")
	}
}

func TestCollectDeterministicallyBoundsOutput(t *testing.T) {
	var all []sighting
	for i := maxDevices + 1; i > 0; i-- {
		addr := netip.AddrFrom4([4]byte{10, 0, 0, byte(i)})
		for n := maxServices; n >= 0; n-- {
			service := Service{ONVIF, DeviceService, fmt.Sprintf("http://%s/%d", addr, n)}
			s := sighting{addr: addr, name: "Camera", service: service}
			all = append(all, s, s)
		}
	}
	var report Report
	collect(all, &report, nil)
	if !report.Truncated || len(report.Devices) != maxDevices {
		t.Fatal("missing device bound")
	}
	for i, d := range report.Devices {
		if d.Address.As4()[3] != byte(i+1) || len(d.Services) != maxServices ||
			!strings.HasSuffix(d.Services[0].URL, "/0") || !strings.HasSuffix(d.Services[maxServices-1].URL, "/7") {
			t.Fatal("unstable service ordering or limit")
		}
	}
}
