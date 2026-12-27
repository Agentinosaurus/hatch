# Hatch developer guide

[Quick start](../README.md) · [Native device APIs](../device/README.md) · [Security and privacy](../SECURITY.md)

## Reading the result

| Protocol | Question | Kind | Meaning of `Service.URL` |
| --- | --- | --- | --- |
| `ONVIF` | WS-Discovery `NetworkVideoTransmitter` | `DeviceService` | HTTP(S) endpoint offered for ONVIF setup |
| `MDNS` | DNS-SD `_rtsp._tcp.local.` or `_rtsps._tcp.local.` | `RTSP` or `RTSPS` | Scheme, IPv4 address and advertised port. The stream path is unknown |
| `MDNS` + `IncludeIoT` | DNS-SD `_shelly._tcp.local.` | `ShellyRPC` | Local HTTP origin hint for a Gen2+ device |
| `MDNS` + `IncludeIoT` | DNS-SD `_home-assistant._tcp.local.` | `HomeAssistant` | HTTPS candidate. The advertisement does not establish TLS support. |
| `SSDP` | UPnP `DigitalSecurityCamera:1` | `CameraDescription` | Device description URL. Never a media stream |
| `SSDP` with `MDNS` | UPnP `MediaServer:1` | `ServerDescription` | Supporting evidence for an RTSP(S) host. Servers alone are filtered out |

For example, one device can offer both an ONVIF endpoint and an RTSP hint.

```json
{
  "devices": [
    {
      "address": "192.168.42.23",
      "name": "Front Door",
      "services": [
        {"protocol": "onvif", "kind": "onvif-device", "url": "https://192.168.42.23/device"},
        {"protocol": "mdns", "kind": "rtsp", "url": "rtsp://192.168.42.23:8554"}
      ],
      "identitySource": "onvif",
      "profile": {
        "class": "camera",
        "manufacturer": "Reolink",
        "model": "RLC-811A",
        "match": "metadata",
        "capabilities": ["onvif", "onvif-https", "rtsp", "video-encoder"],
        "compatibility": "likely",
        "reason": "setup-and-video"
      }
    }
  ]
}
```

* Hatch groups identical IPv4 addresses within one round. The same address on overlapping networks can represent different devices. DHCP can change an address. Never use it to identify an owner or silently reuse credentials.
* Device order is numerical by IP. Identical services collapse. Preference order is ONVIF over HTTPS, ONVIF over HTTP, RTSPS, RTSP, then a camera description. The optional display name comes from the leading protocol.
* A DNS-SD advertisement could be an encoder or another media server. Ask for the model or an explicit stream path. Preserve the advertised port and scheme.
* Keep manual configuration available. Consumer cameras may have discovery turned off, support only a vendor app or omit required response fields. Multicast filtering, separate VLANs and client isolation can hide devices. Discovery excludes IPv6, link-local addressing, generic device inventory, microphones and media probing. The optional media package works with an explicitly chosen input.

## Interpreting a device profile

Hatch looks for recognized hardware names, manufacturers, model codes and service declarations. It uses exact catalogue matches, including a few distinctive product families. A short model code like `C230` requires a matching brand. Model coverage is intentionally incomplete. The catalogue describes recognition rules and makes no claims about tested hardware.

The class is `camera`, `recorder`, `media-server`, `iot` or `unknown`. An RTSP port alone leaves the class unknown. A storage capability alone does not establish a recorder role. `Profile.Has(hatch.PanTiltZoom)` checks for an advertised function. Treat an absent capability as unknown. Audio and recording claims describe the device, independent of the consuming application's features.

Compatibility is a qualitative assessment for an application with ONVIF setup and RTSP(S) inputs. No statistical calibration or connection checks are performed.

| Compatibility | Reason | Suggested UI |
| --- | --- | --- |
| `likely` | `setup-and-video` | Offer ONVIF setup when a stream, video encoder or streaming profile is also advertised |
| `possible` | `setup-only` | Offer ONVIF setup and test the resulting stream |
| `possible` | `stream-path-required` | Ask for a model or full stream address |
| `possible` | `channel-required` | Ask which recorder channel to use |
| `possible` | `label-only` | Ask the user to confirm the suggested model |
| `possible` | `requirements` | Show the model's setup requirements and request the actual stream address |
| `unknown` | `media-server` or `description-only` | Ask for a complete address |
| `unknown` | `iot-service` | Offer the corresponding sensor adapter separately from the camera picker |
| `unknown` | `conflicting-claims` | Discard automatic choices and request manual verification |

