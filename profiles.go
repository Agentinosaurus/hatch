package hatch

import (
	"encoding/xml"
	"math"
	"strings"

	"github.com/agentinosaurus/hatch/media"
)

// Rotation preserves the declared ONVIF orientation. Unspecified rotation
// is only comparable to another unspecified rotation. AUTO can change at
// runtime, even if both profiles currently report the same angle.
type Rotation struct {
	XMLName xml.Name `json:"-"`
	Mode    string   `xml:"http://www.onvif.org/ver10/schema Mode"`
	Degree  string   `xml:"http://www.onvif.org/ver10/schema Degree"`
}

func (r Rotation) fixed() bool {
	if r == (Rotation{}) {
		return true
	}
	if r.Mode != "ON" && r.Mode != "OFF" {
		return false
	}
	switch r.Degree {
	case "", "0", "90", "180", "270":
		return true
	}
	return false
}

// StreamProfile contains local ONVIF identifiers. Keep the whole record local.
type StreamProfile struct {
	Token  string `xml:"token,attr" json:"-"`
	Source struct {
		Token    string   `xml:"http://www.onvif.org/ver10/schema SourceToken"`
		ViewMode string   `xml:"ViewMode,attr"`
		Rotate   Rotation `xml:"http://www.onvif.org/ver10/schema Extension>Rotate"`
		Bounds   struct {
			X      int `xml:"x,attr"`
			Y      int `xml:"y,attr"`
			Width  int `xml:"width,attr"`
			Height int `xml:"height,attr"`
		} `xml:"http://www.onvif.org/ver10/schema Bounds"`
	} `xml:"http://www.onvif.org/ver10/schema VideoSourceConfiguration" json:"-"`
	Encoder struct {
		Encoding   string `xml:"http://www.onvif.org/ver10/schema Encoding"`
		Resolution struct {
			Width  int `xml:"http://www.onvif.org/ver10/schema Width"`
			Height int `xml:"http://www.onvif.org/ver10/schema Height"`
		} `xml:"http://www.onvif.org/ver10/schema Resolution"`
		Rate struct {
			Bitrate  int `xml:"http://www.onvif.org/ver10/schema BitrateLimit"`
			FPS      int `xml:"http://www.onvif.org/ver10/schema FrameRateLimit"`
			Interval int `xml:"http://www.onvif.org/ver10/schema EncodingInterval"`
		} `xml:"http://www.onvif.org/ver10/schema RateControl"`
	} `xml:"http://www.onvif.org/ver10/schema VideoEncoderConfiguration"`
}

type Mode string

const (
	Original     Mode = "original"
	Balanced     Mode = "balanced"
	LowCPU       Mode = "low-cpu"
	LowBandwidth Mode = "low-bandwidth"
	HighDetail   Mode = "high-detail"
	AIAnalysis   Mode = "ai-analysis"
	LivePreview  Mode = "live-preview"
)

// StreamPolicy applies to ONVIF profiles. An alternative must always cover
// the same sensor, crop and aspect ratio as the original. These checks cannot
// be disabled. Scores are estimates based on declared encoder settings.
type StreamPolicy struct {
	Mode                Mode
	MinWidth, MinHeight int
	MinFPS              float64
	PreferCodec         string
}

func (p StreamProfile) FPS() float64 {
	return float64(p.Encoder.Rate.FPS) / float64(max(1, p.Encoder.Rate.Interval))
}

func (p StreamProfile) valid() bool {
	r := p.Encoder.Resolution
	return r.Width > 0 && r.Height > 0 && r.Width <= 32768 && r.Height <= 32768 &&
		p.Encoder.Rate.Interval >= 0 && p.FPS() > 0 && p.FPS() <= 1000
}

func sameView(p, base StreamProfile) bool {
	if !p.valid() || !base.valid() || p.Source != base.Source || !p.Source.Rotate.fixed() || strings.TrimSpace(p.Source.Token) == "" || p.Source.Bounds.Width <= 0 || p.Source.Bounds.Height <= 0 {
		return false
	}
	a, b := p.Encoder.Resolution, base.Encoder.Resolution
	return math.Abs((float64(a.Width)/float64(a.Height))/(float64(b.Width)/float64(b.Height))-1) <= .02
}

