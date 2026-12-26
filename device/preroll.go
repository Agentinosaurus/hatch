package device

import (
	"context"
	"sync"
	"time"

	"github.com/agentinosaurus/hatch"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/pion/rtp"
)

// PreRoll is an opt-in, single-session RAM buffer of complete H.264 access
// units. It requires a running feed, bandwidth and memory, but no image decoder.
type PreRoll struct {
	mu          sync.Mutex
	age         time.Duration
	limit, size int
	frames      []unit
	active      bool
}
type unit struct {
	at   time.Time
	key  bool
	data []byte
}

func (*PreRoll) String() string     { return "[pre-roll]" }
func (b *PreRoll) GoString() string { return b.String() }

func NewPreRoll(age time.Duration, maxBytes int) (*PreRoll, error) {
	if age <= 0 || age > 15*time.Second || maxBytes < 1 || maxBytes > 32<<20 {
		return nil, hatch.InvalidSource
	}
	return &PreRoll{age: age, limit: maxBytes}, nil
}

func (b *PreRoll) evict(now time.Time) {
	for len(b.frames) > 0 {
		v := b.frames[0]
		if b.size <= b.limit && len(b.frames) <= 1800 && now.Sub(v.at) <= b.age && v.key {
			break
		}
		b.size -= len(v.data)
		clear(v.data)
		b.frames[0] = unit{}
		b.frames = b.frames[1:]
	}
}
func (b *PreRoll) push(data []byte, key bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	b.frames = append(b.frames, unit{now, key, data})
	b.size += len(data)
	b.evict(now)
}

// Snapshot returns a private Annex B copy starting with parameter sets and
// an IDR. An empty slice means there is no complete random access point.
func (b *PreRoll) Snapshot() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.evict(time.Now())
	out := make([]byte, 0, b.size)
	for _, f := range b.frames {
		out = append(out, f.data...)
	}
	return out
}

// BufferH264 consumes one explicitly requested video track until cancellation.
// No snapshots survive termination of this session inside the buffer.
func (v Stream) BufferH264(ctx context.Context, b *PreRoll) error {
	if v.kind != videoTrack || v.ep == nil {
		return ErrUnsupported
	}
	if b == nil || b.limit <= 0 {
		return hatch.InvalidSource
	}
	b.mu.Lock()
	if b.active {
		b.mu.Unlock()
		return hatch.ErrBusy
	}
	b.active = true
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		for _, f := range b.frames {
			clear(f.data)
		}
		b.frames = nil
		b.size = 0
		b.active = false
	}()
	var d *rtph264.Decoder
	var sps, pps []byte
	var next uint16
	var src uint32
	started := false
	init := func(f format.Format) error {
		h, ok := f.(*format.H264)
		if !ok {
			return ErrUnsupported
		}
		var e error
		d, e = h.CreateDecoder()
		if e != nil {
			return ErrUnsupported
		}
		sps, pps = h.SafeParams()
		return nil
	}
	return v.open(ctx, init, func(p Packet) error {
		if started && (p.Sequence != next || p.SSRC != src) {
			return ErrInterrupted
		}
		started = true
		next = p.Sequence + 1
		src = p.SSRC
		au, e := d.Decode(&rtp.Packet{Header: rtp.Header{SequenceNumber: p.Sequence, Timestamp: p.Timestamp, Marker: p.Marker}, Payload: p.Data})
		if e == rtph264.ErrMorePacketsNeeded || e == rtph264.ErrNonStartingPacketAndNoPrevious {
			return nil
		}
		if e != nil {
			return ErrMalformed
		}
		idr := false
		for _, n := range au {
			if len(n) == 0 {
				return ErrMalformed
			}
			switch h264.NALUType(n[0] & 31) {
			case h264.NALUTypeIDR:
				idr = true
			case h264.NALUTypeSPS:
				sps = append([]byte(nil), n...)
			case h264.NALUTypePPS:
				pps = append([]byte(nil), n...)
			}
		}
		if idr {
			if len(sps) == 0 || len(pps) == 0 {
				return ErrMalformed
			}
			au = append([][]byte{sps, pps}, au...)
		}
		raw, e := h264.AnnexB(au).Marshal()
		if e != nil {
			return ErrMalformed
		}
		b.push(raw, idr)
		return nil
	})
}
