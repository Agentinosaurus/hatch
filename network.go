package hatch

import (
	"cmp"
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"time"

	"golang.org/x/net/ipv4"
)

type link struct {
	iface  net.Interface
	prefix netip.Prefix
	local  map[netip.Addr]bool
}

func eligible(i net.Interface, p netip.Prefix) bool {
	const need = net.FlagUp | net.FlagMulticast
	return i.Flags&need == need && i.Flags&(net.FlagLoopback|net.FlagPointToPoint) == 0 &&
		p.Addr().Is4() && p.Addr().IsPrivate() && p.Bits() > 0 && p.Bits() < 32
}

func interfaces(names []string) ([]link, error) {
	list, err := net.Interfaces()
	if err != nil {
		return nil, ErrInterfaces
	}
	local := map[netip.Addr]bool{}
	var links []link
	for _, iface := range list {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			p, err := netip.ParsePrefix(addr.String())
			if err != nil {
				continue
			}
			local[p.Addr().Unmap()] = true
			if eligible(iface, p) && (len(names) == 0 || slices.Contains(names, iface.Name)) {
				links = append(links, link{iface, p, local})
			}
		}
	}
	return links, nil
}

// Only accept replies from another private host directly on this link.
func (l link) accepts(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsPrivate() || !l.prefix.Contains(ip) || l.local[ip] || ip == l.prefix.Addr() {
		return false
	}
	if l.prefix.Bits() >= 31 {
		return true
	}
	if ip == l.prefix.Masked().Addr() {
		return false
	}
	return l.prefix.Contains(ip.Next()) // exclude the directed broadcast
}

type socket interface {
	WriteToUDPAddrPort([]byte, netip.AddrPort) (int, error)
	ReadFromUDPAddrPort([]byte) (int, netip.AddrPort, error)
	SetDeadline(time.Time) error
	Close() error
}
type opener func(context.Context, link, Protocol) (socket, error)

func openSocket(ctx context.Context, l link, p Protocol) (socket, error) {
	var config net.ListenConfig
	conn, err := config.ListenPacket(ctx, "udp4", netip.AddrPortFrom(l.prefix.Addr(), 0).String())
	if err != nil {
		return nil, err
	}
	ipv := ipv4.NewPacketConn(conn)
	ttl := 1
	// RFC 6762 section 11, link-local multicast group.
	if p == MDNS {
		ttl = 255
	}
	if err = ipv.SetMulticastInterface(&l.iface); err == nil {
		err = ipv.SetMulticastTTL(ttl)
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn.(*net.UDPConn), nil
}

type query struct {
	destination netip.AddrPort
	packets     [][]byte
	parse       func(netip.AddrPort, []byte) ([]sighting, [][]byte)
	truncated   *bool // optional per-round follow-up budget
}

func newQuery(p Protocol, withDNS, iot bool) query {
	switch p {
	case ONVIF:
		return onvifQuery()
	case MDNS:
		return serviceQuery(iot)
	default:
		return ssdpQuery(withDNS)
	}
}

type result struct {
	sent, limited bool
	found         []sighting
	issue         Issue
}

func run(ctx context.Context, l link, p Protocol, open opener, withDNS, iot bool) (out result) {
	out.issue.Protocol = p
	if ctx.Err() != nil {
		return
	}
	conn, err := open(ctx, l, p)
	if err != nil {
		out.issue.Code = "open"
		return
	}
	defer conn.Close()
	end, _ := ctx.Deadline()
	if conn.SetDeadline(end) != nil {
		out.issue.Code = "deadline"
		return
	}
	// Install cancellation last so setting the round deadline can never
	// overwrite a shorter deadline set by a concurrent parent cancellation.
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	q := newQuery(p, withDNS, iot)
	send := func(requests [][]byte) {
		for _, b := range requests {
			if ctx.Err() != nil {
				return
			}
			if n, e := conn.WriteToUDPAddrPort(b, q.destination); e != nil || n != len(b) {
				out.issue.Code = "send"
			} else {
				out.sent = true
			}
		}
	}
	send(q.packets)
	if !out.sent {
		return
	}
	// Receive even oversized datagrams intact. Windows otherwise reports
	// WSAEMSGSIZE as a socket error, ending the round on the first one.
	buf := make([]byte, 65535)
	for n := 0; n < maxPackets; n++ {
		if ctx.Err() != nil {
			return
		}
		size, from, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			var ne net.Error
			if ctx.Err() == nil && !(errors.As(err, &ne) && ne.Timeout()) {
				out.issue.Code = "receive"
			}
			return
		}
		if size == 0 || size > maxPacket || !l.accepts(from.Addr()) {
			continue
		}
		rows, follow := q.parse(from, buf[:size])
		if q.truncated != nil && *q.truncated {
			out.limited = true
		}
		send(follow)
		if len(rows) >= maxResults-len(out.found) {
			out.found = append(out.found, rows[:maxResults-len(out.found)]...)
			out.limited = true
			return
		}
		out.found = append(out.found, rows...)
	}
	out.limited = true
	return
}

func discover(ctx context.Context, opts Options, enumerate func([]string) ([]link, error), open opener) (Report, error) {
	report := Report{Devices: []Device{}}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if opts.Timeout < 0 || opts.Timeout > 5*time.Second || (opts.IdentityKey != nil && len(opts.IdentityKey) < 32) {
		return report, ErrOptions
	}
	if opts.Timeout == 0 {
		opts.Timeout = 2200 * time.Millisecond
	}
	protocols := []Protocol{ONVIF, MDNS, SSDP}
	for _, p := range opts.Protocols {
		if !slices.Contains(protocols, p) {
			return report, ErrOptions
		}
	}
	for _, name := range opts.Interfaces {
		if name == "" {
			return report, ErrOptions
		}
	}
	round, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	links, err := enumerate(opts.Interfaces)
	if err != nil {
		return report, ErrInterfaces
	}
	if len(links) == 0 {
		report.Issues = []Issue{{Code: "no-interface"}}
		return report, ctx.Err()
	}
	if len(links) > maxLinks {
		links = links[:maxLinks]
		report.Truncated = true
	}
	// One goroutine and socket per link/protocol pair, never per reply.
	results := make(chan result, len(links)*len(protocols))
	withDNS := len(opts.Protocols) == 0 || slices.Contains(opts.Protocols, MDNS)
	count := 0
	for _, l := range links {
		for _, p := range protocols {
			if len(opts.Protocols) > 0 && !slices.Contains(opts.Protocols, p) {
				continue
			}
			count++
			go func() { results <- run(round, l, p, open, withDNS, opts.IncludeIoT) }()
		}
	}
	var all []sighting
	sent := false
	for range count {
		res := <-results
		sent = sent || res.sent
		report.Truncated = report.Truncated || res.limited
		all = append(all, res.found...)
		if res.issue.Code != "" && !slices.Contains(report.Issues, res.issue) {
			report.Issues = append(report.Issues, res.issue)
		}
	}
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	slices.SortFunc(report.Issues, func(a, b Issue) int { return cmp.Or(cmp.Compare(a.Protocol, b.Protocol), cmp.Compare(a.Code, b.Code)) })
	if !sent {
		return report, ErrUnavailable
	}
	collect(all, &report, opts.IdentityKey)
	return report, nil
}
