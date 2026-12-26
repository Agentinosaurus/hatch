package device

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"strings"
	"time"

	"github.com/agentinosaurus/hatch"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/g711"
	"github.com/pion/rtp"
)

// Open delivers native RTP audio in the first advertised input format.
func (a Audio) Open(ctx context.Context, consume func(Packet) error) error {
	if !a.input {
		return ErrUnsupported
	}
	return (Stream{a.ep, audioTrack}).Open(ctx, consume)
}

func swapSamples(buf []byte) {
	for i := 0; i < len(buf); i += 2 {
		buf[i], buf[i+1] = buf[i+1], buf[i]
	}
}

// Listen decodes a mono, 8 kHz G.711 microphone into signed 16-bit
// little-endian PCM. Use Audio.Open for other native RTP audio formats.
func (a Audio) Listen(ctx context.Context, consume func([]byte) error) error {
	if !a.pcm {
		return ErrUnsupported
	}
	if consume == nil {
		return hatch.InvalidSource
	}
	return (Stream{a.ep, pcmTrack}).Open(ctx, func(p Packet) error {
		var pcm []byte
		if strings.EqualFold(p.Codec, "PCMU") {
			var b g711.Mulaw
			b.Unmarshal(p.Data)
			pcm = b
		} else if strings.EqualFold(p.Codec, "PCMA") {
			var b g711.Alaw
			b.Unmarshal(p.Data)
			pcm = b
		} else {
			return ErrUnsupported
		}
		swapSamples(pcm)
		return consume(pcm)
	})
}

// Talk sends an explicit clip of mono 8 kHz signed 16-bit little-endian PCM
// over an ONVIF G.711 backchannel. No microphone is opened. Maximum 30s.
func (a Audio) Talk(ctx context.Context, pcm []byte) error {
	if !a.write {
		return ErrDenied
	}
	if !a.talk || a.ep == nil {
		return ErrUnsupported
	}
	if len(pcm) == 0 || len(pcm)%2 != 0 || len(pcm) > 30*16000 {
		return hatch.InvalidSource
	}
	s, e := a.ep.describe(ctx, true)
	if e != nil {
		return e
	}
	defer s.close()
	m, f, e := s.setup(ctx, talkTrack)
	if e != nil {
		return e
	}
	g := f.(*format.G711)
	done, e := s.play(ctx)
	if e != nil {
		return e
	}
	var seed [10]byte
	rand.Read(seed[:])
	seq := binary.BigEndian.Uint16(seed[:])
	ts := binary.BigEndian.Uint32(seed[2:])
	ssrc := binary.BigEndian.Uint32(seed[6:])
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for offset := 0; offset < len(pcm); offset += 320 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		block := append([]byte(nil), pcm[offset:min(offset+320, len(pcm))]...)
		swapSamples(block)
		var payload []byte
		if g.MULaw {
			payload, e = g711.Mulaw(block).Marshal()
		} else {
			payload, e = g711.Alaw(block).Marshal()
		}
		if e != nil {
			return ErrMalformed
		}
		packet := &rtp.Packet{Header: rtp.Header{Version: 2, Marker: offset == 0, PayloadType: g.PayloadType(), SequenceNumber: seq, Timestamp: ts, SSRC: ssrc}, Payload: payload}
		if e = s.client.WritePacketRTP(m, packet); e != nil {
			return ErrInterrupted
		}
		seq++
		ts += uint32(len(payload))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return ErrInterrupted
		case <-tick.C:
		}
	}
	return nil
}
