// Package hatch discovers advertised device services on a local IPv4 network.
// A discovery is a hint, never a proof of identity, authorization or playability.
// Discover sends only service-specific multicast requests. It does not open
// streams, fetch device descriptions or interact with cloud services.
package hatch

import (
	"cmp"
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Protocol names the mechanism that supplied a service.
type Protocol string

const (
	ONVIF Protocol = "onvif"
	MDNS  Protocol = "mdns"
	SSDP  Protocol = "ssdp"
)

// Kind distinguishes a setup endpoint from a media hint or device description.
type Kind string

const (
	DeviceService     Kind = "onvif-device"
	RTSP              Kind = "rtsp"
	RTSPS             Kind = "rtsps"
	ShellyRPC         Kind = "shelly"
	HomeAssistant     Kind = "home-assistant"
	CameraDescription Kind = "upnp-camera"
	ServerDescription Kind = "upnp-media-server"
)

// Service is an unverified advertisement. URL is a device service for ONVIF,
// a description for SSDP and just a scheme and authority for DNS-SD. Never
// supply a description or a partial media address to a player.
type Service struct {
	Protocol Protocol `json:"protocol"`
	Kind     Kind     `json:"kind"`
	URL      string   `json:"url"`
}

// Device groups services observed at one address during a single round.
// Neither Address nor Name is a persistent identity. Name is taken only
// from the first service's protocol and may be empty.
type Device struct {
	Address  netip.Addr `json:"address"`
	Name     string     `json:"name,omitempty"`
	Services []Service  `json:"services"`
	// ID is a local, pseudonymous correlation hint. Empty means there was
	// no sufficiently specific identifier or it was ambiguous. Never use
	// it to authenticate or silently reconnect. Excluded from JSON.
	ID             string   `json:"-"`
	IdentitySource Protocol `json:"identitySource,omitempty"`
	Profile        Profile  `json:"profile"`
}

// Options has useful zero values. Interfaces and Protocols are optional
// allowlists. Timeout bounds the entire round (default 2.2s, maximum 5s).
type Options struct {
	// IncludeIoT enables additional DNS-SD questions on the mDNS worker.
	IncludeIoT bool
	Interfaces []string
	Protocols  []Protocol
	Timeout    time.Duration
	// IdentityKey optionally scopes IDs across restarts. Supply a private
	// random key per installation (at least 32 bytes). Nil uses a random
	// process-local key. Do not reuse a login or device credential.
	IdentityKey []byte `json:"-"`
}

// Issue reports degraded coverage without local interface names or raw errors.
type Issue struct {
	Protocol Protocol `json:"protocol,omitempty"`
	Code     string   `json:"code"`
}

// Report is a deterministic snapshot. A partial failure on one interface does
// not discard answers from the others. Truncated means a resource cap was hit.
type Report struct {
	Devices   []Device `json:"devices"`
	Issues    []Issue  `json:"issues,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
}

var (
	ErrOptions     = errors.New("hatch: invalid discovery options")
	ErrInterfaces  = errors.New("hatch: cannot enumerate network interfaces")
	ErrUnavailable = errors.New("hatch: no discovery request could be sent")
)

const (
	maxLinks    = 8
	maxDevices  = 128
	maxServices = 8
	maxPacket   = 16384
	maxPackets  = 192
	maxResults  = 256
)

type sighting struct {
	addr    netip.Addr
	name    string
	service Service
	facts   facts
}

func cleanName(s string) string {
	if !utf8.ValidString(s) {
		return ""
	}
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == unicode.ReplacementChar {
			continue
		}
		if b.Len()+utf8.RuneLen(r) > 96 {
			break
		}
		b.WriteRune(r)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func priority(s Service) int {
	switch s.Kind {
	case DeviceService:
		if strings.HasPrefix(s.URL, "https://") {
			return 0
		}
		return 1
	case RTSPS:
		return 2
	case RTSP:
		return 3
	default:
		return 4
	}
}

func collect(all []sighting, r *Report, key []byte) {
	// A media server by itself is outside camera discovery. Use its role
	// only to clarify an otherwise unidentified RTSP advertisement.
	streams, cameras := map[netip.Addr]bool{}, map[netip.Addr]bool{}
	for _, s := range all {
		switch s.service.Kind {
		case DeviceService, CameraDescription:
			cameras[s.addr] = true
		case RTSP, RTSPS:
			streams[s.addr] = true
		}
	}
	all = slices.DeleteFunc(all, func(s sighting) bool {
		return s.service.Kind == ServerDescription && (!streams[s.addr] || cameras[s.addr])
	})
	slices.SortFunc(all, func(a, b sighting) int {
		return cmp.Or(a.addr.Compare(b.addr), cmp.Compare(priority(a.service), priority(b.service)),
			cmp.Compare(a.service.URL, b.service.URL), cmp.Compare(a.name, b.name))
	})
	r.Devices = []Device{}
	var groups []observations
	owners := make(map[string]int)
	for _, v := range all {
		n := len(r.Devices)
		if n == 0 || r.Devices[n-1].Address != v.addr {
			if n >= maxDevices {
				r.Truncated = true
				break
			}
			r.Devices = append(r.Devices, Device{Address: v.addr})
			groups = append(groups, observations{})
		}
		d := &r.Devices[len(r.Devices)-1]
		i := len(groups) - 1
		groups[i].add(v)
		// Record every claim, even when the same protocol sends different
		// IDs on one address. Packet ordering must not hide a cloned ID.
		if id := v.facts.uuid; id != "" {
			if j, seen := owners[id]; seen && j != i {
				groups[i].conflict = true
				groups[j].conflict = true
			} else {
				owners[id] = i
			}
		}
		if d.Name == "" && (len(d.Services) == 0 || d.Services[0].Protocol == v.service.Protocol) {
			d.Name = cleanName(v.name)
		}
		if !slices.Contains(d.Services, v.service) {
			// A second reply can advertise a different port for the same
			// transport. Keep the choices visible but don't infer which one
			// belongs to the advertised camera. RTSP and RTSPS can coexist.
			if (v.service.Kind == RTSP || v.service.Kind == RTSPS) && slices.ContainsFunc(d.Services, func(previous Service) bool {
				return previous.Kind == v.service.Kind && previous.URL != v.service.URL
			}) {
				groups[i].conflict = true
			}
			if len(d.Services) >= maxServices {
				r.Truncated = true
				continue
			}
			d.Services = append(d.Services, v.service)
		}
	}
	describe(r, groups, key)
}

// Discover performs one bounded round on eligible multicast interfaces.
// An empty network is a successful empty result. Callers should discard a
// canceled round. This function never starts background watchers.
func Discover(ctx context.Context, opts Options) (Report, error) {
	return discover(ctx, opts, interfaces, openSocket)
}
