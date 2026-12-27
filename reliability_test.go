package hatch

import (
	"bytes"
	"encoding/json"
	"net/url"
	"slices"
	"testing"
	"time"
)

func TestCatalogueEvidence(t *testing.T) {
	var rows []Brand
	d := json.NewDecoder(bytes.NewReader(definitions))
	d.DisallowUnknownFields()
	if err := d.Decode(&rows); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	brandKeys := map[string]string{}
	counts := map[EvidenceLevel]int{}
	manual, automatic := 0, 0
	validURL := func(raw string) {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Port() != "" && u.Port() != "443" {
			t.Errorf("invalid evidence link %q", raw)
		}
	}
	for _, b := range rows {
		if seen[b.Slug] || b.Slug == "" {
			t.Error("duplicate brand", b.Slug)
		}
		seen[b.Slug] = true
		for _, name := range append([]string{b.Name, b.Slug}, b.Aliases...) {
			key := label(name)
			if owner := brandKeys[key]; key == "" || owner != "" && owner != b.Slug {
				t.Error("ambiguous brand", b.Slug, name, owner)
			}
			brandKeys[key] = b.Slug
		}
		if _, err := time.Parse("2 January 2006", b.Reviewed); err != nil {
			t.Error(err)
		}
		for _, u := range b.Sources {
			validURL(u)
		}
		names := map[string]bool{}
		for _, row := range b.Models {
			for _, name := range append([]string{row.Name}, row.Aliases...) {
				key := label(name)
				if key == "" || names[key] {
					t.Error("ambiguous alias", b.Slug, name)
				}
				names[key] = true
				for _, brand := range append([]string{b.Slug, b.Name}, b.Aliases...) {
					m, ok := LookupModel(brand, name)
					if !ok || m.Name != row.Name {
						t.Errorf("%s %s: ambiguous model", brand, name)
					}
				}
			}
			m, _ := LookupModel(b.Slug, row.Name)
			if _, err := time.Parse("2 January 2006", m.Reviewed); err != nil {
				t.Error(err)
			}
			e := m.Evidence
			if len(e.Sources) == 0 || m.Requirements == nil {
				t.Errorf("missing evidence or requirements %s", m.Name)
			}
			for i, u := range e.Sources {
				validURL(u)
				if slices.Contains(e.Sources[:i], u) {
					t.Error("duplicate source", b.Slug, m.Name, u)
				}
			}
			switch e.Level {
			case Inferred, VendorDocumented, CommunityVerified, HardwareVerified:
			default:
				t.Errorf("bad evidence level %q", e.Level)
			}
			if e.HardwareTested != (e.Level == HardwareVerified) || (e.Level == HardwareVerified || e.Level == CommunityVerified) && e.Firmware == "" {
				t.Error("test claims require a firmware version", m.Name)
			}
			counts[e.Level]++
			for _, s := range []Support{m.Compatibility.RTSP, m.Compatibility.ONVIF, m.Compatibility.Continuous} {
				switch s {
				case SupportUnknown, Supported, Conditional, RequiresHub, Limited, Unsupported:
				default:
					t.Error("bad support", m.Name, s)
				}
			}
			for i, r := range m.Requirements {
				if slices.Contains(m.Requirements[:i], r) {
					t.Error("duplicate requirement", b.Slug, m.Name, r)
				}
				switch r {
				case CameraAccount, EnableRTSP, CompatibleFirmware, HubOrNVR, BatterySessionLimit, VerifyChannel, VerifyContinuous, VerifyRecorder, Channel, ProfileNumber, AppSetup, AppAddress:
				case StreamAccessName, GeneratedURI:
					if !m.Conditional || m.Path != "" || m.Sub != "" {
						t.Error("device-specific URI cannot use a preset", m.Name)
					}
				default:
					t.Error("bad requirement", m.Name, r)
				}
			}
			if m.Recorder != slices.Contains(m.Requirements, Channel) || (m.Compatibility.RTSP == RequiresHub) != slices.Contains(m.Requirements, HubOrNVR) {
				t.Error("inconsistent requirements", m.Name)
			}
			if m.Conditional == m.AllowsPreset() || (m.Conditional && (len(m.Requirements) == 0 || m.Compatibility.RTSP == Supported)) {
				t.Error("conditional mismatch", m.Name)
			}
			if m.Conditional {
				manual++
			}
			p := Profile{Manufacturer: b.Name, Model: m.Name, Class: Camera, Match: MatchMetadata, Capabilities: []Capability{Stream}}
			if p.CanPrefill() {
				automatic++
				if m.Recorder || m.Conditional || e.Level == Inferred {
					t.Fatal("unwarranted automatic choice", m.Name)
				}
				if _, err := Resolve(t.Context(), Request{Preset: &Preset{Brand: b.Slug, Model: m.Name, Host: "192.168.3.8", Scheme: "rtsp", Port: 554}}); err != nil {
					t.Fatal("unresolvable automatic choice", m.Name)
				}
			}
			p.Match = MatchLabel
			if p.CanPrefill() {
				t.Fatal("user label accepted", m.Name)
			}
		}
	}
	t.Logf("catalog evidence %v, manual %d, automatic %d", counts, manual, automatic)
	if manual != 37 || automatic != 125 || counts[Inferred] != 23 || counts[VendorDocumented] != 169 || counts[CommunityVerified]+counts[HardwareVerified] != 0 {
		t.Fatal("review changed coverage")
	}
}

