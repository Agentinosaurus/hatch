# Hatch

**Discover IP cameras and IoT devices on a local network, check compatibility and connect from Go.**

Hatch runs ONVIF WS-Discovery, mDNS/DNS-SD and SSDP concurrently. A single call groups advertisements by IPv4 address and reports where discovery was incomplete. You choose which device to contact and which capabilities to use.

[Developer guide](docs/guide.md) · [Device APIs](device/README.md) · [Examples](example_test.go) · [Security](SECURITY.md) · [Contributing](CONTRIBUTING.md)

## Quick start

From a Go 1.26+ module, install Hatch with

```sh
go get github.com/agentinosaurus/hatch@latest
```

Run discovery on a network you are authorized to use. This example includes Shelly and Home Assistant advertisements. Set `IncludeIoT` to false for the default camera search.

```go
package main

import (
    "context"
    "fmt"
    "time"

    "github.com/agentinosaurus/hatch"
)

func main() {
    ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
    defer cancel()

    report, err := hatch.Discover(ctx, hatch.Options{IncludeIoT: true})
    if err != nil {
        fmt.Println("Discovery failed", err)
        return
    }
    for _, d := range report.Devices {
        fmt.Printf("%s · %s · %d services\n",
            d.Profile.Class, d.Profile.Compatibility, len(d.Services))
    }
    if report.Truncated || len(report.Issues) > 0 {
        fmt.Println("Some results may be missing. Offer manual setup.")
    }
}
```

Discovery uses service-specific multicast requests. It does not sweep subnets, fetch descriptions, send credentials or open media streams. Each round defaults to 2.2 seconds and respects cancellation. You can restrict the interfaces and protocols with `hatch.Options`.

## From discovery to a working connection

| Goal | API | What you get |
| --- | --- | --- |
| Build a device picker | `hatch.Discover` | Devices, advertised services, compatibility hints and partial results |
| Check a camera model | `hatch.LookupModel` | Protocol support, evidence, known limitations and setup requirements |
| Choose a stream | `hatch.Resolve`, `Plan.Verify` | A connection plan and verification using your media sampler |
| Manage adaptive streaming | `hatch.NewStreamPool` | One baseline feed and a shared, on-demand detail feed |
| Inspect media | `media.Probe` | Separate evidence for listed tracks, received packets and decoded samples |
| Monitor stream quality | `health.Monitor` | Local quality warnings from existing image samples |
| Read native data | `device.Connect`, `device.ReadState` | Selected RTSP tracks, ONVIF events, analytics metadata or sensor readings |

The [camera catalogue](catalog.json) covers 24 product families and 129 model entries and groups. It records vendor sources and separates documented support from family-level estimates. Firmware, recorder channels and hub requirements matter. Check the [evidence levels](docs/guide.md#catalogue-reliability) before offering automatic setup.

## Optional device integrations

- **ONVIF** supports PullPoint events, native analytics metadata, PTZ position and preset reads, and explicitly authorized movement. Profile M labeling requires external confirmation.
- **RTSP and RTSPS** provide video and audio over interleaved TCP, G.711 listening and talkback on compatible devices, and optional in-memory H.264 pre-roll.
- **Shelly Gen2+** exposes selected local sensor and power readings. Switch and light operations require a separate grant.
- **Home Assistant** supports HTTPS reads of a single user-selected sensor or binary sensor.

The core discovery package runs without FFmpeg. The optional `media.Probe` adapter needs an external ffprobe executable. Importing `device` adds the RTSP client. See the [native API guide](device/README.md) for examples, grants and supported formats.

## Trust boundaries

A device can advertise a false identity, address or capability. Ask the user to verify the destination before providing credentials. A local IP address can change owners. Keep credentials, raw device responses and media out of logs. Native metadata and audio may contain information outside a camera's privacy mask.

Read the [security and privacy guide](SECURITY.md) before integrating a device. Please report suspected vulnerabilities privately.

## Development

```sh
go mod verify
go vet ./...
go test ./...
```

The default tests use synthetic data and loopback servers. No camera, microphone, account or access to a physical LAN is required. See [Contributing](CONTRIBUTING.md) for race tests, optional media fixtures and catalogue changes.

## License

Hatch is available under the [Apache License 2.0](LICENSE). See [third-party notices](THIRD_PARTY_NOTICES.txt) for dependency licenses.

Maintained by [Agentinosaurus](https://agentinosaurus.com).
