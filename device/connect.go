// Package device opens explicit, independently cancellable sessions with
// a selected LAN device. No subscriptions or device changes occur at Connect.
package device

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/agentinosaurus/hatch"
)

var (
	ErrUnsupported = errors.New("device: capability unavailable")
	ErrDenied      = errors.New("device: operation not granted")
	ErrMalformed   = errors.New("device: malformed or excessive response")
	ErrInterrupted = errors.New("device: stream interrupted")
)

type Endpoint struct {
	URL      string `json:"-"`
	Username string `json:"-"`
	Password string `json:"-"`
}

func (Endpoint) String() string     { return "[endpoint]" }
func (e Endpoint) GoString() string { return e.String() }

// Target contains only user-selected endpoints, never URLs taken directly
// from discovery. Supply credentials separately for each authority.
type Target struct {
	Stream, ONVIF, Shelly Endpoint
	// For Home Assistant, supply the bearer token in Password and select
	// one sensor or binary_sensor. Requires verified TLS even on a LAN.
	HomeAssistant Endpoint
	EntityID      string
}

type Options struct {
	// Optional trusted certificate name and roots. DNS is never used to dial.
	TLSName string
	Roots   *x509.CertPool
	// Permit a trusted LAN without TLS explicitly, including anonymous streams.
	AllowPlaintext                   bool
	AllowPTZ, AllowTalk, AllowSwitch bool
	// ProbeBackchannel requests ONVIF backchannel tracks during DESCRIBE.
	ProbeBackchannel bool
	// VerifiedProfileM is an external attestation for this specific source.
	// Never infer conformance from the mere presence of XML or a product label.
	VerifiedProfileM bool
	// A trusted application can apply additional network restrictions.
	DialContext func(context.Context, string, string) (net.Conn, error)
}

type Capabilities struct {
	HomeAssistant bool               `json:"homeAssistant"`
	Video         bool               `json:"video"`
	Audio         bool               `json:"audio"`
	PCM           bool               `json:"pcm"`
	Talk          bool               `json:"talk"`
	ONVIF         NativeCapabilities `json:"onvif"`
	Shelly        []string           `json:"shelly,omitempty"`
}

type NativeCapabilities struct {
	Analytics bool `json:"analytics"`
	ProfileM  bool `json:"profileM"`
	Events    bool `json:"events"`
	PTZ       bool `json:"ptz"`
}

type Client struct {
	HomeAssistant Hub
	Video         Stream
	Audio         Audio
	ONVIF         Native
	Shelly        Shelly
	caps          Capabilities
}

type Native struct {
	Analytics, ProfileM Metadata
	Events              Events
	PTZ                 PTZ
}

func (*Client) String() string     { return "[device]" }
func (c *Client) GoString() string { return c.String() }
func (c *Client) Capabilities() Capabilities {
	out := c.caps
	out.Shelly = append([]string(nil), out.Shelly...)
	return out
}

type endpoint struct {
	tls        *tls.Config
	u          *url.URL
	user, pass string
	dial       func(context.Context, string, string) (net.Conn, error)
}

func (*endpoint) String() string     { return "[endpoint]" }
func (e *endpoint) GoString() string { return e.String() }

