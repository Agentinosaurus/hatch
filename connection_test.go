package hatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/agentinosaurus/hatch/media"
)

func TestConnectionCatalog(t *testing.T) {
	const host = "192.168.3.8"
	snapshot := Catalog()
	snapshot[0].Models[0].Name = "private"
	if len(snapshot) != 24 || Catalog()[0].Models[0].Name == "private" {
		t.Fatal("catalog snapshot")
	}
	count := 0
	for _, b := range Catalog() {
		if len(b.Sources) == 0 || b.Reviewed == "" {
			t.Errorf("missing provenance: %s", b.Slug)
		}
		count += len(b.Models)
		for _, m := range append(b.Models, Model{}) {
			main, sub := b.Stream, b.Sub
			if m.Path != "" {
				main, sub = m.Path, m.Sub
			}
			for stream, template := range map[string]string{"main": main, "sub": sub} {
				p := Preset{Brand: b.Slug, Model: m.Name, Host: host, Stream: stream}
				if strings.Contains(template, "CHANNEL") {
					p.Channel = 3
				}
				if strings.Contains(template, "PROFILE_NUMBER") {
					p.Profile = "4"
				}
				plan, err := Resolve(t.Context(), Request{Preset: &p})
				if m.Conditional || b.ManualOnly || template == "" {
					if err != NoProfile {
						t.Errorf("should require manual selection for %s %s %s: %v", b.Slug, m.Name, stream, err)
					}
				} else if err != nil || !strings.HasPrefix(plan.Endpoint(), "rtsp://"+host+":") || strings.Contains(plan.Endpoint(), "_IP") || strings.Contains(plan.Endpoint(), "CHANNEL") {
					t.Errorf("bad template: %s %s %s %v", b.Slug, m.Name, stream, err)
				} else {
					want := "documented"
					if m.Name == "" {
						want = "explicit"
					} else if m.Evidence.Level == Inferred {
						want = "inferred"
					}
					if plan.Reason != want {
						t.Errorf("wrong evidence for %s %s: got %s, want %s", b.Slug, m.Name, plan.Reason, want)
					}
				}
			}
		}
	}
	if count != 192 {
		t.Fatal(count)
	}
	for _, c := range []struct {
		p     Preset
		want  string
		issue ConnectionIssue
	}{
		{Preset{Brand: "tapo", Model: "C200", Scheme: "rtsps", Port: 8322, Stream: "sub"}, "rtsps://" + host + ":8322/stream2", ""},
		{Preset{Brand: "foscam"}, "rtsp://" + host + ":88/videoMain", ""},
		{Preset{Brand: "zosi"}, "", NoProfile},
		{Preset{Brand: "zosi", Variant: "wrong"}, "", NoProfile},
		{Preset{Brand: "zosi", Variant: "poe", Stream: "sub"}, "rtsp://" + host + ":554/ucast/12", ""},
		{Preset{Brand: "zosi", Variant: "wifi"}, "rtsp://" + host + ":554/video1", ""},
		{Preset{Brand: "hanwha", Profile: "03"}, "rtsp://" + host + ":554/profile03/media.smp", ""},
		{Preset{Brand: "reolink", Model: "RLN8-410", Channel: 3}, "rtsp://" + host + ":554/Preview_03_main", ""},
		{Preset{Brand: "hikvision", Model: "NVR", Channel: 11, Stream: "sub"}, "rtsp://" + host + ":554/Streaming/channels/1102", ""},
		{Preset{Brand: "vigi", Model: "NVR"}, "", NeedChannel},
		{Preset{Brand: "dahua", Model: "NVR", Channel: 1000}, "", NeedChannel},
		{Preset{Brand: "tapo", Channel: 1}, "", InvalidSource},
		{Preset{Brand: "tapo", Host: "127.0.0.1"}, "", Blocked},
		{Preset{Brand: "tapo", Host: "203.0.113.1"}, "", Blocked},
		{Preset{Brand: "tapo", Scheme: "http"}, "", InvalidSource},
		{Preset{Brand: "tapo", Stream: "other"}, "", InvalidSource},
		{Preset{Brand: "tapo", Model: "C200X"}, "", NoProfile},
		{Preset{Brand: "hanwha", Profile: "1/2"}, "", NoProfile},
		{Preset{Brand: "unknown"}, "", NoProfile},
	} {
		if c.p.Host == "" {
			c.p.Host = host
		}
		plan, err := Resolve(t.Context(), Request{Preset: &c.p})
		if Diagnose(err) != c.issue || plan.Endpoint() != c.want {
			t.Errorf("%v got %q %v", c.p, plan.Endpoint(), err)
		}
		if err == nil && c.p.Model == "" && plan.Reason != "explicit" {
			t.Errorf("brand-only selection asserted model support for %s", c.p.Brand)
		}
	}
	if !devices(probeClaims(peer, sampleUUID, "manufacturer/Tapo", "hardware/RLN8-410"))[0].Profile.Ambiguous {
		t.Fatal("contradictory claims")
	}
}

