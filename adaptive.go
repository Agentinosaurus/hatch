package hatch

import (
	"context"

	"github.com/agentinosaurus/hatch/media"
)

// Eco is an explicit opt-in for adaptive monitoring on small computers.
const Eco Mode = "eco"

// AdaptivePlan chooses a permanent monitoring profile. The original profile
// remains the detail source. Static StreamPolicy selection is unchanged.
func AdaptivePlan(ctx context.Context, profiles []StreamProfile, mode Mode) (Plan, error) {
	if mode != Eco && mode != Balanced {
		return Plan{}, InvalidSource
	}
	plan, err := Resolve(ctx, Request{Profiles: profiles, Policy: StreamPolicy{Mode: Original}})
	if err != nil {
		return Plan{}, err
	}
	plan.Policy = mode
	main := profiles[0]
	codec := media.Codec("video", main.Encoder.Encoding)
	high := main.Encoder.Resolution
	if !main.valid() || codec == "unknown" || max(high.Width, high.Height) > 4096 || min(high.Width, high.Height) > 2160 || main.FPS() > 60 {
		return plan, nil
	}
	long, short, fps := 1280, 720, 10.0
	if mode == Eco {
		long, short, fps = 640, 360, 5
	}
	best := float64(high.Width*high.Height) * main.FPS() * .75
	for _, p := range profiles[1:] {
		if !sameView(p, main) || media.Codec("video", p.Encoder.Encoding) != codec {
			continue
		}
		r := p.Encoder.Resolution
		// Alternating samples must align more strictly than static profiles.
		if r.Width*high.Height != r.Height*high.Width || min(r.Width, r.Height) < short || max(r.Width, r.Height) < long || p.FPS() < fps ||
			r.Width >= high.Width || r.Height >= high.Height ||
			(main.Encoder.Rate.Bitrate > 0 && p.Encoder.Rate.Bitrate > main.Encoder.Rate.Bitrate) {
			continue
		}
		cost := float64(r.Width*r.Height) * p.FPS()
		if cost >= best {
			continue
		}
		best = cost
		plan.token, plan.original, plan.alternative, plan.Reason = p.Token, main.Token, true, "adaptive"
	}
	return plan, nil
}

// DetailToken is local-only and empty after verification falls back to one stream.
func (p Plan) DetailToken() string {
	if p.Reason != "adaptive" || !p.alternative {
		return ""
	}
	return p.original
}
