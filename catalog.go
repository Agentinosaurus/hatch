package hatch

import (
	_ "embed"
	"encoding/json"
	"strings"
)

//go:embed catalog.json
var definitions []byte

// Brand is a documented template family. Hardware and firmware can vary.
type Brand struct {
	Slug       string          `json:"slug"`
	Name       string          `json:"name"`
	Aliases    []string        `json:"aliases,omitempty"`
	Stream     string          `json:"stream,omitempty"`
	Sub        string          `json:"sub,omitempty"`
	Port       uint16          `json:"port,omitempty"`
	Reviewed   string          `json:"reviewed"`
	Sources    []string        `json:"sources"`
	Models     []Model         `json:"models"`
	Streams    []StreamVariant `json:"streams,omitempty"`
	ManualOnly bool            `json:"manualOnly,omitempty"`
}

// StreamVariant is an explicit hardware family choice within one brand.
type StreamVariant struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Main  string `json:"main"`
	Sub   string `json:"sub,omitempty"`
}

type Model struct {
	Name          string        `json:"name"`
	Aliases       []string      `json:"aliases,omitempty"`
	Path          string        `json:"path,omitempty"`
	Sub           string        `json:"sub,omitempty"`
	Port          uint16        `json:"port,omitempty"`
	Recorder      bool          `json:"recorder,omitempty"`
	Conditional   bool          `json:"conditional,omitempty"`
	Reviewed      string        `json:"reviewed,omitempty"`
	Compatibility Compatibility `json:"compatibility"`
	Requirements  []Requirement `json:"requirements"`
	Evidence      Evidence      `json:"evidence"`
}

// Catalog returns an independent snapshot. Mutating it cannot change resolution.
func Catalog() []Brand {
	var b []Brand
	if err := json.Unmarshal(definitions, &b); err != nil {
		panic(err)
	}
	return b
}

var families = Catalog()

// Restrict device claims to public product names. In particular never use
// a free-form TXT value, host name, serial number or hardware path as a model.
// Short codes such as C230 are reused across product lines.
type product struct {
	brand, model string
	role         Class
	match        MatchBasis
}

type catalog struct {
	brands map[string]string
	models map[string]product
}

func label(s string) string {
	if len(s) > 96 {
		return ""
	}
	return strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(s, "_", " ")), " "))
}

var products = buildCatalog()

func buildCatalog() catalog {
	c := catalog{brands: map[string]string{}, models: map[string]product{}}
	add := func(brand, aliases, names string, role Class) {
		for _, prefix := range strings.Split(brand+"|"+aliases, "|") {
			if prefix == "" {
				continue
			}
			c.brands[label(prefix)] = brand
			for _, model := range strings.Split(names, "|") {
				if model == "" {
					continue
				}
				p := product{brand: brand, model: model, role: role, match: MatchMetadata}
				c.models[label(prefix+" "+model)] = p
				// Distinctive families can be recognized without a manufacturer.
				for _, family := range []string{"RLC-", "RLN", "DS-2CD", "DS-76", "IP2M-", "IP4M-", "IP8M-"} {
					if strings.HasPrefix(model, family) {
						c.models[label(model)] = p
					}
				}
			}
		}
	}
	for _, b := range families {
		aliases := strings.Join(b.Aliases, "|")
		add(b.Name, aliases, "", Camera)
		for _, m := range b.Models {
			role := Camera
			if m.Recorder {
				role = Recorder
			}
			add(b.Name, aliases, strings.Join(append([]string{m.Name}, m.Aliases...), "|"), role)
		}
	}
	for _, server := range []string{"MediaMTX", "go2rtc", "Live555 Media Server", "VLC media player"} {
		c.models[label(server)] = product{model: server, role: MediaServer}
	}
	return c
}

// Match exact recognized vendor and model claims. A user-assigned label is
// only a fallback when it is a complete catalogue entry.
func recognize(brand, hardware, name string) product {
	vendor := products.brands[label(brand)]
	model := label(hardware)
	if p, ok := products.models[model]; ok {
		// Keep the full hardware claim. facts.include compares it with
		// the independently advertised vendor and marks contradictions.
		return p
	}
	if vendor != "" {
		if p, ok := products.models[label(vendor)+" "+model]; ok {
			return p
		}
	} else if b := products.brands[label(name)]; b != "" {
		// Some ONVIF devices put the brand in the name scope and only
		// the product code in hardware. Require a complete pair.
		if p, ok := products.models[label(b)+" "+model]; ok {
			p.match = MatchLabel
			return p
		}
	}
	if model == "nvr" || model == "dvr" {
		return product{brand: vendor, role: Recorder}
	}
	if p, ok := products.models[label(name)]; ok && (vendor == "" || p.brand == vendor) && (model == "" || label(p.model) == model) {
		p.match = MatchLabel
		return p
	}
	return product{brand: vendor}
}
