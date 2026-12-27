package hatch

import (
	"bytes"
	"encoding/xml"
	"io"
	"slices"
)

const (
	mediaNS         = "http://www.onvif.org/ver10/media/wsdl"
	schemaNS        = "http://www.onvif.org/ver10/schema"
	maxProfileDepth = 48
)

// encoding/xml merges repeated structures and keeps the last scalar value.
// Check singleton fields on the paths we actually use. Vendor extensions and
// unrelated repeated fields (such as multicast settings) are left alone.
var profileChildren = map[string][]string{
	"Profiles":                  {"VideoSourceConfiguration", "VideoEncoderConfiguration"},
	"VideoSourceConfiguration":  {"SourceToken", "Bounds", "Extension"},
	"Extension":                 {"Rotate"},
	"Rotate":                    {"Mode", "Degree"},
	"VideoEncoderConfiguration": {"Encoding", "Resolution", "RateControl"},
	"Resolution":                {"Width", "Height"},
	"RateControl":               {"FrameRateLimit", "EncodingInterval", "BitrateLimit"},
}

type profileFields struct {
	children []string
	seen     uint16
}

// profileTokens also bounds the elements traversed by DecodeElement and
// Skip. The inner decoder has already resolved namespace declarations.
type profileTokens struct {
	reader       *xml.Decoder
	depth, count int
	fields       [maxProfileDepth + 1]profileFields
}

func (p *profileTokens) Token() (xml.Token, error) {
	t, err := p.reader.Token()
	if err != nil {
		return nil, err
	}
	p.count++
	if p.count > 200000 {
		return nil, NoProfile
	}
	switch v := t.(type) {
	case xml.Directive:
		return nil, NoProfile
	case xml.StartElement:
		p.depth++
		if p.depth > maxProfileDepth || len(v.Attr) > 128 {
			return nil, NoProfile
		}
		p.fields[p.depth] = profileFields{}
		parent := &p.fields[p.depth-1]
		if v.Name.Space == schemaNS && len(parent.children) != 0 {
			if i := slices.Index(parent.children, v.Name.Local); i >= 0 {
				if parent.seen&(1<<i) != 0 {
					return nil, NoProfile
				}
				parent.seen |= 1 << i
				p.fields[p.depth].children = profileChildren[v.Name.Local]
			}
		}
		// encoding/xml matches attributes by local name when the struct
		// tag has no namespace. ONVIF's token and bounds are unqualified.
		v.Attr = slices.DeleteFunc(v.Attr, func(a xml.Attr) bool {
			return a.Name.Space != "" || a.Name.Local == "xmlns"
		})
		for i, a := range v.Attr {
			for _, b := range v.Attr[:i] {
				if a.Name == b.Name {
					return nil, NoProfile
				}
			}
		}
		return v, nil
	case xml.EndElement:
		p.depth--
	}
	return t, nil
}

// ParseProfiles reads one ONVIF Media GetProfilesResponse, either as a
// SOAP 1.2 message or as an already extracted, namespace-qualified response.
// Malformed, ambiguous or excessive responses yield no candidates.
func ParseProfiles(data []byte) []StreamProfile {
	if len(data) > 2<<20 {
		return nil
	}
	tokens := &profileTokens{reader: xml.NewDecoder(bytes.NewReader(data))}
	d := xml.NewTokenDecoder(tokens)
	var profiles []StreamProfile
	var root, header, body, response bool
	var parent xml.Name
	envelope := xml.Name{Space: envelopeNS, Local: "Envelope"}
	soapBody := xml.Name{Space: envelopeNS, Local: "Body"}
	getProfiles := xml.Name{Space: mediaNS, Local: "GetProfilesResponse"}
	for {
		t, err := d.Token()
		if err == io.EOF && response && parent == (xml.Name{}) {
			return profiles
		}
		if err != nil {
			return nil
		}
		switch v := t.(type) {
		case xml.CharData:
			if len(bytes.TrimSpace(v)) != 0 {
				return nil
			}
		case xml.StartElement:
			switch parent {
			case xml.Name{}:
				if root || v.Name != envelope && v.Name != getProfiles {
					return nil
				}
				root = true
				response = v.Name == getProfiles
			case envelope:
				if v.Name == (xml.Name{Space: envelopeNS, Local: "Header"}) && !body && !header {
					header = true
					if d.Skip() != nil {
						return nil
					}
					continue
				}
				if v.Name != soapBody || body {
					return nil
				}
				body = true
			case soapBody:
				if response || v.Name != getProfiles {
					return nil
				}
				response = true
			case getProfiles:
				if v.Name != (xml.Name{Space: mediaNS, Local: "Profiles"}) {
					if d.Skip() != nil {
						return nil
					}
					continue
				}
				var profile StreamProfile
				tokens.fields[tokens.depth].children = profileChildren["Profiles"]
				if len(profiles) >= 256 || d.DecodeElement(&profile, &v) != nil {
					return nil
				}
				profiles = append(profiles, profile)
				continue
			}
			parent = v.Name
		case xml.EndElement:
			switch v.Name {
			case getProfiles:
				if body {
					parent = soapBody
					continue
				}
			case soapBody:
				parent = envelope
				continue
			}
			parent = xml.Name{}
		}
	}
}