### Recognizing an address change

Compare nonempty `Device.ID` values between trusted local rounds. Hatch processes UUIDs from an ONVIF endpoint reference, UPnP USN or matching DNS-SD TXT claim, in that preference order. The selected value is scoped with HMAC-SHA256 and truncated to 128 bits. The process uses a random key by default. To compare across restarts supply `Options.IdentityKey` from your own secure store. Generate at least 32 random bytes independently for each deployment or tenant. The same key and the same underlying UUID are required for a match.

The ID and identity key are excluded from JSON. The source protocol is reported separately. An absent, malformed or conflicting identity, a repeated UUID on multiple IPs or a truncated round can leave the ID empty. Multiple services at one IP are still a single observation. A device can change its advertised identifiers, and two devices can reuse one. Never transfer passwords, authorize access or change saved endpoints based on these hints.

Use `report.MovedDevice(previous)` after a user-initiated search. Supply the selected device from the last verified configuration, including its original address, local ID, identity protocol and recognized profile. The same persistent identity key must be in use for both rounds. Partial reports, duplicate IDs, protocol mismatches and conflicting product claims suppress the suggestion.

```go
if candidate, ok := report.MovedDevice(previous); ok {
    fmt.Println("Verify the new address in your camera app:", candidate.Address)
}
```

Keep the previous configuration active until the user independently checks the destination, supplies a new login if required, tests the stream and accepts the change. The helper does no network I/O. A missing candidate is normal for cameras that omit stable identifiers.

## Stream health

The optional `github.com/agentinosaurus/hatch/health` package accepts an existing decoded image. Use one `health.Monitor` per authorized view, on a single goroutine. Feed only privacy-filtered samples. Reset the monitor when the camera, crop, privacy areas or intended view changes. The host owns the deadline for missing frames.

```go
var monitor health.Monitor
// For each incoming sample, in capture order:
report := monitor.Observe(health.Sample{
    At: arrival, Image: decoded, Repeated: sameEncodedBytes,
})
if report.Issue != "" {
    fmt.Println(report.Issue, report.Since)
}
```

The monitor samples a 48 × 27 luminance grid and local contrasts. It retains two compact signatures and timing information. It never writes images, starts goroutines or opens a stream. `Report` contains only the leading advisory and when the sustained candidate began. A clear report can also mean there is insufficient evidence.

| Advisory | Evidence at the default cadence of 1–2 samples per second |
|---|---|
| `frozen` | About 90 s of identical encoded samples and grid values after distributed temporal variation, or 15 s with a stationary source timestamp and identical grid |
| `black`, `white` | Approximately 98% of sampled pixels near a luminance extreme for 15 s |
| `obstructed` | Sustained collapse of previously visible contrast and detail for 15 s |
| `blurred` | Much lower local detail while the scene layout stays similar for 25 s |
| `moved` | Major structural differences across all four quadrants for 45 s |
| `resolution` | Sampled area falls below 55% of the reference size for 15 s |
| `unstable` | At least three long gaps or decoder restarts within 45 s |

Relative checks need a usable reference with at least ten samples over 20 s. Warnings clear after at least six seconds and three normal observations. The default monitor resets after a gap longer than two minutes. Set `Interval` before first use for slower sampling. Pass `HasPTS` only for actual source timestamps. Generated output timestamps cannot demonstrate source freshness.

The thresholds are heuristics. A quiet scene at startup with no source timestamps cannot establish a freeze. Night mode, a moving PTZ camera, a crowded view or a large privacy mask can affect visual estimates. Assess resolution before fixed-size rescaling if the original dimensions matter. Verify a warning with the user before changing a view, stopping monitoring or acting on an incident.

## Catalogue reliability

Use `LookupModel` to look up an exact brand and model or a known alias. The result is an independent copy. Its `Reviewed` date falls back to the brand review if the model has no separate date.

