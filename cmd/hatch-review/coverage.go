package main

import "github.com/agentinosaurus/hatch"

// Counts are model entries, including groups. Eligibility assumes the device
// actually advertises a stream and matching metadata after user selection.
type counts struct {
	Entries       int                         `json:"entries"`
	Evidence      map[hatch.EvidenceLevel]int `json:"evidence"`
	RTSP          map[hatch.Support]int       `json:"rtsp"`
	ONVIF         map[hatch.Support]int       `json:"onvif"`
	Manual        int                         `json:"manualOnly"`
	Recorders     int                         `json:"recorders"`
	Prefill       int                         `json:"prefillEligible"`
	HardwareTests int                         `json:"hardwareTested"`
}

func newCounts() counts {
	return counts{
		Evidence: make(map[hatch.EvidenceLevel]int),
		RTSP:     make(map[hatch.Support]int),
		ONVIF:    make(map[hatch.Support]int),
	}
}

func (c *counts) add(b hatch.Brand, m hatch.Model) {
	c.Entries++
	c.Evidence[m.Evidence.Level]++
	c.RTSP[m.Compatibility.RTSP]++
	c.ONVIF[m.Compatibility.ONVIF]++
	if b.ManualOnly || !m.AllowsPreset() {
		c.Manual++
	}
	if m.Recorder {
		c.Recorders++
	}
	if m.Evidence.HardwareTested {
		c.HardwareTests++
	}
	p := hatch.Profile{Manufacturer: b.Name, Model: m.Name, Class: hatch.Camera, Match: hatch.MatchMetadata, Capabilities: []hatch.Capability{hatch.Stream}}
	if p.CanPrefill() {
		c.Prefill++
	}
}

type report struct {
	Total      counts            `json:"total"`
	Brands     map[string]counts `json:"brands"`
	References int               `json:"uniqueReferences"`
}

func coverage() report {
	r := report{Total: newCounts(), Brands: make(map[string]counts)}
	refs := make(map[string]struct{})
	include := func(urls []string) {
		for _, raw := range urls {
			refs[raw] = struct{}{}
		}
	}
	for _, b := range hatch.Catalog() {
		byBrand := newCounts()
		include(b.Sources)
		for _, m := range b.Models {
			byBrand.add(b, m)
			r.Total.add(b, m)
			include(m.Evidence.Sources)
		}
		r.Brands[b.Slug] = byBrand
	}
	r.References = len(refs)
	return r
}
