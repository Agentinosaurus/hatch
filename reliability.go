package hatch

import "slices"

// MatchBasis describes the source of a device claim. Neither kind authenticates
// the peer. Empty means the model is unknown or the claims conflict.
type MatchBasis string

const (
	MatchLabel    MatchBasis = "label"
	MatchMetadata MatchBasis = "metadata"
)

// Support describes the documented feature, independent of discovery and
// the result of a short stream sample.
type Support string

const (
	SupportUnknown Support = "unknown"
	Supported      Support = "supported"
	Conditional    Support = "conditional"
	RequiresHub    Support = "requires_hub"
	Limited        Support = "limited"
	Unsupported    Support = "unsupported"
)

type Compatibility struct {
	RTSP       Support `json:"rtsp"`
	ONVIF      Support `json:"onvif"`
	Continuous Support `json:"continuous"`
}

// Requirement values are stable keys for localizable setup guidance.
type Requirement string

const (
	CameraAccount       Requirement = "camera_account"
	EnableRTSP          Requirement = "enable_rtsp"
	CompatibleFirmware  Requirement = "compatible_firmware"
	HubOrNVR            Requirement = "hub_or_nvr"
	BatterySessionLimit Requirement = "battery_session_limit"
	VerifyChannel       Requirement = "verify_channel"
	VerifyContinuous    Requirement = "verify_continuous"
	VerifyRecorder      Requirement = "verify_recorder"
	Channel             Requirement = "channel"
	ProfileNumber       Requirement = "profile_number"
	AppSetup            Requirement = "app_setup"
	AppAddress          Requirement = "app_address"
	StreamAccessName    Requirement = "stream_access_name"
	GeneratedURI        Requirement = "generated_uri"
)

type EvidenceLevel string

const (
	Inferred          EvidenceLevel = "inferred"
	VendorDocumented  EvidenceLevel = "vendor_documented"
	CommunityVerified EvidenceLevel = "community_verified"
	HardwareVerified  EvidenceLevel = "hardware_verified"
)

// Evidence concerns the particular catalogue entry. HardwareTested denotes a
// maintainer's physical test of the listed firmware. No network I/O occurs.
type Evidence struct {
	Level          EvidenceLevel `json:"level"`
	HardwareTested bool          `json:"hardwareTested"`
	Firmware       string        `json:"firmware,omitempty"`
	Sources        []string      `json:"sources"`
}

// AllowsPreset permits an explicitly selected template. An inferred family
// template requires an explicit choice even when a model name matches.
func (m Model) AllowsPreset() bool {
	if m.Conditional {
		return false
	}
	switch m.Compatibility.RTSP {
	case Supported:
		return true
	case SupportUnknown:
		return m.Evidence.Level == Inferred
	}
	return false
}

func (m Model) documented() bool {
	switch m.Evidence.Level {
	case VendorDocumented, CommunityVerified, HardwareVerified:
		return true
	}
	return false
}

type catalogKey struct{ brand, model string }
type entry struct {
	brand *Brand
	model *Model
}

var modelIndex = func() map[catalogKey]entry {
	index := make(map[catalogKey]entry)
	for i := range families {
		b := &families[i]
		for j := range b.Models {
			m := &b.Models[j]
			for _, brand := range append([]string{b.Slug, b.Name}, b.Aliases...) {
				for _, model := range append([]string{m.Name}, m.Aliases...) {
					index[catalogKey{label(brand), label(model)}] = entry{b, m}
				}
			}
		}
	}
	return index
}()

func lookup(brand, model string) entry { return modelIndex[catalogKey{label(brand), label(model)}] }

// LookupModel accepts exact product names and known aliases. Results include
// the effective review date and independent copies of all slices.
func LookupModel(brand, model string) (Model, bool) {
	e := lookup(brand, model)
	if e.model == nil {
		return Model{}, false
	}
	m := *e.model
	m.Aliases = slices.Clone(m.Aliases)
	m.Requirements = slices.Clone(m.Requirements)
	m.Evidence.Sources = slices.Clone(m.Evidence.Sources)
	if m.Reviewed == "" {
		m.Reviewed = e.brand.Reviewed
	}
	return m, true
}

// RequiresManualSetup flags a known limitation. Unknown products can still
// expose an ONVIF service independently of the catalogue.
func (p Profile) RequiresManualSetup() bool {
	e := lookup(p.Manufacturer, p.Model)
	return e.model != nil && (e.brand.ManualOnly || !e.model.AllowsPreset())
}

// CanPrefill permits presenting an address after the user picks a device.
// Also check address changes, selected host, transport and port in the host.
func (p Profile) CanPrefill() bool {
	if p.Ambiguous || p.Class != Camera || p.Match != MatchMetadata || !p.Has(Stream) && !p.Has(SecureStream) {
		return false
	}
	e := lookup(p.Manufacturer, p.Model)
	m := e.model
	return m != nil && !e.brand.ManualOnly && !m.Recorder && m.AllowsPreset() &&
		m.Compatibility.RTSP == Supported && m.documented() && !slices.Contains(m.Requirements, ProfileNumber) &&
		(m.Path != "" || e.brand.Stream != "")
}