func TestConnectionManual(t *testing.T) {
	for _, r := range []Request{{Manual: "http://device", Preset: &Preset{}}, {Manual: "rtsp://device", Profiles: []StreamProfile{}}, {Preset: &Preset{}, Profiles: []StreamProfile{}}, {Manual: "file:///path"}, {Manual: "rtsp://invalid:0"}, {Manual: "rtsp://host#fragment"}, {Manual: "rtsp://cam:65536/video"}, {Manual: "rtsp://cam/\n"}} {
		if _, err := Resolve(t.Context(), r); err != InvalidSource {
			t.Error(err)
		}
	}
	for _, scheme := range []string{"rtsp", "rtsps", "http", "https"} {
		raw := scheme + "://private:private@device/secret?key=private"
		p, err := Resolve(t.Context(), Request{Manual: raw})
		if err != nil || p.Endpoint() != raw {
			t.Fatal("manual input")
		}
		data, _ := json.Marshal(p)
		if strings.Contains(fmt.Sprintf("%+v %#v %s", p, p, data), "private") {
			t.Fatal("sensitive plan")
		}
	}
	if Diagnose(errors.New("private")) != Unavailable || Diagnose(ConnectionIssue("secret")) != Unavailable {
		t.Fatal("diagnostic escape")
	}
}

func testProfiles() []StreamProfile {
	var b strings.Builder
	b.WriteString(profilesStart)
	for _, v := range []struct {
		key                 string
		w, h, rate, bitrate int
	}{
		{"base", 2560, 1440, 25, 4000}, {"detail", 3840, 2160, 25, 8000}, {"full", 1920, 1080, 15, 1000},
		{"low", 1280, 720, 5, 700}, {"data", 1280, 720, 10, 500}, {"fast", 1920, 1080, 50, 9000}, {"analysis", 1920, 1080, 6, 1200},
	} {
		fmt.Fprintf(&b, `<trt:Profiles token="%s"><tt:VideoSourceConfiguration><tt:SourceToken>one</tt:SourceToken><tt:Bounds x="0" y="0" width="3840" height="2160"/></tt:VideoSourceConfiguration><tt:VideoEncoderConfiguration><tt:Encoding>H264</tt:Encoding><tt:Resolution><tt:Width>%d</tt:Width><tt:Height>%d</tt:Height></tt:Resolution><tt:RateControl><tt:FrameRateLimit>%d</tt:FrameRateLimit><tt:EncodingInterval>2</tt:EncodingInterval><tt:BitrateLimit>%d</tt:BitrateLimit></tt:RateControl></tt:VideoEncoderConfiguration></trt:Profiles>`, v.key, v.w, v.h, 2*v.rate, v.bitrate)
	}
	b.WriteString(profilesEnd)
	return ParseProfiles([]byte(b.String()))
}

func TestConnectionPolicies(t *testing.T) {
	profiles := testProfiles()
	if len(profiles) != 7 {
		t.Fatal("fixture")
	}
	for mode, want := range map[Mode]string{"": "base", Original: "base", LowCPU: "low", Balanced: "full", HighDetail: "detail", AIAnalysis: "analysis", LowBandwidth: "data", LivePreview: "fast"} {
		p, err := Resolve(t.Context(), Request{Profiles: profiles, Policy: StreamPolicy{Mode: mode}})
		if err != nil || p.ProfileToken() != want {
			t.Errorf("%s: %s %v", mode, p.ProfileToken(), err)
		}
	}
	for _, modify := range []func(*StreamProfile){
		func(p *StreamProfile) { p.Source.Token = "other" },
		func(p *StreamProfile) { p.Source.Bounds.X++ },
		func(p *StreamProfile) { p.Encoder.Resolution.Height = 900 },
		func(p *StreamProfile) { p.Encoder.Rate.Interval = 30 },
		func(p *StreamProfile) { p.Encoder.Encoding = "unknown" },
		func(p *StreamProfile) { p.Encoder.Encoding = "H265" },
		func(p *StreamProfile) { p.Encoder.Resolution.Width = 0 },
	} {
		pair := []StreamProfile{profiles[0], profiles[3]}
		modify(&pair[1])
		p, err := chooseProfile(pair, StreamPolicy{Mode: LowCPU})
		if err != nil || p.ProfileToken() != "base" {
			t.Fatal("unsafe substitution", p)
		}
	}
	for _, policy := range []StreamPolicy{{Mode: "invalid"}, {MinWidth: -1}, {MinFPS: math.NaN()}, {MinFPS: math.Inf(1)}} {
		if _, err := chooseProfile(profiles, policy); err != InvalidSource {
			t.Error(err)
		}
	}
	if _, err := chooseProfile(profiles, StreamPolicy{Mode: LowCPU, MinHeight: 3000}); err != NoProfile {
		t.Error(err)
	}
	p, err := chooseProfile(profiles, StreamPolicy{Mode: LowCPU, MinWidth: 1920, MinFPS: 12})
	if err != nil || p.ProfileToken() != "full" {
		t.Fatal(p, err)
	}
	profiles[1].Encoder.Encoding = "H265"
	p, err = chooseProfile(profiles, StreamPolicy{Mode: LowCPU, PreferCodec: "hevc"})
	if err != nil || p.ProfileToken() != "detail" || p.Reason != "preferred-codec" {
		t.Fatal(p, err)
	}
	profiles[1].Token = profiles[0].Token
	if _, err := chooseProfile(profiles, StreamPolicy{}); err != NoProfile {
		t.Fatal(err)
	}
	if ParseProfiles([]byte("<Profiles>")) != nil || ParseProfiles([]byte(strings.Repeat("<Profiles/>", 257))) != nil || ParseProfiles(make([]byte, 2<<20+1)) != nil {
		t.Fatal("profile limits")
	}
}

