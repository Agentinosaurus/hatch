# Hatch

**Discover IP cameras and IoT devices, check compatibility, and connect from Go.**

Hatch combines ONVIF WS-Discovery, mDNS/DNS-SD and SSDP in one call. If a camera advertises several services at the same IP address, your app gets one entry for its device picker. Already know the model or endpoint? You can skip discovery, look up streaming requirements offline or connect directly to a selected device.

[Developer guide](docs/guide.md) · [Network scope](#network-scope) · [Device APIs](device/README.md) · [Examples](example_test.go) · [Security](SECURITY.md) · [Contributing](CONTRIBUTING.md)

## Quick start

Install Hatch in a module using **Go 1.26 or later**.

```sh
go get github.com/agentinosaurus/hatch@latest
```

### Check a camera model offline

Does a camera expose RTSP directly or does it need a hub? Save this example as `main.go` and run `go run main.go`. It uses the bundled [camera catalogue](catalog.json), so you can try it without a camera.

```go
package main

import (
	"fmt"

	"github.com/agentinosaurus/hatch"
)

func main() {
	for _, name := range []string{"E1", "E1 Pro"} {
		model, ok := hatch.LookupModel("Reolink", name)
		if !ok {
			fmt.Println(name, "unknown model")
			continue
		}
		fmt.Println(name, model.Compatibility.RTSP)
	}
}
```

```text
E1 requires_hub
E1 Pro supported
```

The catalogue covers 24 product families and 192 model entries and groups. It records vendor sources and distinguishes documented support from family-level estimates. Firmware and hardware revisions can affect actual support. Check the [evidence levels](docs/guide.md#catalogue-reliability) before offering automatic setup.

### Discover devices

Replace `main.go` with this example and run it on a network where you have permission to discover devices. The `IncludeIoT` option adds DNS-SD queries for Shelly and Home Assistant. Use `hatch.Options{}` for the default camera search.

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
		fmt.Println(d.Profile.Class, d.Profile.Compatibility)
		for _, service := range d.Services {
			fmt.Println("  ", service.Protocol, service.Kind)
		}
	}
	if report.Truncated || len(report.Issues) > 0 {
		fmt.Println("Some results may be missing. Offer manual setup.")
	}
}
```

Hatch sends the multicast queries in parallel. Each round defaults to 2.2 seconds and respects cancellation. You can restrict interfaces and protocols with `hatch.Options`. Discovery never sweeps a subnet, sends credentials or opens a stream.

## Network scope

**Discovery is local. Connections can cross subnets.** For example, a camera at a second site can be reachable over a VPN even when it never appears in discovery.

| Operation | Network scope |
| --- | --- |
| `hatch.Discover` | Accepts replies from private IPv4 addresses on the local subnet of each eligible multicast interface. |
| `hatch.LookupModel` | Reads the bundled catalogue offline. |
| `device.Connect` and `device.ReadState` | Require a private IPv4 address in the URL. Routed private subnets work. Public IP addresses and DNS names are rejected. |
| `hatch.Resolve` with `Preset` | Builds a stream URL from a private IPv4 address and a catalogue template. |
| `hatch.Resolve` with `Manual` | Checks the syntax of an RTSP, RTSPS, HTTP or HTTPS URL, including URLs with hostnames or public IP addresses. Your application must authorize the destination and open the connection. |

`Resolve` performs no network I/O. Passing a URL through it does not change the native client's address restrictions. See [network boundaries](docs/guide.md#network-and-privacy-boundaries) and [connection security](SECURITY.md#resolving-connections).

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

[`ExampleResolve`](example_test.go) shows how to verify a stream plan with a simulated decoder. For a direct connection or sensor read, see the [device examples](device/example_test.go).

## Optional device integrations

- **ONVIF** supports PullPoint events, native analytics metadata, PTZ position and preset reads, and explicitly authorized movement. Profile M labeling requires external confirmation.
- **RTSP and RTSPS** provide video and audio over interleaved TCP, G.711 listening and talkback on compatible devices, and optional in-memory H.264 pre-roll.
- **Shelly Gen2+** exposes selected local sensor and power readings. Switch and light operations require a separate grant.
- **Home Assistant** supports HTTPS reads of a single user-selected sensor or binary sensor.
- **MQTT 3.1.1** lets `device.SubscribeMQTT` receive messages on one exact topic at QoS 0. TLS is the default.
- **BTHome v2** lets `device.DecodeBTHome` parse unencrypted measurement and button data from Bluetooth advertisements supplied by your app. Treat readings as unauthenticated.

Discovery and catalogue lookups work without FFmpeg. The optional `media.Probe` adapter needs an external `ffprobe` executable. To add the native RTSP client and sensor APIs, import `github.com/agentinosaurus/hatch/device` and run `go mod tidy`. See the [native API guide](device/README.md) for permissions and supported formats.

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

Maintained by [Agentinosaurus](https://www.agentinosaurus.com).
