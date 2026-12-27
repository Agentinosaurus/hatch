# Contributing to Hatch

Hatch is a Go library for discovering local devices, checking compatibility and managing explicitly selected connections. Contributions that improve interoperability, resource limits and the accuracy of compatibility claims are welcome.

## Before opening an issue

Please use a public issue for ordinary bugs and feature requests. Include the Hatch version or commit, operating system family, Go version, protocol, expected result and a minimal reproduction. A product family and firmware version can help with compatibility questions. Report suspected security issues through the [private reporting process](SECURITY.md#reporting-an-issue).

Use synthetic fixtures. Remove network names, IP addresses from real installations, interface names, device identifiers, user names, credentials, cookies and file paths. Do not attach real media, discovery dumps, support archives, packet captures or raw device responses. Check staged changes even when a file matches an ignore rule.

## Local development

Use Go 1.26 or newer. From the repository root run

```sh
go mod download
go mod verify
go mod tidy -diff
gofmt -l .
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
```

The race detector requires a supported platform and a C toolchain. The default tests bind only local loopback servers or use simulated transports. For optional integration tests provide absolute paths in `HATCH_FFPROBE` and `HATCH_FFMPEG`. Keep shared tests independent of physical devices, accounts and local network access. The [testing guide](docs/guide.md#test-and-contribute) lists benchmarks and fuzz targets.

To try a checkout in a separate Go application, add a local replacement in that application's module with `go mod edit -replace=github.com/agentinosaurus/hatch=../hatch`. Remove the replacement before sharing the application.

## Protocol changes

- Keep discovery, compatibility, connection and control separate. Discovery should finish with a bounded report even when one interface fails.
- Reject unsolicited destinations. Bound packet size, document size, request count, concurrency and time. Respect cancellation and release resources even on error.
- Keep the data source and the limits of the evidence visible. A native device claim does not prove that the claimed event occurred.
- Include a positive fixture, an unrelated or malformed response, and cancellation or resource-limit tests where relevant. Include a denial case for any operation requiring a grant.
- Keep new dependencies scoped to the packages that use them. If dependencies change, update `go.mod`, `go.sum` and [third-party notices](THIRD_PARTY_NOTICES.txt).

## Catalogue changes

Update `catalog.json` and add a test covering the affected family or model. Include a public manufacturer reference and review date. Distinguish vendor documentation, family inference and specific hardware tests. Record hub, recorder, power or firmware requirements explicitly. Leave unsupported or uncertain stream templates out of automatic setup.

Confirm the exact model and hardware revision in the manufacturer's technical specifications. Check the stream path and port against the matching family guide. An advertised RTSP capability alone cannot establish the exact template, ONVIF status or continuous operation. If the route is uncertain, keep its evidence level at `inferred` even when an individual capability is documented. Store the public source URLs for both checks.

Run `go run ./cmd/hatch-review -summary` to check the totals and `go run ./cmd/hatch-review -all` for an offline review. Update the counts in the README, developer guide and coverage tests in the same change. Only the optional `-links` flag contacts external reference URLs. Inspect changed URLs before enabling it.

## Pull requests

Explain the user-visible behavior and which tests you ran. Describe any remaining device or firmware limitations. Keep unrelated refactors separate. Contributions are submitted under the project's [Apache License 2.0](LICENSE).
