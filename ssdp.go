package hatch

import (
	"bytes"
	"net/netip"
	"strings"
)

const cameraURN = "urn:schemas-upnp-org:device:DigitalSecurityCamera:1"
const serverURN = "urn:schemas-upnp-org:device:MediaServer:1"

func ssdpQuery(withDNS bool) query {
	const prefix = "M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\nST: "
	packets := [][]byte{[]byte(prefix + cameraURN + "\r\n\r\n")}
	if withDNS {
		packets = append(packets, []byte(prefix+serverURN+"\r\n\r\n"))
	}
	return query{destination: netip.MustParseAddrPort("239.255.255.250:1900"), packets: packets, parse: parseSSDP}
}

func parseSSDP(from netip.AddrPort, data []byte) ([]sighting, [][]byte) {
	if len(data) > 8192 || !bytes.HasSuffix(data, []byte("\r\n\r\n")) || bytes.IndexByte(data, 0) >= 0 {
		return nil, nil
	}
	lines := strings.Split(string(data[:len(data)-4]), "\r\n")
	if len(lines) > 64 || !strings.EqualFold(lines[0], "HTTP/1.1 200 OK") {
		return nil, nil
	}
	values := map[string]string{}
	for _, line := range lines[1:] {
		key, v, ok := strings.Cut(line, ":")
		if !ok || key == "" || strings.TrimSpace(key) != key || strings.ContainsAny(line, "\r\n") {
			return nil, nil
		}
		key = strings.ToLower(key)
		if key != "st" && key != "location" && key != "usn" {
			continue
		}
		if _, ok := values[key]; ok {
			return nil, nil
		}
		values[key] = strings.TrimSpace(v)
	}
	uid, kind, ok := strings.Cut(values["usn"], "::")
	if !ok || !strings.HasPrefix(uid, "uuid:") || len(uid) <= 5 || (kind != cameraURN && kind != serverURN) || values["st"] != kind {
		return nil, nil
	}
	peer := from.Addr()
	u := serviceURL(values["location"], peer)
	if u == "" {
		return nil, nil
	}
	s := sighting{addr: peer, service: Service{SSDP, CameraDescription, u}, facts: facts{uuid: deviceUUID(uid)}}
	if kind == serverURN {
		s.service.Kind = ServerDescription
		s.facts.role = MediaServer
	}
	return []sighting{s}, nil
}