func TestModelRequirementsAndEvidence(t *testing.T) {
	for _, tc := range []struct {
		brand, model     string
		onvif            Support
		level            EvidenceLevel
		manual, eligible bool
	}{
		{"Reolink", "D340B", RequiresHub, VendorDocumented, true, false},
		{"Reolink", "D340W", Supported, VendorDocumented, false, true},
		{"Reolink", "E321", RequiresHub, VendorDocumented, true, false},
		{"Reolink", "TrackMix WiFi", Supported, Inferred, false, false},
		{"Reolink", "RLC-820A", SupportUnknown, VendorDocumented, false, true},
		{"Tapo", "C216", Supported, VendorDocumented, false, true},
		{"VIGI", "C230", Supported, VendorDocumented, false, true},
		{"VIGI", "C445", Supported, VendorDocumented, false, true},
		{"Foscam", "FI9803P V4", SupportUnknown, VendorDocumented, false, true},
		{"Foscam", "R4", Supported, Inferred, false, false},
		{"Uniview", "IPC3618LE-ADF40K-G", Supported, VendorDocumented, false, true},
		{"Hanwha", "QND-8020R", Supported, VendorDocumented, false, false},
		{"Axis", "M3085-V", Supported, VendorDocumented, false, true},
		{"Dahua", "IPC-HFW2431S-S-S2", Supported, VendorDocumented, false, true},
		{"Hikvision", "DS-2CD2347G2-LU", Supported, VendorDocumented, false, true},
		{"ANNKE", "C500", Supported, Inferred, false, false},
		{"Honeywell", "HC30W25R3-12V", SupportUnknown, VendorDocumented, true, false},
		{"Pelco", "SMLE1-32V5-4H", Supported, VendorDocumented, true, false},
	} {
		m, ok := LookupModel(tc.brand, tc.model)
		p := Profile{Manufacturer: tc.brand, Model: tc.model, Class: Camera, Match: MatchMetadata, Capabilities: []Capability{Stream}}
		if !ok || m.Compatibility.ONVIF != tc.onvif || m.Evidence.Level != tc.level ||
			p.RequiresManualSetup() != tc.manual || p.CanPrefill() != tc.eligible {
			t.Errorf("%s %s: found=%v, %+v, evidence=%s, manual=%t, prefill=%t", tc.brand, tc.model, ok, m.Compatibility, m.Evidence.Level, p.RequiresManualSetup(), p.CanPrefill())
		}
	}
}

func TestModelLookupIsIndependent(t *testing.T) {
	m, ok := LookupModel("Reolink", "RLN8-410")
	if !ok || m.Name != "NVR" || m.Reviewed == "" {
		t.Fatal(m)
	}
	m.Aliases[0] = "changed"
	m.Evidence.Sources[0] = "changed"
	m.Requirements[0] = "changed"
	next, _ := LookupModel("reolink", "NVR")
	if next.Aliases[0] == "changed" || next.Evidence.Sources[0] == "changed" || next.Requirements[0] == "changed" {
		t.Fatal("lookup mutates catalog")
	}
	if _, ok := LookupModel("Tapo", "C200X"); ok {
		t.Fatal("partial match")
	}
}

func TestClaimSources(t *testing.T) {
	labelOnly := probeClaims(peer, sampleUUID, "name/Tapo_C200", "type/video_encoder")
	metadata := probeClaims(peer, sampleUUID, "manufacturer/Tapo", "hardware/C200")
	for _, rows := range [][]sighting{{labelOnly, metadata}, {metadata, labelOnly}} {
		if p := devices(rows...)[0].Profile; p.Match != MatchMetadata || p.Ambiguous {
			t.Fatal(p)
		}
	}
	if p := devices(labelOnly)[0].Profile; p.Match != MatchLabel || p.Compatibility == Likely {
		t.Fatal(p)
	}
	if p := devices(probeClaims(peer, sampleUUID, "name/Tapo", "hardware/C200"))[0].Profile; p.Match != MatchLabel {
		t.Fatal(p)
	}
	if p := devices(probeClaims(peer, sampleUUID, "hardware/Reolink_E1", "type/video_encoder"))[0].Profile; p.Reason != "requirements" || !p.RequiresManualSetup() || p.Compatibility == Likely {
		t.Fatal(p)
	}
	if p := devices(labelOnly, probeClaims(peer, sampleUUID, "hardware/VIGI_C200", "manufacturer/VIGI"))[0].Profile; !p.Ambiguous || p.Match != "" {
		t.Fatal(p)
	}
	if !dnsClaims([]string{"manufacturer=Tapo", "model=C200", "MODEL=C230"}).conflict {
		t.Fatal("duplicate claims")
	}
	if m := dnsClaims([]string{"product=Tapo C200"}); m.product.match != MatchMetadata {
		t.Fatal(m)
	}
}
