package hatch

import (
	"context"
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/agentinosaurus/hatch/media"
)

// ConnectionIssue is a closed diagnostic vocabulary, suitable for localization.
// The host must map transport errors to a known issue before returning them.
type ConnectionIssue string

const (
	InvalidSource        ConnectionIssue = "camera_address"
	NeedChannel          ConnectionIssue = "camera_channel"
	NoProfile            ConnectionIssue = "camera_profile"
	Unavailable          ConnectionIssue = "camera_unavailable"
	Rejected             ConnectionIssue = "camera_credentials"
	TimedOut             ConnectionIssue = "camera_timeout"
	AudioOnly            ConnectionIssue = "camera_audio_only"
	Undecodable          ConnectionIssue = "camera_decode"
	NoVideo              ConnectionIssue = "camera_no_video"
	ChangedCertificate   ConnectionIssue = "camera_certificate_changed"
	UntrustedCertificate ConnectionIssue = "camera_certificate_untrusted"
	Blocked              ConnectionIssue = "camera_destination_blocked"
	Redirected           ConnectionIssue = "camera_redirect"
	NotMJPEG             ConnectionIssue = "camera_not_mjpeg"
)

func (i ConnectionIssue) Error() string { return string(i) }

// Diagnose strips unknown errors and never returns tool output or network data.
func Diagnose(err error) ConnectionIssue {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return TimedOut
	}
	var i ConnectionIssue
	if errors.As(err, &i) {
		switch i {
		case InvalidSource, NeedChannel, NoProfile, Unavailable, Rejected, TimedOut, AudioOnly, Undecodable, NoVideo, ChangedCertificate, UntrustedCertificate, Blocked, Redirected, NotMJPEG:
			return i
		}
	}
	return Unavailable
}

// Preset describes a single selected input. No port or path enumeration occurs.
type Preset struct {
	Brand   string `json:"brand"` // catalog slug
	Model   string `json:"model,omitempty"`
	Host    string `json:"host"`
	Scheme  string `json:"scheme,omitempty"`
	Port    uint16 `json:"port,omitempty"`
	Stream  string `json:"stream,omitempty"`  // main or sub
	Variant string `json:"variant,omitempty"` // explicit hardware family ID
	Channel int    `json:"channel,omitempty"`
	Profile string `json:"profile,omitempty"`
}

var profileNumber = regexp.MustCompile(`^[0-9]{1,3}$`)
var portTemplate = regexp.MustCompile(`:([0-9]+|RTSP_PORT)/`)

func (p Preset) address() (string, error) {
	ip, err := netip.ParseAddr(p.Host)
	if err != nil || !ip.Is4() || !ip.IsPrivate() {
		return "", Blocked
	}
	if p.Scheme == "" {
		p.Scheme = "rtsp"
	}
	if p.Scheme != "rtsp" && p.Scheme != "rtsps" || p.Stream != "" && p.Stream != "main" && p.Stream != "sub" {
		return "", InvalidSource
	}
	for _, b := range families {
		if b.Slug != p.Brand {
			continue
		}
		main, sub, port := b.Stream, b.Sub, b.Port
		if b.ManualOnly {
			return "", NoProfile
		}
		if p.Variant != "" {
			idx := slices.IndexFunc(b.Streams, func(v StreamVariant) bool { return v.ID == p.Variant })
			if idx < 0 || p.Model != "" {
				return "", NoProfile
			}
			main, sub = b.Streams[idx].Main, b.Streams[idx].Sub
		}
		if p.Model != "" {
			matched := false
			for _, m := range b.Models {
				if m.Name != p.Model && !slices.Contains(m.Aliases, p.Model) {
					continue
				}
				matched = true
				if !m.AllowsPreset() {
					return "", NoProfile
				}
				if m.Path != "" {
					main, sub = m.Path, m.Sub
				}
				if m.Port != 0 {
					port = m.Port
				}
				break
			}
			if !matched {
				return "", NoProfile
			}
		}
		target := main
		if p.Stream == "sub" {
			target = sub
		}
		if target == "" {
			return "", NoProfile
		}
		if strings.Contains(target, "CHANNEL") {
			if p.Channel < 1 || p.Channel > 999 {
				return "", NeedChannel
			}
			channel := strconv.Itoa(p.Channel)
			if p.Channel < 10 {
				target = strings.Replace(target, "Preview_CHANNEL", "Preview_0"+channel, 1)
			}
			target = strings.ReplaceAll(target, "CHANNEL", channel)
		} else if p.Channel != 0 {
			return "", InvalidSource
		}
		if strings.Contains(target, "PROFILE_NUMBER") {
			if !profileNumber.MatchString(p.Profile) {
				return "", NoProfile
			}
			target = strings.Replace(target, "PROFILE_NUMBER", p.Profile, 1)
		} else if p.Profile != "" {
			return "", InvalidSource
		}
		if p.Port != 0 {
			port = p.Port
		}
		if port != 0 {
			target = portTemplate.ReplaceAllString(target, ":"+strconv.Itoa(int(port))+"/")
		}
		target = strings.NewReplacer("rtsp://", p.Scheme+"://", "CAMERA_IP", p.Host, "RECORDER_IP", p.Host).Replace(target)
		u, err := url.Parse(target)
		if err != nil || u.Hostname() != p.Host || u.Scheme != p.Scheme || u.Port() == "" || u.User != nil || u.Fragment != "" {
			return "", InvalidSource
		}
		return target, nil
	}
	return "", NoProfile
}

