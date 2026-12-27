package device

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentinosaurus/hatch"
	"github.com/pion/rtp"
)

const sdp = "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=test\r\nt=0 0\r\na=control:*\r\n" +
	"m=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 packetization-mode=1;sprop-parameter-sets=Z0IAH5WoFAFuQA==,aM4G4g==\r\na=control:video\r\n" +
	"m=audio 0 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=control:mic\r\n" +
	"m=application 0 RTP/AVP 98\r\na=rtpmap:98 vnd.onvif.metadata/90000\r\na=control:meta\r\n"
const backSDP = "m=audio 0 RTP/AVP 8\r\na=rtpmap:8 PCMA/8000\r\na=sendonly\r\na=control:talk\r\n"

var targetRT = Target{Stream: Endpoint{URL: "rtsp://" + host + "/stream"}}

type peerRT struct {
	video              []*rtp.Packet
	connections, plays atomic.Int32
	received           chan rtp.Packet
	track              chan string
	bad                string
}

func (p *peerRT) serve(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReader(c)
	reader := textproto.NewReader(r)
	track := ""
	for {
		h, e := r.Peek(1)
		if e != nil {
			return
		}
		if h[0] == '$' {
			var head [4]byte
			if _, e := io.ReadFull(r, head[:]); e != nil {
				return
			}
			data := make([]byte, binary.BigEndian.Uint16(head[2:]))
			if _, e := io.ReadFull(r, data); e != nil {
				return
			}
			if head[1] == 0 {
				var packet rtp.Packet
				if packet.Unmarshal(data) == nil {
					select {
					case p.received <- packet:
					default:
					}
				}
			}
			continue
		}
		line, e := reader.ReadLine()
		if e != nil {
			return
		}
		headers, e := reader.ReadMIMEHeader()
		if e != nil {
			return
		}
		parts := strings.Split(line, " ")
		if len(parts) < 2 {
			return
		}
		method := parts[0]
		body, fields := "", ""
		switch method {
		case "OPTIONS":
			fields = "Public: DESCRIBE, SETUP, PLAY, TEARDOWN\r\n"
		case "DESCRIBE":
			if p.bad == "redirect" {
				fmt.Fprintf(c, "RTSP/1.0 302 Found\r\nCSeq: %s\r\nLocation: rtsp://%s/other\r\n\r\n", headers.Get("CSeq"), host)
				return
			}
			if p.bad == "auth" {
				fmt.Fprintf(c, "RTSP/1.0 401 Unauthorized\r\nCSeq: %s\r\n\r\n", headers.Get("CSeq"))
				return
			}
			body = sdp
			if headers.Get("Require") == "www.onvif.org/ver20/backchannel" {
				body += backSDP
			}
			fields = fmt.Sprintf("Content-Type: application/sdp\r\nContent-Length: %d\r\n", len(body))
		case "SETUP":
			track = parts[1][strings.LastIndex(parts[1], "/")+1:]
			fields = "Session: 1234\r\nTransport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n"
		case "PLAY":
			fields = "Session: 1234\r\n"
		case "TEARDOWN":
			return
		}
		fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n%s\r\n%s", headers.Get("CSeq"), fields, body)
		if method != "PLAY" {
			continue
		}
		p.plays.Add(1)
		p.track <- track
		send := func(pt uint8, seq uint16, marker bool, b []byte) {
			packet := rtp.Packet{Header: rtp.Header{Version: 2, SSRC: 2, PayloadType: pt, SequenceNumber: seq, Timestamp: uint32(seq) * 1000, Marker: marker}, Payload: b}
			data, _ := packet.Marshal()
			_, _ = c.Write(append([]byte{'$', 0, byte(len(data) >> 8), byte(len(data))}, data...))
		}
		switch track {
		case "meta":
			send(98, 1, false, []byte(metaXML[:100]))
			seq := uint16(2)
			if p.bad == "gap" {
				seq++
			}
			send(98, seq, true, []byte(metaXML[100:]))
		case "mic":
			send(0, 1, true, bytes.Repeat([]byte{255}, 160))
		case "video":
			if len(p.video) > 0 {
				for _, packet := range p.video {
					data, _ := packet.Marshal()
					_, _ = c.Write(append([]byte{'$', 0, byte(len(data) >> 8), byte(len(data))}, data...))
				}
				continue
			}
			send(96, 1, true, []byte{0x65, 1, 2, 3})
		}
	}
}
func loopRT(t *testing.T, bad string, video ...*rtp.Packet) (*peerRT, Options) {
	t.Helper()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	p := &peerRT{bad: bad, video: video, received: make(chan rtp.Packet, 16), track: make(chan string, 16)}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, e := l.Accept()
			if e != nil {
				return
			}
			p.connections.Add(1)
			wg.Add(1)
			go func() { defer wg.Done(); p.serve(c) }()
		}
	}()
	t.Cleanup(func() { l.Close(); wg.Wait() })
	return p, testOptions(l.Addr().String())
}
func TestAudioOpenNative(t *testing.T) {
	p, opts := loopRT(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	c, err := Connect(ctx, targetRT, opts)
	if err != nil {
		t.Fatal(err)
	}
	if (Audio{}).Open(ctx, nil) != ErrUnsupported || c.Audio.Open(ctx, nil) != hatch.InvalidSource || c.Audio.Listen(ctx, nil) != hatch.InvalidSource {
		t.Fatal("capability or consumer check")
	}
	if p.plays.Load() != 0 {
		t.Fatal("unexpected playback")
	}
	stop := errors.New("stop after one native packet")
	var got Packet
	err = c.Audio.Open(ctx, func(pkt Packet) error {
		got = pkt
		return stop
	})
	if err != stop || p.plays.Load() != 1 || <-p.track != "mic" || got.Codec != "PCMU" ||
		got.Clock != 8000 || got.Sequence != 1 || got.Timestamp != 1000 || !got.Marker || !bytes.Equal(got.Data, bytes.Repeat([]byte{255}, 160)) {
		t.Fatal("native timing or payload changed", err)
	}
	got.Data = []byte("synthetic microphone payload")
	raw, err := json.Marshal(got)
	if err != nil || bytes.Contains(raw, []byte("Data")) || fmt.Sprint(got) != "[RTP packet]" || fmt.Sprintf("%#v", got) != "[RTP packet]" ||
		fmt.Sprint(c) != "[device]" || fmt.Sprintf("%#v", c) != "[device]" {
		t.Fatal("packet or client leaked into formatted output")
	}
}

func TestRTSPTracks(t *testing.T) {
	p, opts := loopRT(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	c, e := Connect(ctx, targetRT, opts)
	if e != nil {
		t.Fatal(e)
	}
	caps := c.Capabilities()
	if !caps.Video || !caps.Audio || !caps.PCM || !caps.ONVIF.Analytics || caps.Talk || caps.ONVIF.ProfileM || p.plays.Load() != 0 {
		t.Fatal(caps)
	}
	if c.Audio.Talk(ctx, []byte{0, 0}) != ErrDenied || c.ONVIF.ProfileM.Subscribe(ctx, func(Scene) error { return nil }) != ErrUnsupported {
		t.Fatal("unapproved feature")
	}
	stop := errors.New("consumed")
	if e = c.ONVIF.Analytics.Subscribe(ctx, func(s Scene) error {
		if len(s.ONVIF.Analytics) != 1 {
			t.Fatal("frame")
		}
		return stop
	}); e != stop {
		t.Fatal("metadata", e)
	}
	if e = c.Audio.Listen(ctx, func(pcm []byte) error {
		if len(pcm) != 320 || !bytes.Equal(pcm, make([]byte, 320)) {
			t.Fatal("decode")
		}
		return stop
	}); e != stop {
		t.Fatal("audio", e)
	}
	if e = c.Video.Open(ctx, func(v Packet) error {
		if v.Clock != 90000 || v.Data[0] != 0x65 {
			t.Fatal("video")
		}
		return stop
	}); e != stop {
		t.Fatal("video", e)
	}
	if <-p.track != "meta" || <-p.track != "mic" || <-p.track != "video" {
		t.Fatal("wrong media")
	}
	opts.VerifiedProfileM = true
	opts.ProbeBackchannel = true
	opts.AllowTalk = true
	c, e = Connect(ctx, targetRT, opts)
	if e != nil {
		t.Fatal(e)
	}
	if !c.Capabilities().Talk || !c.Capabilities().ONVIF.ProfileM {
		t.Fatal("missing verified tracks")
	}
	if e = c.ONVIF.ProfileM.Subscribe(ctx, func(s Scene) error {
		if len(s.ONVIF.ProfileM) != 1 {
			t.Fatal("profile M")
		}
		return stop
	}); e != stop {
		t.Fatal(e)
	}
	if c.Audio.Talk(ctx, make([]byte, 480002)) != hatch.InvalidSource {
		t.Fatal("length")
	}
	if e = c.Audio.Talk(ctx, make([]byte, 640)); e != nil {
		t.Fatal(e)
	}
	if <-p.track != "meta" || <-p.track != "talk" {
		t.Fatal("wrong backchannel")
	}
	var a, b rtp.Packet
	select {
	case a = <-p.received:
	case <-ctx.Done():
		t.Fatal("no talkback")
	}
	select {
	case b = <-p.received:
	case <-ctx.Done():
		t.Fatal("missing packet")
	}
	if a.PayloadType != 8 || len(a.Payload) != 160 || b.Timestamp-a.Timestamp != 160 || a.SequenceNumber+1 != b.SequenceNumber {
		t.Fatal("packetization")
	}
}

func TestRTSPBoundaries(t *testing.T) {
	for _, bad := range []string{"redirect", "auth", "gap"} {
		p, opts := loopRT(t, bad)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		c, e := Connect(ctx, targetRT, opts)
		switch bad {
		case "redirect":
			if e != hatch.Redirected || p.connections.Load() != 1 {
				t.Fatal(e)
			}
		case "auth":
			if e != hatch.Rejected || p.connections.Load() != 1 {
				t.Fatal(e)
			}
		case "gap":
			if e != nil {
				t.Fatal(e)
			}
			e = c.ONVIF.Analytics.Subscribe(ctx, func(Scene) error { t.Fatal("mixed fragments"); return nil })
			if e != ErrInterrupted {
				t.Fatal(e)
			}
		}
		cancel()
	}
}
func TestPreRoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, e := NewPreRoll(time.Second, 4)
		if e != nil {
			t.Fatal(e)
		}
		b.push([]byte{0}, false)
		b.push([]byte{1, 2}, true)
		b.push([]byte{3}, false)
		snapshot := b.Snapshot()
		b.push([]byte{4, 5}, true)
		if !bytes.Equal(snapshot, []byte{1, 2, 3}) || !bytes.Equal(b.Snapshot(), []byte{4, 5}) {
			t.Fatal("keyframe or bytes")
		}
		time.Sleep(2 * time.Second)
		if len(b.Snapshot()) != 0 {
			t.Fatal("expired")
		}
	})
	_, opts := loopRT(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	c, e := Connect(ctx, targetRT, opts)
	if e != nil {
		t.Fatal(e)
	}
	b, _ := NewPreRoll(10*time.Second, 1<<20)
	done := make(chan error, 1)
	go func() { done <- c.Video.BufferH264(ctx, b) }()
	for len(b.Snapshot()) == 0 {
		select {
		case e := <-done:
			t.Fatal(e)
		case <-time.After(5 * time.Millisecond):
		}
	}
	if !bytes.Contains(b.Snapshot(), []byte{0x65, 1, 2, 3}) {
		t.Fatal("missing IDR")
	}
	if c.Video.BufferH264(ctx, b) != hatch.ErrBusy {
		t.Fatal("buffer shared across sessions")
	}
	cancel()
	if err := <-done; err != context.Canceled || len(b.Snapshot()) != 0 {
		t.Fatal("leaked buffer", err)
	}
}