func TestPlanVerification(t *testing.T) {
	plan, _ := chooseProfile(testProfiles(), StreamPolicy{Mode: Balanced})
	video := media.Report{Tracks: []media.Track{{Kind: "video", Evidence: media.Decoded}}}
	packets := media.Report{Tracks: []media.Track{{Kind: "video", Evidence: media.Packets}}}
	audio := media.Report{Tracks: []media.Track{{Kind: "audio", Evidence: media.Decoded}}}
	if Check(video) != "" || Check(audio) != AudioOnly || Check(packets) != Undecodable || Check(media.Report{}) != NoVideo {
		t.Fatal("track classification")
	}
	for _, cause := range []error{Rejected, ChangedCertificate, UntrustedCertificate, Blocked, Redirected, NotMJPEG, context.DeadlineExceeded, errors.New("private")} {
		calls := 0
		_, _, err := plan.Verify(t.Context(), func(context.Context, Plan) (media.Report, error) { calls++; return media.Report{}, cause })
		if calls != 1 || err != Diagnose(cause) {
			t.Fatal(calls, err)
		}
	}
	for _, first := range []media.Report{packets, audio, {}} {
		calls := 0
		p, report, err := plan.Verify(t.Context(), func(_ context.Context, p Plan) (media.Report, error) {
			calls++
			if p.ProfileToken() == "base" {
				return video, nil
			}
			return first, nil
		})
		if err != nil || !plan.Alternative() || p.Alternative() || p.Reason != "original-fallback" || calls != 2 || Check(report) != "" {
			t.Fatal(p, calls, err)
		}
	}
	for _, minFPS := range []float64{0, 30} {
		p, _ := chooseProfile(testProfiles(), StreamPolicy{Mode: LivePreview, MinFPS: minFPS})
		calls := 0
		_, _, err := p.Verify(t.Context(), func(context.Context, Plan) (media.Report, error) { calls++; return media.Report{}, NoProfile })
		if err != NoProfile || (minFPS == 0 && calls != 2) || (minFPS > 0 && calls != 1) {
			t.Fatal(calls, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	_, _, err := plan.Verify(ctx, func(context.Context, Plan) (media.Report, error) { cancel(); return video, nil })
	if err != context.Canceled {
		t.Fatal(err)
	}
	if _, err := Resolve(ctx, Request{}); err != context.Canceled {
		t.Fatal(err)
	}
}

func FuzzProfiles(f *testing.F) {
	f.Add([]byte(profilesStart + `<trt:Profiles token="a"/>` + profilesEnd))
	f.Add([]byte(`<Envelope><Profiles>`))
	f.Fuzz(func(t *testing.T, data []byte) {
		profiles := ParseProfiles(data)
		a, e := AdaptivePlan(t.Context(), profiles, Eco)
		if e == nil && (a.ProfileToken() == "" || (a.DetailToken() != "") != a.Alternative() || a.Alternative() && a.ProfileToken() == a.DetailToken()) {
			t.Fatal("invalid adaptive pair")
		}
		p, err := Resolve(t.Context(), Request{Profiles: profiles, Policy: StreamPolicy{Mode: LowCPU}})
		if err == nil && (p.ProfileToken() == "" || p.Endpoint() != "" || len(profiles) > 256) {
			t.Fatal("invalid selection")
		}
	})
}