```go
if m, ok := hatch.LookupModel("Reolink", "E1"); ok {
    fmt.Println(m.Compatibility.RTSP, m.AllowsPreset(), m.Evidence.Level)
    // requires_hub false vendor_documented
}
```

* `Model.Compatibility` describes RTSP, ONVIF and continuous streaming separately. Keep unknown values visible. A working short stream does not establish continuous operation. Use `Requirements` for localized setup instructions.
* `Evidence.Level` records the basis for the catalogue entry. This release has 169 vendor-documented entries and 23 inferred from a product family. Neither group has been tested on physical hardware by the maintainers. Reserve `community_verified` and `hardware_verified` for documented tests with a firmware version. Check `Evidence.Sources` before updating an entry.
* `Profile.Match` describes the origin of the device claim. A service label (`label`) can suggest a model for explicit confirmation. Device metadata (`metadata`) can also qualify for prefill. Both can be spoofed. Empty indicates absent or conflicting model information.
* After the person selects a device, use `p.CanPrefill()` and check for a complete discovery round, an unchanged address and a valid advertised transport and port. At most 125 entries qualify in this release. Ask for explicit selection of inferred templates and any required recorder channel or profile number.
* `p.RequiresManualSetup()` flags known limitations. For manual model selection, check `Brand.ManualOnly` and `Model.AllowsPreset()`. Never substitute a generic brand template when either blocks the selected model. Ask for a full address from the app or let the user select the actual hub or recorder. An unknown product may still advertise an independent ONVIF setup service.

The compatibility fields and the stream template answer different questions. For example, a Foscam R4 can support RTSP while its port still needs confirmation. Reolink D340W and D340B have different hub requirements. Preserve the full model suffix. Match recorder aliases to their group, then ask for the camera channel.

### Reviewing references

```sh
go run ./cmd/hatch-review
go run ./cmd/hatch-review -all
go run ./cmd/hatch-review -days 30 -links
go run ./cmd/hatch-review -summary
```

The first command lists reviews due after 90 days as JSON. The second includes every entry. Only the optional `-links` flag sends HTTPS HEAD requests, once per distinct source in the report. Review redirects and failures by hand. The statuses `head_404` and `head_410` replace `missing` and describe only the response to HEAD. Some vendors reject HEAD on working product pages. A reachable page can also change content. The command never edits the catalogue or runs during discovery.

The offline `-summary` report counts model entries and groups by brand, evidence level, RTSP and ONVIF status. It also reports the number of unique references. `prefillEligible` assumes exact camera metadata and a matching advertised transport. `manualOnly` counts entries that require manual setup. The remaining entries include recorders, profiles requiring a number, and inferred templates that need explicit selection. These counts describe the catalogue, not the percentage of working cameras.

## Smart Connection

`Resolve` prepares a single connection plan without opening a socket. Provide exactly one input. The calling application handles permissions, credentials, TLS, redirects and media transport.

* **Catalogue**. Use `Catalog()` to build a picker. The 24 families cover 192 named models and groups. Consult each entry's sources and review date in [catalog.json](../catalog.json). A declared template is a starting point. Hardware and firmware can differ. Pass the selected brand slug, exact model, private IPv4 address and advertised scheme and port. Recorder templates require a positive channel. For brands with multiple stream families, pass the selected `Streams` entry's ID as `Preset.Variant`. Conditional models and missing templates require manual confirmation outside the resolver. For example, a Honeywell 30 Series camera uses a configured stream access name. For Pelco Sarix Multi Enhanced cameras, copy the generated unicast URI from the camera.
* **ONVIF**. Pass a SOAP 1.2 response or an extracted, namespace-qualified Media 1 `GetProfilesResponse` to `ParseProfiles` (maximum 2 MiB and 256 profiles). Preserve namespace declarations when extracting XML. Unqualified wrappers and conflicting singleton fields are rejected. Only direct Media `Profiles` children supply candidates. Put the user's chosen original first. The default is the first returned profile. The host resolves only `Plan.ProfileToken()` through the selected device's media service. Duplicate or blank profile tokens prevent selection.
* **Manual**. Pass a user-supplied RTSP(S) or HTTP(S) URL. The resolver checks syntax. The host must authorize the actual destination at connection time.