func chooseProfile(profiles []StreamProfile, policy StreamPolicy) (Plan, error) {
	if len(profiles) == 0 || len(profiles) > 256 {
		return Plan{}, NoProfile
	}
	seen := map[string]bool{}
	for _, p := range profiles {
		if len(p.Token) > 512 || strings.TrimSpace(p.Token) == "" || seen[p.Token] {
			return Plan{}, NoProfile
		}
		seen[p.Token] = true
	}
	if policy.Mode == "" {
		policy.Mode = Original
	}
	switch policy.Mode {
	case Original, Balanced, LowCPU, LowBandwidth, HighDetail, AIAnalysis, LivePreview:
	default:
		return Plan{}, InvalidSource
	}
	if policy.MinWidth < 0 || policy.MinHeight < 0 || policy.MinFPS < 0 || math.IsNaN(policy.MinFPS) || math.IsInf(policy.MinFPS, 0) {
		return Plan{}, InvalidSource
	}
	base := profiles[0]
	accepts := func(p StreamProfile) bool {
		r := p.Encoder.Resolution
		return r.Width >= policy.MinWidth && r.Height >= policy.MinHeight && p.FPS() >= policy.MinFPS
	}
	plan := Plan{Decision: Decision{"onvif", policy.Mode, "original"}, token: base.Token}
	if policy.Mode == Original {
		if !accepts(base) {
			return Plan{}, NoProfile
		}
		return plan, nil
	}
	// Default quality floors affect alternative streams only. Keep the original
	// when the camera exposes no reliable comparison.
	reason := map[Mode]string{
		LowCPU: "same-view-lower-load", Balanced: "balanced", LowBandwidth: "lower-bitrate",
		HighDetail: "more-detail", LivePreview: "smoother-preview", AIAnalysis: "analysis",
	}[policy.Mode]
	score := func(p StreamProfile) float64 {
		r := p.Encoder.Resolution
		pixels := float64(r.Width) * float64(r.Height)
		switch policy.Mode {
		case LowBandwidth:
			if p.Encoder.Rate.Bitrate <= 0 {
				return math.Inf(1)
			}
			return float64(p.Encoder.Rate.Bitrate)
		case HighDetail:
			return -pixels
		case LivePreview:
			return -min(60, p.FPS())
		case AIAnalysis:
			// Prefer detail up to Full HD for sampled frames. Reduce decode
			// work when two encoders meet the same detail target.
			return -min(pixels, 1920*1080) + pixels*p.FPS()/1e6
		}
		return pixels * p.FPS()
	}
	codec := media.Codec("video", base.Encoder.Encoding)
	preferred := media.Codec("video", policy.PreferCodec)
	best, bestPreferred := score(base), preferred != "unknown" && preferred == codec
	found := accepts(base)
	for _, p := range profiles[1:] {
		if !sameView(p, base) || !accepts(p) {
			continue
		}
		r := p.Encoder.Resolution
		if min(r.Width, r.Height) < 720 || max(r.Width, r.Height) < 1280 || p.FPS() < 5 {
			continue
		}
		if policy.Mode == Balanced && (min(r.Width, r.Height) < 1080 || p.FPS() < 10) {
			continue
		}
		next := media.Codec("video", p.Encoder.Encoding)
		if next == "unknown" || next != codec && next != preferred {
			continue
		}
		v := score(p)
		if math.IsInf(v, 1) || policy.Mode == LowBandwidth && base.Encoder.Rate.Bitrate <= 0 {
			continue
		}
		match := preferred != "unknown" && preferred == next
		if found && (bestPreferred && !match || bestPreferred == match && v >= best) {
			continue
		}
		best, bestPreferred, found = v, match, true
		plan.token, plan.Reason = p.Token, reason
		if match && preferred != codec {
			plan.Reason = "preferred-codec"
		}
	}
	if !found {
		return Plan{}, NoProfile
	}
	plan.alternative = plan.token != base.Token
	if plan.alternative && accepts(base) {
		plan.original = base.Token
	}
	return plan, nil
}
