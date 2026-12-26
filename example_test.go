package hatch_test

import (
	"context"
	"fmt"
	"time"

	"github.com/agentinosaurus/hatch"
	"github.com/agentinosaurus/hatch/media"
)

func ExampleLookupModel() {
	m, ok := hatch.LookupModel("Reolink", "E1")
	if !ok {
		return
	}
	fmt.Println(m.Compatibility.RTSP, m.AllowsPreset(), m.Evidence.Level)
	// Output: requires_hub false vendor_documented
}

func ExampleResolve() {
	ctx := context.Background()
	plan, err := hatch.Resolve(ctx, hatch.Request{Preset: &hatch.Preset{
		Brand: "reolink", Model: "NVR", Channel: 3,
		Host: "192.168.3.8", Scheme: "rtsps", Port: 8322,
	}})
	if err != nil {
		fmt.Println(hatch.Diagnose(err))
		return
	}
	// A synthetic decoder keeps this example offline.
	sample := func(ctx context.Context, p hatch.Plan) (media.Report, error) {
		if p.Endpoint() != "rtsps://192.168.3.8:8322/Preview_03_main" {
			return media.Report{}, hatch.Blocked
		}
		return media.Report{Tracks: []media.Track{{Kind: "video", Evidence: media.Decoded}}}, nil
	}
	chosen, report, err := plan.Verify(ctx, sample)
	if err != nil {
		fmt.Println(hatch.Diagnose(err))
		return
	}
	fmt.Println(chosen.Method, chosen.Reason, report.HasDecoded("video"))
	// Output: catalog documented true
}

func ExampleDiscover() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	report, err := hatch.Discover(ctx, hatch.Options{})
	if err != nil {
		fmt.Println("Discovery failed", err)
		return
	}
	if len(report.Issues) > 0 || report.Truncated {
		fmt.Println("Partial discovery. Offer manual setup.")
	}
	for _, device := range report.Devices {
		p := device.Profile
		if p.Ambiguous {
			fmt.Println("Verify the device manually.")
			continue
		}
		fmt.Println(p.Class, p.Compatibility, p.Reason)
		if p.Has(hatch.PanTiltZoom) {
			fmt.Println("PTZ advertised")
		}
		for _, service := range device.Services {
			// Display untrusted labels and addresses as plain text in a local
			// picker. Do not fetch a URL or supply credentials on discovery.
			fmt.Println(service.Protocol, service.Kind)
		}
	}
}