// Request accepts exactly one user-selected source. The host owns authentication,
// transport policy and camera access. Resolve itself performs no I/O.
type Request struct {
	Preset   *Preset
	Manual   string
	Profiles []StreamProfile
	Policy   StreamPolicy
}

// Decision is the public part of a plan. The optional second attempt is
// the original view of the same ONVIF source.
type Decision struct {
	Method string `json:"method"`
	Policy Mode   `json:"policy"`
	Reason string `json:"reason"`
}

// Plan holds a resolved endpoint or a local ONVIF token. Only the decision
// appears in JSON or formatted strings.
type Plan struct {
	Decision
	endpoint    string
	token       string
	original    string
	alternative bool
}

// Alternative reports whether this plan currently selects a different profile.
func (p Plan) Alternative() bool    { return p.alternative }
func (p Plan) Endpoint() string     { return p.endpoint }
func (p Plan) ProfileToken() string { return p.token }
func (p Plan) String() string       { return p.Method + " / " + string(p.Policy) + " / " + p.Reason }
func (p Plan) GoString() string     { return p.String() }

func Resolve(ctx context.Context, r Request) (Plan, error) {
	if err := ctx.Err(); err != nil {
		return Plan{}, err
	}
	if r.Preset != nil {
		if r.Manual != "" || r.Profiles != nil {
			return Plan{}, InvalidSource
		}
		endpoint, err := r.Preset.address()
		if err != nil {
			return Plan{}, err
		}
		// A documented family URL is not evidence that every model exposes it.
		// A brand or variant chosen without a model is an explicit template.
		reason := "explicit"
		if r.Preset.Model != "" {
			reason = "inferred"
			if m := lookup(r.Preset.Brand, r.Preset.Model).model; m != nil && m.documented() {
				reason = "documented"
			}
		}
		return Plan{Decision: Decision{"catalog", Original, reason}, endpoint: endpoint}, nil
	}
	if r.Manual != "" {
		if r.Profiles != nil || len(r.Manual) > 8192 || strings.ContainsAny(r.Manual, "\r\n\x00") {
			return Plan{}, InvalidSource
		}
		u, err := url.Parse(r.Manual)
		if err != nil || u.Hostname() == "" || u.Opaque != "" || u.Fragment != "" {
			return Plan{}, InvalidSource
		}
		switch u.Scheme {
		case "rtsp", "rtsps", "http", "https":
		default:
			return Plan{}, InvalidSource
		}
		if u.Port() != "" {
			n, err := strconv.ParseUint(u.Port(), 10, 16)
			if err != nil || n == 0 {
				return Plan{}, InvalidSource
			}
		}
		return Plan{Decision: Decision{"manual", Original, "explicit"}, endpoint: r.Manual}, nil
	}
	return chooseProfile(r.Profiles, r.Policy)
}

// Check reports the strongest available video evidence. No packets within
// the sample is inconclusive, and never proves lack of codec support.
func Check(r media.Report) ConnectionIssue {
	if r.HasDecoded("video") {
		return ""
	}
	for _, t := range r.Tracks {
		if t.Kind == "video" && t.Evidence == media.Packets {
			return Undecodable
		}
	}
	if r.HasDecoded("audio") {
		return AudioOnly
	}
	return NoVideo
}

// Verify calls the host on the selected stream, then at most once on its
// original profile. Permission, trust, timeout and unknown failures stop.
// Return the last sample even on a negative result, for audio-only clients.
func (p Plan) Verify(ctx context.Context, sample func(context.Context, Plan) (media.Report, error)) (Plan, media.Report, error) {
	var report media.Report
	if sample == nil || p.endpoint == "" && p.token == "" {
		return Plan{}, report, InvalidSource
	}
	for {
		if err := ctx.Err(); err != nil {
			return p, report, err
		}
		var err error
		report, err = sample(ctx, p)
		if ctx.Err() != nil {
			return p, media.Report{}, ctx.Err()
		}
		if err == nil {
			if issue := Check(report); issue != "" {
				err = issue
			} else {
				return p, report, nil
			}
		}
		issue := Diagnose(err)
		if p.original == "" || !(issue == NoProfile || issue == NoVideo || issue == Undecodable || issue == AudioOnly) {
			return p, report, issue
		}
		p.token, p.original, p.Reason = p.original, "", "original-fallback"
		p.alternative = false
	}
}
