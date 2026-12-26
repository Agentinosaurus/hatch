package hatch

// MovedDevice suggests one candidate after an address change. Supply a
// previously selected device and a new report from the same identity scope.
// Never copy credentials or connect on this result. A peer can imitate all
// of these claims. Verify the destination independently before reconnecting.
func (r Report) MovedDevice(previous Device) (Device, bool) {
	if !previous.Recoverable() || r.Truncated || len(r.Issues) > 0 {
		return Device{}, false
	}
	var match Device
	for _, d := range r.Devices {
		if d.ID != previous.ID {
			continue
		}
		if match.ID != "" || !d.Recoverable() || d.Address == previous.Address || previous.IdentitySource != d.IdentitySource || !consistent(previous.Profile, d.Profile) {
			return Device{}, false
		}
		match = d
	}
	if match.ID == "" {
		return Device{}, false
	}
	return match, true
}

// Recoverable reports whether the device has a usable local correlation hint.
func (d Device) Recoverable() bool {
	if d.ID == "" || d.Profile.Ambiguous || d.Profile.Class == MediaServer || !d.Address.Is4() || !d.Address.IsPrivate() {
		return false
	}
	switch d.IdentitySource {
	case ONVIF, MDNS, SSDP:
		return true
	}
	return false
}

func consistent(a, b Profile) bool {
	if a.Class != "" && b.Class != "" && a.Class != Unclassified && b.Class != Unclassified && a.Class != b.Class {
		return false
	}
	if a.Manufacturer != "" && b.Manufacturer != "" && a.Manufacturer != b.Manufacturer {
		return false
	}
	return a.Model == "" || b.Model == "" || a.Model == b.Model
}
