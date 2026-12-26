# Security and privacy

Hatch processes untrusted multicast service advertisements. Any device on the local network may send a misleading name, address, service type or path. Source address checks and request correlation reduce mistakes. They cannot establish a trusted identity or prevent spoofing.

## Using discovery safely

1. Request discovery only on networks where the user is authorized to do so. Offer an interface allowlist on multi-network hosts. Rate-limit retries in the calling application.
2. Render names and URLs as plain text. Show the address and ask the user to confirm the intended device. Never treat a label, IP, service type or prior selection as proof of ownership.
3. Keep discovery separate from compatibility and connection. A UPnP URL describes a device and an RTSP advertisement may lack a path. Automatic requests or silent sign-in can disclose information to the wrong service.
4. For a selected endpoint, validate the transport, port and destination again at connection time. Enforce the intended network policy on the actual dial address. Reject unexpected host changes, redirects and silent TLS downgrades. Validate certificates. Avoid sending credentials through ambient proxies.
5. Keep raw packets, URLs, credentials, interface details and device names out of diagnostics. Reports may contain personal or sensitive network information even when protocol-specific metadata has been removed. Limit retention and enforce user and workspace boundaries if results must leave the device.
6. Treat a local ID as sensitive even though it is pseudonymous. Keep the optional identity key in secure storage, separate by tenant and delete cached matches on account changes. JSON serialization omits these fields. Formatting a Go struct directly can still disclose them.
7. Prefer manual setup for ambiguous profiles. A malicious local device can imitate a model, capabilities, UUID or a previously advertised service. Even a high compatibility estimate is only an onboarding suggestion.

## Catalogue trust

Treat a model match as a setup hint. A device can supply false metadata. Require the user to select a device and confirm the intended destination even when `CanPrefill` returns true. Clear credentials when the destination changes.

The library reads its bundled catalogue offline. The separate `hatch-review` command only contacts documentation hosts when explicitly run with `-links`. Review changes to source URLs before using that option. It sends HTTPS HEAD requests without following redirects or using proxy settings. No camera information is included.

## Resolving connections

Treat `Request`, `Preset`, stream tokens, profile XML and the values from `Endpoint()` and `ProfileToken()` as local data. Export only the resolver's `Decision` and allowlisted diagnostics. A manual URL may contain credentials. Never serialize a request into analytics.

The host authorizes the chosen sensor and channel, verifies the resolved endpoint and enforces transport policy on every attempt. Do not silently downgrade an encrypted connection. Supply a bounded context for the entire operation. Map only confirmed media issues to retryable codes. An unknown network failure must not trigger a retry with credentials.

## Stream health and recovery

Process the same privacy-filtered image the user authorized. A luminance signature can reveal scene structure. Keep monitors and discovery bindings in the local trust boundary. Reset on permission, tenant or view changes. Expose only the advisory code needed by the host. A color change or a static picture cannot establish tampering.

Treat every moved address as a new destination. A matching discovery ID can be imitated. Keep identity keys and local hints out of telemetry and remove them when the pairing ends. Never forward a previous password, certificate decision or session to a candidate. Recheck access, transport security and the visible view before activation.

## Checking media

Treat `media.Input` as a privileged process configuration. Construct the binary path, input options and process callback in trusted code. Never deserialize an input from a request, interpolate a command line or pass an advertised service directly to a decoder. Keep credentials out of process arguments. Prefer a restricted pipe or a verified, authenticated local relay. Reject unexpected redirects and enforce destination policy before opening the input.

Require an explicit choice before accessing media, including local microphones. Revalidate device selections at use time. Keep device labels and raw diagnostic output local. A successful sample only proves that the selected decoder produced frames during the check.

Keep the decoder updated and run with minimal privileges. The output, packet and time limits bound the probe. The per-allocation limit does not cap total native memory. Apply operating system resource and isolation controls where needed.

## Adaptive streams

Metadata can be wrong even when two profiles declare the same view. Validate the first frame and guard for changes during playback. Keep monitoring on a stable stream. Stop optional decoding if it interrupts monitoring. Apply the same privacy policy to every sample and discard unverified replacements. Keep the original timestamps. Avoid storing an unmasked history.

Scope pool lifetimes to one authorized source. Cancel on revocation, source replacement and shutdown. Treat local feed handles as sensitive. Require the same trusted authority before sharing credentials and pins. Bound per-camera and host-wide concurrency. Use a separate startup timeout inside the runner and always close the native transport.

## Native device sessions

The optional `device` client accepts private IPv4 literals. Only use it with an explicitly chosen target. It permits routed private networks. Restrict addresses further with a trusted dialer when needed. A LAN address alone cannot establish consent or prevent a device replacement. Use verified TLS. Never derive a trusted certificate name, root or Profile M attestation from an advertisement. Plaintext is off by default. It exposes media, metadata, device commands and potentially credentials. A Home Assistant token always requires HTTPS.

Connection grants are scoped to a client. Drop clients on logout, source changes and permission changes. Cancel all associated contexts. Avoid retries for writes with an ambiguous outcome. Check camera positioning and privacy masks again after any PTZ change. A relay or light could operate physical equipment. Only allow actions on explicitly authorized safe loads. Keep access control and safety equipment outside this integration.

Device claims, including names, classes, topics and values, are untrusted data. Do not follow links in them, treat them as model instructions, or trigger writes from them. Native metadata, audio and encoded pre-roll can bypass image masks. Keep them separate from masked media and scope every consumer to a single authorized source. These APIs do not redact recordings. Consume only data covered by explicit consent. Hold snapshots briefly and dispose of caller-owned copies. A RAM limit is not a secure erasure guarantee.

## Reporting an issue

For a suspected vulnerability, use [GitHub private reporting](https://github.com/Agentinosaurus/hatch/security/advisories/new) when available, or email [Agentinosaurus support](mailto:support@agentinosaurus.com) with the subject **Hatch security report**. Please keep security issues out of public issues and pull requests.

Include the affected version or commit, the expected behavior and a minimal synthetic example. Never submit live captures, credentials or identifying network details. If a credential was exposed, revoke it at its source.
