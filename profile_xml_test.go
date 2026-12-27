package hatch

import (
	"strings"
	"testing"
)

const profilesStart = `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:trt="http://www.onvif.org/ver10/media/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema"><s:Body><trt:GetProfilesResponse>`
const profilesEnd = `</trt:GetProfilesResponse></s:Body></s:Envelope>`

func TestProfileScope(t *testing.T) {
	const profile = `<trt:Profiles token="camera" xmlns:v="urn:vendor" v:token="other">
	<v:VideoSourceConfiguration><tt:SourceToken>foreign</tt:SourceToken></v:VideoSourceConfiguration>
	<tt:VideoSourceConfiguration><tt:SourceToken>sensor</tt:SourceToken>
	<tt:Bounds width="1920" v:width="100" height="1080"/></tt:VideoSourceConfiguration></trt:Profiles>`
	const extra = `<v:Profiles xmlns:v="urn:vendor" token="other"/><trt:Extension><trt:Profiles token="nested"/></trt:Extension>`
	withHeader := strings.Replace(profilesStart, "<s:Body>", `<s:Header><trt:Profiles token="header"/></s:Header><s:Body>`, 1)
	for _, xml := range []string{
		withHeader + extra + profile + profilesEnd,
		`<trt:GetProfilesResponse xmlns:trt="` + mediaNS + `" xmlns:tt="http://www.onvif.org/ver10/schema">` + profile + `</trt:GetProfilesResponse>`,
	} {
		p := ParseProfiles([]byte(xml))
		if len(p) != 1 || p[0].Token != "camera" || p[0].Source.Token != "sensor" || p[0].Source.Bounds.Width != 1920 {
			t.Fatal("profile outside the media response or in a vendor namespace")
		}
	}
	ok := profilesStart + profile + profilesEnd
	for _, bad := range []string{
		ok + ok, ok + "trailing", "<!DOCTYPE a>" + ok,
		strings.Replace(ok, mediaNS, "urn:other", 1),
		strings.Replace(ok, envelopeNS, "urn:other", 1),
		strings.Replace(ok, "<s:Body>", "<s:Body/><s:Body>", 1),
		strings.Replace(ok, "</s:Body>", "<s:Fault/></s:Body>", 1),
		strings.Replace(ok, `v:token=`, `token=`, 1),
		strings.Replace(ok, "sensor</tt:SourceToken>", "other</tt:SourceToken><tt:SourceToken>sensor</tt:SourceToken>", 1),
		strings.Replace(ok, "</tt:VideoSourceConfiguration>", `<tt:Bounds x="50"/></tt:VideoSourceConfiguration>`, 1),
		strings.Replace(ok, "</tt:VideoSourceConfiguration>", "</tt:VideoSourceConfiguration><tt:VideoSourceConfiguration/>", 1),
		strings.Replace(ok, "</tt:VideoSourceConfiguration>", "<tt:Extension><tt:Rotate><tt:Mode>AUTO</tt:Mode><tt:Mode>OFF</tt:Mode></tt:Rotate></tt:Extension></tt:VideoSourceConfiguration>", 1),
		strings.Replace(ok, "</trt:Profiles>", "<tt:VideoEncoderConfiguration><tt:Resolution/><tt:Resolution/></tt:VideoEncoderConfiguration></trt:Profiles>", 1),
		profilesStart + strings.Repeat(profile, 257) + profilesEnd,
		profilesStart + profile + strings.Repeat("<x>", 50) + strings.Repeat("</x>", 50) + profilesEnd,
	} {
		if len(ParseProfiles([]byte(bad))) != 0 {
			t.Fatal("accepted invalid GetProfiles response")
		}
	}
}

func TestProfileFieldScope(t *testing.T) {
	raw := profilesStart + `<trt:Profiles token="a">
	<tt:VideoSourceConfiguration><tt:SourceToken>camera</tt:SourceToken>
	<tt:Extension><tt:Rotate><tt:Mode>OFF</tt:Mode></tt:Rotate>
	<tt:Extension><tt:Rotate/><tt:Rotate/></tt:Extension></tt:Extension>
	</tt:VideoSourceConfiguration></trt:Profiles>
	<trt:Profiles token="b"><tt:VideoSourceConfiguration><tt:SourceToken>camera</tt:SourceToken>
	</tt:VideoSourceConfiguration></trt:Profiles>` + profilesEnd
	if profiles := ParseProfiles([]byte(raw)); len(profiles) != 2 || profiles[0].Source.Rotate.Mode != "OFF" || profiles[1].Source.Rotate.Mode != "" {
		t.Fatal("extension or neighboring profile changed a selected field")
	}
}

func TestViewAlignment(t *testing.T) {
	profile := func(token, mode, rotation, width, height string) string {
		return `<trt:Profiles token="` + token + `"><tt:VideoSourceConfiguration ViewMode="` + mode + `"><tt:SourceToken>one</tt:SourceToken>
		<tt:Bounds x="0" y="0" width="3840" height="2160"/><tt:Extension>` + rotation + `</tt:Extension></tt:VideoSourceConfiguration>
		<tt:VideoEncoderConfiguration><tt:Encoding>H264</tt:Encoding><tt:Resolution><tt:Width>` + width + `</tt:Width><tt:Height>` + height + `</tt:Height></tt:Resolution>
		<tt:RateControl><tt:FrameRateLimit>25</tt:FrameRateLimit></tt:RateControl></tt:VideoEncoderConfiguration></trt:Profiles>`
	}
	const rotated = `<tt:Rotate><tt:Mode>ON</tt:Mode><tt:Degree>180</tt:Degree></tt:Rotate>`
	const auto = `<tt:Rotate><tt:Mode>AUTO</tt:Mode></tt:Rotate>`
	const invalid = `<tt:Rotate/>`
	for _, tc := range []struct {
		name, main, secondary, view string
		match                       bool
	}{
		{"fixed", rotated, rotated, "tt:Fisheye", true},
		{"different angle", rotated, strings.Replace(rotated, "180", "0", 1), "tt:Fisheye", false},
		{"projection", rotated, rotated, "tt:360Panorama", false},
		{"unknown", rotated, "", "tt:Fisheye", false},
		{"automatic", auto, auto, "tt:Fisheye", false},
		{"empty", invalid, invalid, "tt:Fisheye", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := profilesStart + profile("main", "tt:Fisheye", tc.main, "3840", "2160") +
				profile("sub", tc.view, tc.secondary, "1280", "720") + profilesEnd
			ps := ParseProfiles([]byte(data))
			a, err := AdaptivePlan(t.Context(), ps, Eco)
			s, e := Resolve(t.Context(), Request{Profiles: ps, Policy: StreamPolicy{Mode: LowCPU}})
			if err != nil || e != nil || a.Alternative() != tc.match || s.Alternative() != tc.match || (a.DetailToken() != "") != tc.match {
				t.Fatal(a, err, s, e)
			}
		})
	}
}
