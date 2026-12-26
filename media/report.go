// Package media checks a single authorized input independently of discovery.
// It never chooses an address, supplies credentials or starts a recording.
package media

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
)

const (
	maxBytes  = 64 << 10
	MaxTracks = 16
)

// Evidence describes the strongest observation in this sample, not the
// long-term availability of the track or the content of any audio samples.
type Evidence string

const (
	Listed  Evidence = "listed"
	Packets Evidence = "packets"
	Decoded Evidence = "decoded"
)

type Track struct {
	Index      int      `json:"index"`
	Kind       string   `json:"kind"`
	Codec      string   `json:"codec"`
	Evidence   Evidence `json:"evidence"`
	Width      int      `json:"width,omitempty"`
	Height     int      `json:"height,omitempty"`
	FPS        float64  `json:"fps,omitempty"` // Nominal, not measured throughput.
	SampleRate int      `json:"sampleRate,omitempty"`
	Channels   int      `json:"channels,omitempty"`
}

type Report struct {
	Tracks []Track `json:"tracks"`
}

func (r Report) HasDecoded(kind string) bool {
	for _, t := range r.Tracks {
		if t.Kind == kind && t.Evidence == Decoded {
			return true
		}
	}
	return false
}

var ErrInvalid = errors.New("media: invalid or oversized stream report")

// Codec reduces untrusted encoder names to stable labels. Other codecs
// can still be decoded, but arbitrary device strings must never escape.
func Codec(kind, name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if kind == "video" {
		switch name {
		case "hevc", "h265":
			return "hevc"
		case "jpeg", "mjpeg":
			return "mjpeg"
		case "h264", "mpeg4", "mpeg2video", "h263", "av1", "vp8", "vp9", "rawvideo", "prores", "theora":
			return name
		case "wrapped_avframe":
			return "rawvideo"
		}
	}
	if kind == "audio" {
		switch name {
		case "aac", "opus", "mp3", "mp2", "flac", "ac3", "eac3", "vorbis", "speex", "alac", "pcm_alaw", "pcm_mulaw", "adpcm_g726", "g722", "g711":
			return name
		case "pcm_s16le", "pcm_s16be", "pcm_s24le", "pcm_s24be", "pcm_s32le", "pcm_s32be", "pcm_f32le", "pcm_f32be", "pcm_u8", "pcm":
			return "pcm"
		case "g726":
			return "adpcm_g726"
		}
	}
	return "unknown"
}

type stream struct {
	Index                   *int
	Kind                    string `json:"codec_type"`
	Name                    string `json:"codec_name"`
	Width, Height, Channels int
	Rate                    string `json:"sample_rate"`
	Avg                     string `json:"avg_frame_rate"`
	Nominal                 string `json:"r_frame_rate"`
	Frames                  string `json:"nb_read_frames"`
	Packets                 string `json:"nb_read_packets"`
	Disposition             struct {
		Attached int `json:"attached_pic"`
	}
}

func positive(s string, limit int) int {
	n, err := strconv.ParseUint(s, 10, 31)
	if err != nil || n > uint64(limit) {
		return 0
	}
	return int(n)
}

func rate(values ...string) float64 {
	for _, s := range values {
		a, b, ok := strings.Cut(s, "/")
		if !ok {
			continue
		}
		n, d := positive(a, 1<<30), positive(b, 1<<30)
		if n == 0 || d == 0 {
			continue
		}
		v := float64(n) / float64(d)
		if v >= 0.001 && v <= 1000 {
			return math.Round(v*1000) / 1000
		}
	}
	return 0
}

// Parse reads bounded ffprobe JSON including -count_frames and -count_packets.
// Metadata alone never counts as a successful decode. Omitted values are unknown.
func Parse(r io.Reader) (Report, error) {
	if r == nil {
		return Report{}, ErrInvalid
	}
	b, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	var doc struct{ Streams []stream }
	if err != nil || len(b) > maxBytes || json.Unmarshal(b, &doc) != nil || doc.Streams == nil || len(doc.Streams) > 32 {
		return Report{}, ErrInvalid
	}
	result := Report{Tracks: []Track{}}
	seen := map[int]bool{}
	for _, s := range doc.Streams {
		if s.Disposition.Attached != 0 || (s.Kind != "video" && s.Kind != "audio") {
			continue
		}
		if s.Index == nil || *s.Index < 0 || *s.Index > 65535 || seen[*s.Index] || len(result.Tracks) >= MaxTracks {
			return Report{}, ErrInvalid
		}
		seen[*s.Index] = true
		t := Track{Index: *s.Index, Kind: s.Kind, Codec: Codec(s.Kind, s.Name), Evidence: Listed}
		if positive(s.Packets, 1<<30) > 0 {
			t.Evidence = Packets
		}
		if positive(s.Frames, 1<<30) > 0 {
			t.Evidence = Decoded
		}
		if s.Kind == "video" {
			if s.Width > 0 && s.Width <= 32768 && s.Height > 0 && s.Height <= 32768 {
				t.Width, t.Height = s.Width, s.Height
			}
			t.FPS = rate(s.Avg, s.Nominal)
		} else {
			t.SampleRate = positive(s.Rate, 768000)
			if s.Channels > 0 && s.Channels <= 64 {
				t.Channels = s.Channels
			}
		}
		result.Tracks = append(result.Tracks, t)
	}
	return result, nil
}
