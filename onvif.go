package hatch

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"io"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

const (
	envelopeNS  = "http://www.w3.org/2003/05/soap-envelope"
	addressNS   = "http://schemas.xmlsoap.org/ws/2004/08/addressing"
	discoveryNS = "http://schemas.xmlsoap.org/ws/2005/04/discovery"
)

// Never dereference a reply. Only retain a plain service path on the
// responding IPv4 address. In particular don't propagate signed URLs.
func serviceURL(raw string, peer netip.Addr) string {
	if len(raw) > 512 || strings.ContainsAny(raw, "?#\\") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || (u.Scheme != "http" && u.Scheme != "https") ||
		u.Hostname() != peer.String() || strings.HasSuffix(u.Host, ":") ||
		strings.ContainsAny(u.Path, "\\?#%") || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
		return ""
	}
	if s := u.Port(); s != "" {
		if p, err := strconv.ParseUint(s, 10, 16); err != nil || p == 0 {
			return ""
		}
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == ".." || part == "." {
			return ""
		}
	}
	if len(u.String()) > 512 {
		return ""
	}
	return u.String()
}

func onvifQuery() query {
	var uuid [16]byte
	rand.Read(uuid[:])
	uuid[6] = uuid[6]&15 | 64
	uuid[8] = uuid[8]&63 | 128
	id := hex.EncodeToString(uuid[:])
	id = "uuid:" + id[:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:]
	b := `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="` + envelopeNS + `" xmlns:a="` + addressNS + `" xmlns:d="` + discoveryNS + `" xmlns:dn="http://www.onvif.org/ver10/network/wsdl"><s:Header><a:MessageID>` + id + `</a:MessageID><a:To>urn:schemas-xmlsoap-org:ws:2005:04:discovery</a:To><a:Action>` + discoveryNS + `/Probe</a:Action></s:Header><s:Body><d:Probe><d:Types>dn:NetworkVideoTransmitter</d:Types></d:Probe></s:Body></s:Envelope>`
	return query{destination: netip.MustParseAddrPort("239.255.255.250:3702"), packets: [][]byte{[]byte(b)},
		parse: func(from netip.AddrPort, body []byte) ([]sighting, [][]byte) {
			return parseMatches(body, id, from.Addr()), nil
		}}
}

// Keep only known categorical claims. Vendor-specific extensions are
// optional. Storage support alone does not distinguish an NVR from a camera.
func readScopes(scopes string, f *facts) string {
	var name, brand string
	var models []string
	for _, s := range strings.Fields(scopes) {
		raw, ok := strings.CutPrefix(s, "onvif://www.onvif.org/")
		if !ok {
			continue
		}
		group, encoded, ok := strings.Cut(raw, "/")
		if !ok || len(encoded) > 384 {
			continue
		}
		part, err := url.PathUnescape(encoded)
		if err != nil {
			continue
		}
		switch strings.ToLower(group) {
		case "name":
			if name == "" {
				name = cleanName(part)
			}
		case "manufacturer", "vendor":
			if b := products.brands[label(part)]; b != "" {
				f.include(product{brand: b})
				brand = b
			}
		case "hardware", "model":
			if len(models) < 8 {
				models = append(models, part)
			}
		case "profile":
			switch strings.ToLower(part) {
			case "streaming", "s", "t":
				f.caps = append(f.caps, StreamingProfile)
			case "g":
				f.caps = append(f.caps, Recording)
			}
		case "type":
			switch strings.ToLower(part) {
			case "video_encoder":
				f.caps = append(f.caps, VideoEncoder)
			case "audio_encoder":
				f.caps = append(f.caps, AudioEncoder)
			case "ptz":
				f.caps = append(f.caps, PanTiltZoom)
			case "camera", "network_video_camera":
				f.include(product{role: Camera})
			case "nvr", "network_video_recorder":
				f.include(product{role: Recorder})
			case "network_video_storage", "recording":
				f.caps = append(f.caps, Recording)
			}
		}
	}
	if len(models) == 0 {
		f.include(recognize(brand, "", name))
	}
	for _, m := range models {
		f.include(recognize(brand, m, name))
	}
	return name
}

// Parse each ProbeMatch separately. Limit nesting and reject directives,
// broken trailing XML and cross-round responses before returning any result.
func parseMatches(data []byte, id string, peer netip.Addr) []sighting {
	if len(data) > maxPacket || id == "" {
		return nil
	}
	d := xml.NewDecoder(bytes.NewReader(data))
	var path []xml.Name
	var text strings.Builder
	var related, scope, addresses string
	var metadata facts
	var result []sighting
	var root, body, header bool
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil
		}
		switch v := tok.(type) {
		case xml.Directive:
			return nil
		case xml.StartElement:
			if len(path) >= 20 {
				return nil
			}
			path = append(path, v.Name)
			text.Reset()
			switch len(path) {
			case 1:
				if root || v.Name != (xml.Name{Space: envelopeNS, Local: "Envelope"}) {
					return nil
				}
				root = true
			case 2:
				if v.Name.Space != envelopeNS {
					return nil
				}
				switch v.Name.Local {
				case "Header":
					if header || body {
						return nil
					}
					header = true
				case "Body":
					if body {
						return nil
					}
					body = true
				default:
					return nil
				}
			case 3:
				if path[1].Local == "Body" && v.Name != (xml.Name{Space: discoveryNS, Local: "ProbeMatches"}) {
					return nil
				}
			case 4:
				if path[1].Local == "Body" {
					if v.Name != (xml.Name{Space: discoveryNS, Local: "ProbeMatch"}) {
						return nil
					}
					scope, addresses = "", ""
					metadata = facts{}
				}
			}
		case xml.CharData:
			if len(path) == 0 && len(bytes.TrimSpace(v)) != 0 {
				return nil
			}
			text.Write(v)
		case xml.EndElement:
			if len(path) == 3 && path[1].Local == "Header" && v.Name == (xml.Name{Space: addressNS, Local: "RelatesTo"}) {
				if related != "" {
					return nil
				}
				related = strings.TrimSpace(text.String())
			}
			if len(path) == 6 && path[1].Local == "Body" && path[4] == (xml.Name{Space: addressNS, Local: "EndpointReference"}) && v.Name == (xml.Name{Space: addressNS, Local: "Address"}) {
				raw := strings.ToLower(strings.TrimSpace(text.String()))
				if strings.HasPrefix(raw, "urn:uuid:") || strings.HasPrefix(raw, "uuid:") {
					metadata.identify(raw)
				}
			}
			if len(path) == 5 && path[1].Local == "Body" && v.Name.Space == discoveryNS {
				switch v.Name.Local {
				case "Scopes":
					scope = text.String()
				case "XAddrs":
					addresses = text.String()
				}
			}
			if len(path) == 4 && path[1].Local == "Body" {
				name := readScopes(scope, &metadata)
				if deviceUUID(name) != "" {
					name = ""
				}
				for _, a := range strings.Fields(addresses) {
					if u := serviceURL(a, peer); u != "" {
						result = append(result, sighting{addr: peer, name: name, service: Service{ONVIF, DeviceService, u}, facts: metadata})
						if len(result) > 32 {
							return nil
						}
					}
				}
			}
			path = path[:len(path)-1]
			text.Reset()
		}
	}
	if related != id || !body {
		return nil
	}
	return result
}
