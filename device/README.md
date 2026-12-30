# Native device APIs

Import `github.com/agentinosaurus/hatch/device` to connect to a camera, Shelly device or Home Assistant sensor. If you already know the endpoint, you can skip discovery. Applications using only `hatch.Discover` do not compile the RTSP client. See the [compilable examples](example_test.go) and [security guidance](../SECURITY.md).

## Network requirements

Use a **private IPv4 address** in each endpoint URL. The device can be on another subnet reachable through a router or VPN. The client rejects hostnames, public addresses and IPv6 before calling `DialContext`. A custom dialer can further restrict permitted routes.

TLS with a verified certificate is the default. If the certificate identifies the device by name, set `TLSName` to an independently trusted name. Hatch uses it for certificate verification and still dials the IP address. Use `Roots` for a trusted private CA. HTTP and RTSP require `AllowPlaintext`. Home Assistant always requires HTTPS.

## MQTT and Bluetooth measurements

Hatch v0.11.0 adds two read-only APIs. The application supplies the broker address or the Bluetooth advertisement.

* `ValidateMQTT` checks the endpoint, topic and transport policy without dialing. `SubscribeMQTT(ctx, endpoint, topic, options, callback)` runs a clean MQTT 3.1.1 session for one exact topic. It requests QoS 0 and passes the payload and retained flag to the callback. Use `mqtts://` for TLS. Cleartext `mqtt://` requires `AllowPlaintext`. The client rejects wildcards, system topics and packets over 16 KiB. A callback error or context cancellation ends the subscription. Set broker permissions separately and grant only the required subscription. The application owns reconnects, payload interpretation and deduplication.
* `DecodeBTHome` accepts [BTHome v2](https://bthome.io/format/) service data after the two UUID bytes for FCD2. It returns typed measurements and the optional packet ID. The caller supplies the radio transport. The supported subset includes temperature, humidity, pressure, illumination, CO₂, particulate matter, power, binary sensors and button events. Unsupported objects, encrypted payloads and truncated advertisements yield an error without partial results. A Bluetooth address and packet counter cannot authenticate a sender.

```go
sample, err := device.DecodeBTHome([]byte{0x40, 0x12, 0xe2, 0x04})
if err != nil {
    return err
}
for _, measurement := range sample.Values {
    fmt.Println(measurement.Kind, measurement.Value, measurement.Unit)
}
```

## Selecting a source

1. Start with a known endpoint or call `hatch.Discover(ctx, hatch.Options{IncludeIoT: true})` for local advertisements. DNS-SD may return several services on the same host. An advertised RTSP address still needs a stream path. Home Assistant addresses are HTTPS candidates and may require a separate trusted TLS endpoint.
2. Have the operator verify the full endpoint and explicitly select the intended function. Keep login fields in `device.Endpoint` separate from its URL. Endpoint fields are excluded from JSON. Supply one camera (stream and/or ONVIF setup at the same IP), one Shelly or one Home Assistant sensor per client.
3. Call `device.Connect(ctx, target, opts)`. It checks the selected endpoints using RTSP DESCRIBE, ONVIF GetCapabilities or a sensor status read. The call has a 12 second deadline and fails if a requested endpoint fails. Request just the endpoint you need. A successful handshake reports what was advertised at that moment. Open a track or perform a read to verify actual operation.
4. Use `client.Capabilities()` to select an operation. Each subscription owns one connection or polling loop. The methods block until cancellation, callback error or transport failure. Supply a separate deadline per operation. Return promptly from callbacks, avoid logging payloads and cancel on grant revocation. A callback error stops the operation and is returned unchanged. Reconnect explicitly after a failure.

Keep bearer tokens and camera credentials out of URLs. The client does not follow redirects or use proxy settings from the environment.

## Available operations

| Release | API | Scope |
| --- | --- | --- |
| 0.6.1 | `hatch.ErrBusy` | Temporary local capacity pressure has a short cooldown. A new demand is required. |
| 0.7 | `ONVIF.Analytics.Subscribe` and `ONVIF.ProfileM.Subscribe` | Receive ONVIF XML from the RTSP application track. |
| 0.7 | `ONVIF.Events.Subscribe` | Create a finite PullPoint, pull notifications, renew the lease and attempt unsubscribe on exit. |
| 0.8 | `ONVIF.PTZ.Position` and `Presets` | Read native positions, coordinate spaces and preset tokens for a selected media profile. |
| 0.8 | `ONVIF.PTZ.GotoPreset`, `Nudge` and `Stop` | Require `AllowPTZ`. Goto checks the advertised list. A relative nudge allows at most 0.25 per axis in generic space. No continuous drive. |
| 0.9 | `Video.Open` and `Audio.Open` | Receive the first matching native RTP format over interleaved TCP, including audio-only sources. |
| 0.9 | `Audio.Listen` | Decode G.711 PCMU or PCMA mono at 8 kHz to signed little-endian 16-bit PCM. |
| 0.9 | `Audio.Talk` | Send a supplied PCM clip of up to 30 seconds in the same format. Requires `ProbeBackchannel` during inspection, an advertised G.711 backchannel and `AllowTalk`. |
| 0.10 | `ReadState`, `Shelly.Status` and `HomeAssistant.Status` | Read typed values with explicit provenance. `ReadState` makes a single logical request without creating a client. |
| 0.10 | `Shelly.Subscribe` and `HomeAssistant.Subscribe` | Poll after the previous callback completes, every second to one hour. Return on first error. |
| 0.10 | `Shelly.Set` | Require `AllowSwitch` and a listed `switch:N` or `light:N`. Only explicit on/off changes. |

The RTSP adapter also exposes `Video.BufferH264` for optional encoded history. Allocate a separate `NewPreRoll(10*time.Second, 8<<20)` per active source. Run the buffer under a cancellable context and call `Snapshot()` while it is active. The returned Annex B copy starts with parameter sets and an IDR. It can be empty until the next complete keyframe. The limits are 15 seconds, 32 MiB of retained payload and 1,800 access units. Allow extra memory for depacketization, queues and caller copies. The running feed consumes bandwidth continuously. Cancellation discards internal history. A buffer on a low-resolution stream cannot recover earlier high-resolution images.

## Interpreting native data

`ParseMetadata` accepts one complete XML document. `Subscribe` assembles fragments up to the RTP marker. Packet gaps, a changed SSRC, excessive queue pressure or malformed content terminate the subscription. Metadata documents are limited to 256 KiB, 32 XML levels, 64 frames and 128 events per document. The RTSP reader times out after eight seconds of inactivity. Use PullPoint for sparse notifications where supported.

An unverified metadata track uses `scene.onvif.analytics`. Only set `VerifiedProfileM` after confirming conformance for the relevant product and firmware externally. Then the same frames appear exclusively under `scene.onvif.profileM`. Both transports put notifications under `scene.onvif.events`. Bind each callback to your own source ID. Object IDs are local to the source and session. Class likelihoods are device claims. The reader preserves camera timestamps, bounding boxes, centers, polygons and transforms at frame and object levels. It does not derive distance, new classes, coordinates or temporal events. No image, plate or face extension is extracted. Topic and SimpleItem values may still contain sensitive data.

The SOAP subset uses WS-Security UsernameToken digest and same-origin service addresses. PullPoint accepts simple subscription ID references. Complex reference parameters, non-standard namespace variants and vendor authentication schemes can be unsupported. A PTZ capability indicates the service is present. Specific commands can still be unavailable for an individual profile.

Shelly Gen2+ uses local HTTP JSON-RPC with optional SHA-256 Digest authentication. It returns recognized component fields for temperature, humidity, illuminance, inputs, switches, lights and power. An absent value stays absent. Home Assistant uses HTTPS GET on a single `sensor.*` or `binary_sensor.*` entity. Supply the token in `HomeAssistant.Password` and the entity in `Target.EntityID`. Native classes such as door, occupancy or motion come from the hub. The states `unknown` and `unavailable` stay distinct from `off`. The adapter does not enumerate hub entities or provide hub writes.

## Verification

Run `go test -race ./...` from the module root. The test servers bind loopback only. Set `HATCH_FFMPEG` to an absolute FFmpeg executable with libx264 to verify an encoded H.264 frame through fragmented RTP, pre-roll and decoding. Use `go test ./device -run=^$ -fuzz=FuzzMetadata -fuzztime=15s` and the same command with `FuzzSensorState` for the two native parsers.

## Protocol references

[Profile M](https://www.onvif.org/profiles/profile-m/) · [Metadata schema](https://www.onvif.org/ver10/schema/metadatastream.xsd) · [Streaming](https://www.onvif.org/specs/stream/ONVIF-Streaming-Spec.pdf) · [Event service](https://www.onvif.org/ver10/events/wsdl/event.wsdl) · [PTZ](https://www.onvif.org/specs/srv/ptz/ONVIF-PTZ-Service-Spec.pdf)

[Shelly mDNS](https://shelly-api-docs.shelly.cloud/gen2/General/mDNS/) · [RPC](https://shelly-api-docs.shelly.cloud/gen2/General/RPCChannels/) · [Authentication](https://shelly-api-docs.shelly.cloud/gen2/General/Authentication/) · [Home Assistant REST](https://developers.home-assistant.io/docs/api/rest/)
