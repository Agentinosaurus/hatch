package hatch

import (
	"net/netip"
	"testing"
)

func TestMovedDevice(t *testing.T) {
	old := Device{Address: netip.MustParseAddr("192.168.3.8"), ID: "opaque", IdentitySource: ONVIF, Profile: Profile{Class: Camera, Manufacturer: "Reolink", Model: "E1"}}
	next := old
	next.Address = old.Address.Next()
	r := Report{Devices: []Device{next}}
	if d, ok := r.MovedDevice(old); !ok || d.Address != next.Address {
		t.Fatal("missing move")
	}
	for _, edit := range []func(*Device){
		func(d *Device) { d.Address = old.Address }, func(d *Device) { d.Address = netip.MustParseAddr("127.0.0.1") },
		func(d *Device) { d.ID = "" }, func(d *Device) { d.ID = "different" }, func(d *Device) { d.IdentitySource = MDNS },
		func(d *Device) { d.Profile.Class = Recorder }, func(d *Device) { d.Profile.Manufacturer = "other" },
		func(d *Device) { d.Profile.Ambiguous = true }, func(d *Device) { d.Profile.Model = "other" },
	} {
		d := next
		edit(&d)
		if _, ok := (Report{Devices: []Device{d}}).MovedDevice(old); ok {
			t.Fatal("ambiguous candidate", d)
		}
	}
	for _, bad := range []Report{{Truncated: true, Devices: r.Devices}, {Issues: []Issue{{Code: "receive"}}, Devices: r.Devices}, {Devices: []Device{next, next}}, {Devices: []Device{next, old}}, {}} {
		if _, ok := bad.MovedDevice(old); ok {
			t.Fatal("incomplete or conflicting report")
		}
	}
}
