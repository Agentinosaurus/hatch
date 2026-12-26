package device

import (
	"context"
	"net"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/agentinosaurus/hatch"
	rtsp "github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/pion/rtp"
)

type trackKind int

const (
	videoTrack trackKind = iota
	audioTrack
	pcmTrack
	talkTrack
	metaTrack
)

type Stream struct {
	ep   *endpoint
	kind trackKind
}
type Metadata struct {
	ep       *endpoint
	verified bool
}
type Audio struct {
	ep                      *endpoint
	input, pcm, talk, write bool
}

// Packet contains a single RTP payload and its native timing. Data is owned
// by the consumer. It is intentionally excluded from JSON.
type Packet struct {
	Codec           string
	Clock           int
	Sequence        uint16
	Timestamp, SSRC uint32
	Marker          bool
	Data            []byte `json:"-"`
}

func (Packet) String() string     { return "[RTP packet]" }
func (p Packet) GoString() string { return p.String() }

type session struct {
	client *rtsp.Client
	desc   *description.Session
	cancel context.CancelFunc
}

func (s *session) close() { s.client.Close(); s.cancel() }

func responseError(ctx context.Context, r *base.Response, e error) error {
	if r != nil {
		switch {
		case r.StatusCode == 401 || r.StatusCode == 403:
			return hatch.Rejected
		case r.StatusCode >= 300 && r.StatusCode < 400:
			return hatch.Redirected
		case r.StatusCode == 551 || r.StatusCode == 461:
			return ErrUnsupported
		}
	}
	return failure(ctx, e)
}

func (ep *endpoint) describe(ctx context.Context, back bool) (*session, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(ctx)
	u := base.URL(*ep.u)
	if ep.user != "" {
		u.User = url.UserPassword(ep.user, ep.pass)
	}
	tcp := rtsp.ProtocolTCP
	var opened atomic.Bool
	client := &rtsp.Client{
		TLSConfig: ep.tls,
		Scheme:    u.Scheme, Host: u.Host, Protocol: &tcp, RequestBackChannels: back,
		ReadTimeout: 8 * time.Second, WriteTimeout: 4 * time.Second,
		OnDecodeError: func(error) {}, OnPacketsLost: func(uint64) {}, OnTransportSwitch: func(error) {},
		OnResponse:    func(r *base.Response) { delete(r.Header, "Location") },
		ResolveIPAddr: func(string, string) (*net.IPAddr, error) { return nil, hatch.Blocked },
		DialContext: func(inner context.Context, network, addr string) (net.Conn, error) {
			if network != "tcp" || addr != net.JoinHostPort(ep.u.Hostname(), port(ep.u)) || !opened.CompareAndSwap(false, true) {
				return nil, hatch.Blocked
			}
			op, stop := context.WithCancel(inner)
			defer stop()
			done := context.AfterFunc(ctx, stop)
			defer done()
			conn, e := ep.dial(op, network, addr)
			if e != nil {
				return nil, e
			}
			context.AfterFunc(ctx, func() { _ = conn.Close() })
			return conn, nil
		},
	}
	if e := client.Start(); e != nil {
		cancel()
		return nil, hatch.Unavailable
	}
	s := &session{client: client, cancel: cancel}
	desc, r, e := client.Describe(&u)
	if e != nil {
		err := responseError(ctx, r, e)
		s.close()
		return nil, err
	}
	if desc.BaseURL == nil || desc.BaseURL.Scheme != u.Scheme || desc.BaseURL.Hostname() != u.Hostname() || port((*url.URL)(desc.BaseURL)) != port(ep.u) || len(desc.Medias) > 64 {
		s.close()
		return nil, hatch.Blocked
	}
	s.desc = desc
	return s, nil
}

func (s *session) find(kind trackKind) (*description.Media, format.Format) {
	for _, m := range s.desc.Medias {
		if m.IsBackChannel != (kind == talkTrack) {
			continue
		}
		for _, f := range m.Formats {
			switch kind {
			case videoTrack:
				if m.Type == description.MediaTypeVideo {
					return m, f
				}
			case audioTrack:
				if m.Type == description.MediaTypeAudio {
					return m, f
				}
			case pcmTrack, talkTrack:
				if g, ok := f.(*format.G711); ok && m.Type == description.MediaTypeAudio && g.SampleRate == 8000 && g.ChannelCount == 1 {
					return m, f
				}
			case metaTrack:
				if m.Type == description.MediaTypeApplication && strings.EqualFold(f.RTPMap(), "vnd.onvif.metadata/90000") {
					return m, f
				}
			}
		}
	}
	return nil, nil
}

