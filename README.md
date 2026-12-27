# rfc6035-2otel - RFC 6035 SIP voice-quality collector for OpenTelemetry

[![Documentation](https://img.shields.io/badge/docs-m7kni.io-003f40?style=flat)](https://m7kni.io/rfc6035-2otel/)
[![Release](https://img.shields.io/github/v/release/rknightion/rfc6035-2otel?style=flat)](https://github.com/rknightion/rfc6035-2otel/releases)
[![CI](https://github.com/rknightion/rfc6035-2otel/actions/workflows/ci.yml/badge.svg)](https://github.com/rknightion/rfc6035-2otel/actions/workflows/ci.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/rknightion/rfc6035-2otel/badge)](https://scorecard.dev/viewer/?uri=github.com/rknightion/rfc6035-2otel)
[![Licence: Apache-2.0](https://img.shields.io/github/license/rknightion/rfc6035-2otel?style=flat)](LICENSE)

`rfc6035-2otel` is a single Go binary that receives [RFC 6035](https://www.rfc-editor.org/rfc/rfc6035) voice-quality reports (`application/vq-rtcpxr`) as SIP `PUBLISH` requests over UDP and exports OpenTelemetry metrics and logs over OTLP. It reports mean opinion score (MOS), packet loss, delay and jitter from the fields sent by each endpoint. It parses both the standard RFC 6035 dialect and the measured Poly pre-standard dialect, deduplicates UDP retransmissions, and keeps metric cardinality bounded while retaining full per-call report detail in logs.

The collector replies to valid reports with SIP `200 OK` (including `SIP-ETag`) and rejects unsupported methods, content types, and event packages with the applicable SIP response (`405`, `415`, or `489`). It is intentionally UDP-only and OTLP-only: it does not accept SIP over TCP or TLS, expose a Prometheus scrape endpoint, emit traces, act as a SIP registrar, or capture binary RFC 3611 RTCP-XR media packets.

```mermaid
flowchart LR
    EP["VoIP endpoints (RFC 6035 / Poly senders)"] -->|"SIP PUBLISH (UDP :5060, application/vq-rtcpxr)"| SIP["UDP SIP listener and dedupe"]
    SIP -->|"200 OK with SIP-ETag"| EP
    SIP --> PARSE["Dialect parser (standard and Poly pre-standard)"]
    PARSE --> METRICS["Bounded OTLP histograms (MOS, R-factor, loss, delay, jitter)"]
    PARSE --> LOGS["OTLP logs (rfc6035.report.received + raw report)"]
    METRICS --> OTLP["OTLP collector or backend (HTTP / gRPC)"]
    LOGS --> OTLP
```

## Quick start

### Container

Copy [config.example.yaml](config.example.yaml), set `otlp.endpoint` and give known sources stable names in `senders`. Run the distroless non-root image from GHCR on a trusted network.

```sh
cp config.example.yaml config.yaml
# Set otlp.endpoint and senders in config.yaml before starting

docker run --rm --read-only \
  -p 5060:5060/udp \
  -v "$(pwd)/config.yaml:/etc/rfc6035-2otel/config.yaml:ro" \
  ghcr.io/rknightion/rfc6035-2otel:<release-tag> \
  -config /etc/rfc6035-2otel/config.yaml
```

### Helm chart

Install the published OCI chart and supply an OTLP endpoint (see [charts/rfc6035-2otel/README.md](charts/rfc6035-2otel/README.md) for values, UDP `LoadBalancer` source-IP handling, and secret OTLP headers):

```sh
helm install rfc6035 oci://ghcr.io/rknightion/charts/rfc6035-2otel \
  --set config.otlp.endpoint=https://otlp.example.invalid
```

### Local binary

Build from source, copy [config.example.yaml](config.example.yaml), set a real OTLP endpoint, and start with `-config`:

```sh
just build
./bin/rfc6035-2otel -version
./bin/rfc6035-2otel -config config.yaml
```

The default listener is UDP `0.0.0.0:5060`. Limit access to expected source addresses with
[network policy or a firewall](docs/security.md#trust-boundaries). The `senders` registry
assigns telemetry labels, with unmatched sources grouped under `unknown`. Use
`-healthcheck <host>:5060` to run a SIP `OPTIONS` liveness probe against a running listener.

## What it provides

| Area | Details | Reference |
| --- | --- | --- |
| Voice-quality metrics | Bounded OTLP histograms for `MOSLQ`, `MOSCQ`, `RLQ`, `RCQ`, packet loss, discard rate, round-trip delay, one-way delay, and jitter. Missing wire fields record no observation (absent is not zero). | [Signals](docs/signals.md) |
| Per-call OTLP logs | One `rfc6035.report.received` log per accepted report holding the raw report body, `Call-ID`, source endpoint, dialect, and normalised `rfc6035.field.*` attributes, with credential-like field names suppressed. | [Signals](docs/signals.md) |
| Dual-dialect parser | Recognises `VQSessionReport`, `VQIntervalReport`, and `VQAlertReport` in both standard RFC 6035 framing and the measured Poly pre-standard dialect (`ToID`/`FromID`). | [Dialects](docs/dialects.md) |
| Grafana assets | Ships a generated Grafana dashboard and Grafana-managed alert rules built from the signal catalogue. | [Dashboard](dashboards/rfc6035-2otel.json), [Alerts](alerts/grafana-managed/) |

## Documentation

Full operator documentation is published at **[m7kni.io/rfc6035-2otel](https://m7kni.io/rfc6035-2otel/)** and tracked in `docs/`:

- [Overview](docs/index.md) and [Getting started](docs/getting-started.md)
- [Configuration](docs/configuration.md) and [Environment variables](docs/env-vars.md)
- [Signals](docs/signals.md) and [Telemetry](docs/telemetry.md)
- [Dialects](docs/dialects.md) and [Non-Poly compatibility testing](docs/compatibility.md)
- [Security](docs/security.md), [Verification](docs/verification.md), [Troubleshooting](docs/troubleshooting.md), and the [RFC 3611 RTCP-XR boundary](docs/rtcp-xr.md)

## Licence

Apache-2.0. See [LICENSE](LICENSE).