```go
plan, err := hatch.Resolve(ctx, hatch.Request{
    Preset: &hatch.Preset{
        Brand: "reolink", Model: "NVR", Channel: 3,
        Host: "192.168.3.8", Scheme: "rtsps", Port: 8322,
    },
})
if err != nil {
    return err
}
// Pass plan.Endpoint() only to the local, authorized adapter.
chosen, report, err := plan.Verify(ctx, sample)
```

Catalogue decisions use `Reason` to describe the selected template. A documented model gives `documented`, a family estimate gives `inferred`, and an explicit brand or variant without a model gives `explicit`. Check `Method` as manual URLs also have reason `explicit`. These values do not establish that the camera returned video.

The host supplies `sample(ctx context.Context, plan hatch.Plan) (media.Report, error)`. Honor the context, return typed issues for known failures and keep network errors private. A decoded video frame passes verification. Use `chosen.Decision` for the method, policy and reason and `hatch.Diagnose(err)` for a closed diagnostic code. See [the executable examples](../example_test.go).

### Selecting an ONVIF profile

| Mode | Selection criterion |
| --- | --- |
| `Original` (library default) | Keep the reference profile. |
| `Balanced` | Reduce pixels per second while retaining at least 1080 lines on the short side and 10 fps on alternatives. |
| `LowCPU` | Minimize pixels per second as an estimate of decoder work. |
| `LowBandwidth` | Use a lower declared bitrate when both bitrates are known. |
| `HighDetail` | Prefer more pixels per frame. |
| `AIAnalysis` | Favor detail up to Full HD, then lower decode load for sampled frames. |
| `LivePreview` | Prefer higher frame rates up to 60 fps. |

Every alternative must match the source token, crop bounds, view mode, fixed rotation and aspect ratio (2% tolerance), with at least 1280 × 720 or its portrait equivalent and 5 fps. By default the codec must match. `StreamPolicy.PreferCodec` can prioritize another known codec. Set `MinWidth`, `MinHeight` and `MinFPS` for hard floors, including on fallback. A changing rotation (`AUTO`), unrecognized rotation, or a rotation reported by just one profile prevents pairing. If neither profile declares orientation, there is no guarantee of physical alignment. Verify the actual views before applying shared masks. Missing comparison data normally retains the original. These policies use advertised metadata. Measure actual playback separately.

`Verify` can attempt the original once when a selected alternative has a missing profile, no video, audio only or undecodable video. Authentication, timeout, transport trust, destination and unknown errors stop immediately. There is no password retry, path guessing or background monitoring.

## Adaptive streaming

Use `AdaptivePlan(ctx, profiles, mode)` to select an optional pair on a camera with multiple simultaneous ONVIF encoders. Put the desired detail profile first. The first is also the single-profile fallback. Static `Resolve` continues to use the table above.

| Adaptive mode | Minimum monitoring resolution | Minimum effective frame rate |
| --- | --- | --- |
| `Balanced` | 1280 × 720 or portrait | 10 fps |
| `Eco` | 640 × 360 or portrait | 5 fps |

Both encoders must advertise the same sensor token, crop, exact aspect ratio and known video codec. The original must fit within 4096 × 2160 or portrait at up to 60 fps. A candidate must reduce both dimensions and advertised pixels per second by more than 25% in total. Where both bitrates are known, the candidate cannot increase bitrate. The lowest pixel rate wins. Sparse motion and fine details can be lost on a low-resolution stream.

Verify the monitoring stream with `plan.Verify` before using the pair. Resolve `verified.ProfileToken()` for monitoring and use `verified.DetailToken()` only if nonempty. The decision can be serialized. Keep tokens, addresses and handles local. The host owns authentication, trust, timeouts, decoder resource limits and view checks.

```go
// base is already running. runDetail opens the optional transport, publishes
// a validated feed once, then blocks until shutdown or failure.
pool := hatch.NewStreamPool(cameraCtx, base, hatch.PoolOptions{}, runDetail)
defer pool.Close()

// Motion callback
pool.Warm()
feed, detailed := pool.Current()
sample(feed, detailed)

// Preview callback
wait, cancel := context.WithTimeout(requestCtx, 3*time.Second)
defer cancel()
preview, _, release := pool.Acquire(wait)
defer release()
show(preview)
```