func clean(s string, max int) bool {
	return len(s) <= max && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func parseTarget(ep Endpoint, stream bool, opts Options) (*endpoint, error) {
	if ep == (Endpoint{}) {
		return nil, nil
	}
	u, err := url.Parse(ep.URL)
	if err != nil || !clean(ep.URL, 2048) || !clean(u.Path, 2048) || u.User != nil || u.Fragment != "" || u.Opaque != "" || strings.Contains(ep.URL, "\\") || strings.HasSuffix(u.Host, ":") || !clean(ep.Username, 128) || !clean(ep.Password, 512) || ep.Username == "" && ep.Password != "" {
		return nil, hatch.InvalidSource
	}
	if p := u.Port(); p != "" {
		if n, e := strconv.ParseUint(p, 10, 16); e != nil || n == 0 {
			return nil, hatch.InvalidSource
		}
	}
	addr, err := netip.ParseAddr(u.Hostname())
	if err != nil || !addr.Is4() || !addr.IsPrivate() || strings.HasPrefix(u.Host, "[") {
		return nil, hatch.Blocked
	}
	scheme := "http"
	if stream {
		scheme = "rtsp"
	}
	if u.Scheme != scheme+"s" && (u.Scheme != scheme || !opts.AllowPlaintext) {
		return nil, hatch.Blocked
	}
	dial := opts.DialContext
	if dial == nil {
		dial = (&net.Dialer{Timeout: 4 * time.Second}).DialContext
	}
	if !clean(opts.TLSName, 253) {
		return nil, hatch.InvalidSource
	}
	tlsName := opts.TLSName
	if tlsName == "" {
		tlsName = u.Hostname()
	}
	conf := &tls.Config{ServerName: tlsName, RootCAs: opts.Roots, MinVersion: tls.VersionTLS12}
	return &endpoint{conf, u, ep.Username, ep.Password, dial}, nil
}

// Connect inspects the supplied endpoints. It never follows redirects,
// shares credentials across endpoints, or selects another device on failure.
func Connect(ctx context.Context, t Target, opts Options) (*Client, error) {
	return connect(ctx, t, opts, nil)
}

// ReadState performs one sensor read without opening a subscription or
// repeating the status request used for capability inspection.
func ReadState(ctx context.Context, t Target, opts Options) (State, error) {
	if t.Shelly.URL == "" && t.HomeAssistant.URL == "" {
		return State{}, hatch.InvalidSource
	}
	var state State
	_, err := connect(ctx, t, opts, &state)
	if err != nil {
		return State{}, err
	}
	return state, nil
}

func connect(ctx context.Context, t Target, opts Options, reading *State) (*Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rt, err := parseTarget(t.Stream, true, opts)
	if err != nil {
		return nil, err
	}
	on, err := parseTarget(t.ONVIF, false, opts)
	if err != nil {
		return nil, err
	}
	sh, err := parseTarget(t.Shelly, false, opts)
	if err != nil {
		return nil, err
	}
	hub := t.HomeAssistant
	if hub.Username != "" {
		return nil, hatch.InvalidSource
	}
	if hub.Password != "" {
		hub.Username = "Bearer"
	}
	ha, err := parseTarget(hub, false, opts)
	if err != nil {
		return nil, err
	}
	if ha != nil {
		if ha.u.Scheme != "https" {
			return nil, hatch.Blocked
		}
		if ha.pass == "" || !sensorName.MatchString(t.EntityID) || len(t.EntityID) > 128 {
			return nil, hatch.InvalidSource
		}
	} else if t.EntityID != "" {
		return nil, hatch.InvalidSource
	}
	switch {
	case rt != nil || on != nil:
		if sh != nil || ha != nil || rt != nil && on != nil && rt.u.Hostname() != on.u.Hostname() {
			return nil, hatch.InvalidSource
		}
	case sh != nil && ha == nil, ha != nil && sh == nil:
		// A single IoT endpoint has its own credential scope.
	default:
		return nil, hatch.InvalidSource
	}
	for _, host := range []*endpoint{sh, ha} {
		if host != nil && (host.u.RawQuery != "" || host.u.Path != "" && host.u.Path != "/") {
			return nil, hatch.InvalidSource
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	c := &Client{}
	if ha != nil {
		c.HomeAssistant = Hub{ha, t.EntityID}
		state, e := c.HomeAssistant.Status(ctx)
		if e != nil {
			return nil, e
		}
		if reading != nil {
			*reading = state
		}
		c.caps.HomeAssistant = true
	}
	if sh != nil {
		c.Shelly = Shelly{ep: sh, write: opts.AllowSwitch}
		state, e := c.Shelly.Status(ctx)
		if e != nil {
			return nil, e
		}
		if reading != nil {
			*reading = state
		}
		for _, v := range state.Shelly {
			c.caps.Shelly = append(c.caps.Shelly, v.Component)
		}
		c.Shelly.known = append([]string{}, c.caps.Shelly...)
	}
	if on != nil {
		if err := c.inspectONVIF(ctx, on, opts); err != nil {
			return nil, err
		}
	}
	if rt != nil {
		if err := c.inspectRTSP(ctx, rt, opts); err != nil {
			return nil, err
		}
	}
	return c, ctx.Err()
}

func failure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var n net.Error
	if errors.As(err, &n) && n.Timeout() {
		return hatch.TimedOut
	}
	return hatch.Unavailable
}
