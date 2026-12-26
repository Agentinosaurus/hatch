package hatch

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"sync"
)

// Class is a probable role. An RTSP service alone leaves the role open.
type Class string

const (
	Camera       Class = "camera"
	Recorder     Class = "recorder"
	MediaServer  Class = "media-server"
	IoTDevice    Class = "iot"
	Unclassified Class = "unknown"
)

// Capability describes what was advertised. Missing evidence is inconclusive.
type Capability string

const LocalRPC Capability = "shelly-rpc"
const AutomationHub Capability = "home-assistant"

const (
	Setup            Capability = "onvif"
	SecureSetup      Capability = "onvif-https"
	Stream           Capability = "rtsp"
	SecureStream     Capability = "rtsps"
	VideoEncoder     Capability = "video-encoder"
	AudioEncoder     Capability = "audio-encoder"
	PanTiltZoom      Capability = "ptz"
	StreamingProfile Capability = "streaming-profile"
	Recording        Capability = "recording"
)

// Likelihood estimates suitability for a consumer using ONVIF setup or
// RTSP(S) input. Even Likely requires a separate connection test.
type Likelihood string

const (
	Likely   Likelihood = "likely"
	Possible Likelihood = "possible"
	Unknown  Likelihood = "unknown"
)

// Profile combines observations made within one round. The manufacturer
// and model are normalized catalogue hints. Unknown fields stay empty.
type Profile struct {
	Class         Class        `json:"class"`
	Manufacturer  string       `json:"manufacturer,omitempty"`
	Model         string       `json:"model,omitempty"`
	Match         MatchBasis   `json:"match,omitempty"`
	Capabilities  []Capability `json:"capabilities"`
	Compatibility Likelihood   `json:"compatibility"`
	Reason        string       `json:"reason"`
	Ambiguous     bool         `json:"ambiguous,omitempty"`
}

// Has reports whether a capability was advertised.
func (p Profile) Has(c Capability) bool { return slices.Contains(p.Capabilities, c) }

// Keep identity inputs separate from display values. Canonical UUIDs only.
// Reject placeholders, MAC-like strings and opaque serial numbers.
func deviceUUID(value string) string {
	raw := strings.ToLower(strings.TrimSpace(value))
	raw = strings.TrimPrefix(strings.TrimPrefix(raw, "urn:"), "uuid:")
	if len(raw) != 36 || raw[8] != '-' || raw[13] != '-' || raw[18] != '-' || raw[23] != '-' {
		return ""
	}
	compact := strings.ReplaceAll(raw, "-", "")
	if len(compact) != 32 || strings.Count(compact, compact[:1]) == 32 {
		return ""
	}
	if _, err := hex.DecodeString(compact); err != nil {
		return ""
	}
	return compact
}

var processKey = sync.OnceValue(func() []byte {
	b := make([]byte, 32)
	rand.Read(b)
	return b
})

func localID(key []byte, uuid string) string {
	if key == nil {
		key = processKey()
	}
	h := hmac.New(sha256.New, key)
	h.Write([]byte("hatch/device/v1\x00" + uuid))
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// Per-response facts contain no raw TXT records or unrecognized scope values.
type facts struct {
	uuid string
	product
	caps     []Capability
	conflict bool
}

func (f *facts) identify(raw string) {
	id := deviceUUID(raw)
	if id == "" {
		return
	}
	if f.uuid != "" && f.uuid != id {
		f.conflict = true
	}
	f.uuid = id
}

func (f *facts) include(p product) {
	if p.brand != "" {
		if f.brand != "" && f.brand != p.brand {
			f.conflict = true
		}
		f.brand = p.brand
	}
	if p.model != "" {
		if f.model != "" && f.model != p.model {
			f.conflict = true
		}
		f.model = p.model
		if f.match == "" || p.match == MatchMetadata {
			f.match = p.match
		}
	}
	if p.role != "" {
		if f.role != "" && f.role != p.role {
			f.conflict = true
		}
		f.role = p.role
	}
}

type observations struct {
	facts
	ids               map[Protocol]string
	capabilities      map[Capability]bool
	cameraDescription bool
}

func (o *observations) add(s sighting) {
	if o.ids == nil {
		o.ids = make(map[Protocol]string)
		o.capabilities = make(map[Capability]bool)
	}
	if id := s.facts.uuid; id != "" {
		if prev := o.ids[s.service.Protocol]; prev != "" && prev != id {
			o.conflict = true
		}
		o.ids[s.service.Protocol] = id
	}
	o.conflict = o.conflict || s.facts.conflict
	o.include(s.facts.product)
	for _, c := range s.facts.caps {
		o.capabilities[c] = true
	}
	switch s.service.Kind {
	case ShellyRPC:
		o.capabilities[LocalRPC] = true
	case HomeAssistant:
		o.capabilities[AutomationHub] = true
	case DeviceService:
		o.capabilities[Setup] = true
		if strings.HasPrefix(s.service.URL, "https://") {
			o.capabilities[SecureSetup] = true
		}
	case RTSP:
		o.capabilities[Stream] = true
	case RTSPS:
		o.capabilities[SecureStream] = true
	case CameraDescription:
		o.cameraDescription = true
	}
}

func (o observations) profile() Profile {
	p := Profile{Class: Unclassified, Capabilities: []Capability{}, Compatibility: Unknown, Reason: "description-only"}
	if o.conflict {
		p.Ambiguous = true
		p.Reason = "conflicting-claims"
		return p
	}
	p.Manufacturer, p.Model, p.Match = o.brand, o.model, o.match
	if o.role != "" {
		p.Class = o.role
	} else if o.cameraDescription {
		p.Class = Camera
	}
	for c := range o.capabilities {
		p.Capabilities = append(p.Capabilities, c)
	}
	slices.Sort(p.Capabilities)
	media := p.Has(Stream) || p.Has(SecureStream)
	switch {
	case (p.Has(LocalRPC) || p.Has(AutomationHub)) && !media && !p.Has(Setup) && p.Class == Unclassified:
		p.Class, p.Reason = IoTDevice, "iot-service"
	case p.Class == MediaServer:
		p.Reason = "media-server"
	case p.Class == Recorder:
		p.Compatibility, p.Reason = Possible, "channel-required"
	case p.Match == MatchLabel:
		p.Compatibility, p.Reason = Possible, "label-only"
	case p.RequiresManualSetup():
		p.Compatibility, p.Reason = Possible, "requirements"
	case p.Has(Setup) && (media || p.Has(VideoEncoder) || p.Has(StreamingProfile)):
		p.Compatibility, p.Reason = Likely, "setup-and-video"
	case p.Has(Setup):
		p.Compatibility, p.Reason = Possible, "setup-only"
	case media:
		p.Compatibility, p.Reason = Possible, "stream-path-required"
	}
	return p
}

func describe(r *Report, groups []observations, key []byte) {
	for i, o := range groups {
		d := &r.Devices[i]
		d.Profile = o.profile()
		if o.conflict || r.Truncated {
			continue
		}
		for _, source := range []Protocol{ONVIF, SSDP, MDNS} {
			if id := o.ids[source]; id != "" {
				d.ID = localID(key, id)
				d.IdentitySource = source
				break
			}
		}
	}
}