Create one pool per camera configuration. Supply a nil runner for a single stream. The permanent feed belongs to the caller. A runner receives a lifetime context and a publish callback. It must honor cancellation and finish cleanup before returning. Publish only after a real decoded sample. Handles must remain safe for concurrent snapshots during teardown. `Current` never opens a feed. `Warm` shares a pending open with `Acquire`. A waiting client can time out independently. Leases keep the feed alive through playback. Always release them. Shutdown and disconnect override leases.

The idle period defaults to 20 seconds from last demand or release. A runner returning `hatch.Unavailable`, `hatch.TimedOut` or `context.DeadlineExceeded` permits a new request after 60 seconds by default. Local admission failures (`hatch.ErrBusy`) allow a new demand after one second or the configured shorter cooldown. Other results disable detail for that pool. Never translate an unclassified authentication or trust failure into a transient error. A caller can set `IdleTimeout` and `RetryAfter` on `PoolOptions`. Limit simultaneous runners across cameras separately. Both decoders consume resources during an event. Measure the active fraction and cold start latency before enabling a mode by default.

## Media capabilities

The optional `github.com/agentinosaurus/hatch/media` package checks a single input after consent. Discovery still works without FFmpeg. Use [ffprobe](https://ffmpeg.org/ffprobe.html) from a trusted local installation or pass a bounded stream report from an existing process to `media.Parse`.

The host application chooses the adapter, authorizes the target, enforces TLS and handles credentials. For example, an HTTP adapter can pass an already authorized multipart JPEG response body to the decoder over a pipe.

```go
func checkCamera(ctx context.Context, binary string, body io.ReadCloser) (bool, error) {
    report, err := media.Probe(ctx, media.Input{
        Binary: binary,
        Args: []string{"-protocol_whitelist", "pipe", "-probesize", "32",
            "-analyzeduration", "0", "-fpsprobesize", "0", "-f", "mpjpeg", "-i", "pipe:0"},
        Feed: body,
        MultipartJPEG: true,
    })
    return report.HasDecoded("video"), err
}
```

`Probe` closes the feed on every exit. Its `Close` must unblock pending reads. The parent context can shorten the ten-second process deadline. A sample counts up to 32 packets after format probing. Set `PacketLimit` for smaller samples. Multipart JPEG counts one packet and omits the demuxer's default frame rate. The output limit is 64 KiB with at most 16 audio/video tracks. Attached cover images, tags, arbitrary codec strings and input addresses are excluded.

| Evidence | Meaning in this sample |
| --- | --- |
| `listed` | Stream metadata was present. |
| `packets` | Encoded packets were read without a confirmed decode. |
| `decoded` | At least one video frame or audio frame was decoded. |

Use `report.HasDecoded("video")` and `report.HasDecoded("audio")` independently. An audio-only stream can pass the second check. Decoding cannot tell whether a microphone is muted, a scene is useful or a connection will remain stable. An absent track can be inconclusive on a short sample. FPS is nominal. Missing dimensions, channel count or sample rate are unknown.

`media.AudioInputs` parses existing DirectShow, AVFoundation or ALSA listings locally. Refresh the list and recheck the selected device before opening it. The package never enumerates hardware in the background. Keep names and arguments local and request microphone access only through an explicit user action.

## Failure handling and resource limits

One timeout covers all protocols and links. The default is 2.2 seconds and the maximum is 5 seconds. Expiration of the discovery window is normal. Earlier parent cancellation or timeout returns the context error. A successful round may find zero devices.

| Signal | Consumer behavior |
| --- | --- |
| `ErrOptions` | Check timeout, protocol names, empty interface names and identity key length |
| `ErrInterfaces` | Local network enumeration failed. Offer manual entry |
| `ErrUnavailable` | No request could be sent on the selected links. Check `Issues` |
| `Issues` with `no-interface` | No eligible address matched. A successful empty report is returned |
| `Issues` with `open`, `deadline`, `send` or `receive` | Coverage may be incomplete. Keep results from working protocols |
| `Truncated` | A link, collection, packet-count or follow-up budget was reached |

Hatch uses up to 8 eligible interface addresses, with one goroutine and UDP socket per address and protocol. It accepts up to 192 datagrams per socket, parses at most 16 KiB per packet (8 KiB for SSDP), and keeps at most 256 sightings per socket, 128 devices and 8 services per device. DNS-SD can send up to 16 additional multicast questions (14 when `IncludeIoT` is true) per link for missing SRV and A records. Malformed, oversized and out-of-scope responses are silently ignored.

## Network and privacy boundaries

Discovery uses private IPv4 addresses on active multicast-capable interfaces, excluding loopback and point-to-point interfaces. Virtual adapters can qualify. Use the interface allowlist when network selection matters. Hatch sends only service-specific multicast requests, never a subnet sweep. Discovery has no background listeners after a call. It never authenticates, downloads descriptions or opens streams. The optional `device` subpackage performs separate user-selected network operations. `Options{IncludeIoT:true}` adds Shelly and Home Assistant service questions on the existing mDNS worker.

Responses must come from another private address on the selected prefix. ONVIF replies must match the request ID. DNS-SD uses legacy unicast responses with a matching ID and question, and checks the advertised host against the sender. SSDP checks the service type and USN. HTTP(S) URLs must name the responding IPv4 address directly, without user information, queries or fragments. These filters cannot authenticate a sender.

Hatch preserves UTF-8 service names and literal dots inside an instance label through SRV and address follow-ups. A matching truncated reply marks the round incomplete. Different ports for the same stream transport at one address suppress prefill and recovery, including when the claims arrive in different packets. RTSP and RTSPS can coexist.

For matching DNS-SD instances the parser considers up to 24 fields in a TXT record of at most 768 bytes. It recognizes only manufacturer, vendor, brand, model, product, server and UUID hints. These keys are best-effort vendor conventions. TXT never supplies a stream path or credentials. Hatch does not request TXT separately or fetch UPnP descriptions.

Reports contain sensitive local addresses, labels and paths. Keep them out of telemetry and crash reports. See [security guidance](../SECURITY.md) for connection-time checks.

## Test and contribute

```sh
go test -count=1 -cover ./...
go vet ./...
go test -race -count=5 ./...
go test -run='^$' -bench=BenchmarkAdvertisements -benchmem
go test -run='^$' -bench='AdaptivePlan|StreamPool' -benchmem
go test -run='^$' -fuzz=FuzzAdvertisements -fuzztime=30s
go test -run='^$' -fuzz=FuzzProfiles -fuzztime=15s
go test ./media -run='^$' -fuzz=FuzzMedia -fuzztime=15s
go test ./health -run='^$' -fuzz=FuzzMonitor -fuzztime=15s
go test ./health -run='^$' -bench=BenchmarkMonitor -benchmem
```

The race detector requires a supported platform and C toolchain. Tests use synthetic responses and local loopback sockets. No attached cameras, credentials, LAN discovery or privileged sockets are required. Set `HATCH_FFPROBE` to an absolute executable path to include synthetic video, audio and combined decoder tests. The example is compiled without executing discovery.

Set `HATCH_FFMPEG` alongside `HATCH_FFPROBE` to test H.264 and HEVC with Opus in memory. This optional fixture requires libx264, libx265 and libopus in the test encoder. These optional fixtures require an external FFmpeg executable.

For protocol changes, include a synthetic positive response, a malformed or unrelated response, and a test for any new budget. Keep fixtures free of real network captures, identifying labels, serial numbers, credentials and machine paths.

### Protocol references

* [ONVIF Core Specification](https://www.onvif.org/onvif/specs/core/ONVIF-Core-Specification.pdf)
* [RFC 6762, legacy unicast responses](https://www.rfc-editor.org/rfc/rfc6762.html#section-6.7) and [RFC 6763, additional records](https://www.rfc-editor.org/rfc/rfc6763.html#section-12)
* [UPnP Device Architecture](https://openconnectivity.org/upnp-specs/UPnP-arch-DeviceArchitecture-v2.0-20200417.pdf) and [Digital Security Camera](https://upnp.org/specs/ha/UPnP-ha-DigitalSecurityCamera-v1-Device.pdf)
* [UPnP MediaServer device](https://openconnectivity.org/wp-content/uploads/2015/11/UPnP-av-MediaServer-v1-Device-20020625.pdf)