func (c *Client) inspectRTSP(ctx context.Context, ep *endpoint, opts Options) error {
	s, e := ep.describe(ctx, opts.ProbeBackchannel)
	if e != nil {
		return e
	}
	defer s.close()
	has := func(kind trackKind) bool { m, _ := s.find(kind); return m != nil }
	c.caps.Video = has(videoTrack)
	if c.caps.Video {
		c.Video = Stream{ep, videoTrack}
	}
	c.caps.Audio = has(audioTrack)
	c.caps.PCM = has(pcmTrack)
	c.caps.Talk = opts.ProbeBackchannel && has(talkTrack)
	c.Audio = Audio{ep, c.caps.Audio, c.caps.PCM, c.caps.Talk, opts.AllowTalk}
	if has(metaTrack) {
		c.caps.ONVIF.Analytics = true
		if opts.VerifiedProfileM {
			c.caps.ONVIF.ProfileM = true
			c.ONVIF.ProfileM = Metadata{ep, true}
		}
		c.ONVIF.Analytics = Metadata{ep, opts.VerifiedProfileM}
	}
	return nil
}

func (s *session) setup(ctx context.Context, kind trackKind) (*description.Media, format.Format, error) {
	m, f := s.find(kind)
	if m == nil {
		return nil, nil, ErrUnsupported
	}
	target, e := m.URL(s.desc.BaseURL)
	if e != nil || target.Scheme != s.desc.BaseURL.Scheme || target.Host != s.desc.BaseURL.Host || !clean(target.Path, 4096) {
		return nil, nil, hatch.Blocked
	}
	if r, e := s.client.Setup(s.desc.BaseURL, m, 0, 0); e != nil {
		return nil, nil, responseError(ctx, r, e)
	}
	return m, f, nil
}
func (s *session) play(ctx context.Context) (<-chan struct{}, error) {
	if r, e := s.client.Play(nil); e != nil {
		return nil, responseError(ctx, r, e)
	}
	done := make(chan struct{})
	go func() { _ = s.client.Wait(); close(done) }()
	return done, nil
}

// Open requests exactly one track over interleaved TCP. A slow consumer
// terminates this subscription rather than dropping packets without notice.
func (v Stream) Open(ctx context.Context, consume func(Packet) error) error {
	return v.open(ctx, nil, consume)
}

func (v Stream) open(ctx context.Context, init func(format.Format) error, consume func(Packet) error) error {
	if v.ep == nil {
		return ErrUnsupported
	}
	if consume == nil {
		return hatch.InvalidSource
	}
	s, e := v.ep.describe(ctx, false)
	if e != nil {
		return e
	}
	defer s.close()
	m, f, e := s.setup(ctx, v.kind)
	if e != nil {
		return e
	}
	if init != nil {
		if err := init(f); err != nil {
			return err
		}
	}
	codec, _, _ := strings.Cut(f.RTPMap(), "/")
	if !clean(codec, 64) {
		return ErrMalformed
	}
	packets := make(chan Packet, 64)
	overflow := make(chan struct{}, 1)
	s.client.OnPacketRTP(m, f, func(p *rtp.Packet) {
		pkt := Packet{codec, f.ClockRate(), p.SequenceNumber, p.Timestamp, p.SSRC, p.Marker, append([]byte(nil), p.Payload...)}
		select {
		case packets <- pkt:
		default:
			select {
			case overflow <- struct{}{}:
			default:
			}
		}
	})
	done, e := s.play(ctx)
	if e != nil {
		return e
	}
	for ctx.Err() == nil {
		select {
		case <-done:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return ErrInterrupted
		case <-ctx.Done():
			return ctx.Err()
		case <-overflow:
			return ErrInterrupted
		case pkt := <-packets:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if e := consume(pkt); e != nil {
				return e
			}
		}
	}
	return ctx.Err()
}

// One XML document can span multiple packets. The marker closes a document.
// Timestamps can change within it. Never concatenate across packet loss.
func (m Metadata) Subscribe(ctx context.Context, consume func(Scene) error) error {
	if consume == nil {
		return hatch.InvalidSource
	}
	var buf []byte
	var next uint16
	var src uint32
	var started bool
	return (Stream{m.ep, metaTrack}).Open(ctx, func(p Packet) error {
		if started && (p.Sequence != next || p.SSRC != src) {
			return ErrInterrupted
		}
		started = true
		next = p.Sequence + 1
		src = p.SSRC
		if len(buf)+len(p.Data) > maxDocument {
			return ErrMalformed
		}
		buf = append(buf, p.Data...)
		if !p.Marker {
			return nil
		}
		scene, e := ParseMetadata(buf, m.verified)
		if e != nil {
			return e
		}
		buf = buf[:0]
		o := scene.ONVIF
		if len(o.Events)+len(o.ProfileM)+len(o.Analytics) == 0 {
			return nil
		}
		return consume(scene)
	})
}
