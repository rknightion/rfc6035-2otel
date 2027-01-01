---
kind: reference
reader: operator
---

# Configuration

Configuration precedence is built-in defaults, optional YAML, then `RFC6035_2OTEL_`
environment overrides. A non-empty `-config` path takes precedence over
`RFC6035_2OTEL_CONFIG_FILE` when selecting the YAML file. YAML is strict: an unknown key fails
startup. An unknown prefixed environment variable also fails startup.

`config.example.yaml` is the complete annotated configuration. No default OTLP endpoint
exists, so a running listener always needs an explicit endpoint.

## Listener and retransmission handling

```yaml
listen:
  address: "0.0.0.0"
  port: 5060
dedupe_window: "32s"
```

`listen.address` must be non-empty; `listen.port` must be in `1..65535`.
`dedupe_window` must be positive. The default `32s` is approximately SIP Timer J and
deduplicates accepted reports by `Call-ID` and `CSeq`.

The retransmission cache holds at most 4096 responses and 4 MiB. When it is full the
oldest entry is dropped first, so a retransmission of that report would be processed
again.

The listener handles at most 32 datagrams at once. While all of them are busy, further
datagrams wait in the socket receive buffer and the operating system drops any overflow.

Only SIP/2.0 requests carrying `Via`, `From`, `To`, `Call-ID` and `CSeq` headers get a
reply. The listener also accepts the compact forms `v`, `f`, `t` and `i` for the
first four headers. If both forms are present, the first long form takes precedence when
non-empty. Any other datagram is counted as malformed and discarded without a reply.

## OTLP

```yaml
otlp:
  endpoint: "https://collector.example.test"
  protocol: "http"
  headers: {}
```

`protocol` is `http` or `grpc`. With HTTP, `otlp.endpoint` must be an `http://` or
`https://` URL with a host. The service appends `/v1/metrics` and `/v1/logs` to its
path (and replaces an already-supplied one of those paths). With gRPC, use a host with
an optional port, or an `http://`/`https://` URL containing only a host and optional
port. A URL may also have a trailing `/`. HTTP gRPC URLs select an insecure transport;
HTTPS and a bare endpoint use TLS.

If upgrading from a release that accepted a scheme-less HTTP endpoint, add the
appropriate scheme before restarting. Startup fails on an invalid endpoint rather
than falling back to the SDK default. Endpoints cannot contain user information,
a query or a fragment. Remove these from an existing endpoint before upgrading, and
remove any non-root path from a gRPC endpoint, or startup fails.

Headers are passed to both OTLP exporters. Put credentials in environment variables or
your deployment platform's secret mechanism, not in a committed YAML file.

Credential headers (such as `Authorization`, `Proxy-Authorization`, `Cookie`,
`X-API-Key`, and `*Token`, `*Secret`, or `*Auth` headers) effective for the metrics
or logs exporters (from `otlp.headers`, `RFC6035_2OTEL_OTLP__HEADERS__*`,
`OTEL_EXPORTER_OTLP_HEADERS`, `OTEL_EXPORTER_OTLP_METRICS_HEADERS`, or
`OTEL_EXPORTER_OTLP_LOGS_HEADERS`) require TLS
(`https://` for HTTP, or `https://` or a bare `host:port` for gRPC) unless the
endpoint host is a loopback address (`localhost`, `*.localhost`, `127.0.0.0/8`, or
`::1`). Startup fails if a credential header is configured for an unencrypted
non-loopback endpoint.

With `protocol: grpc`, header names may contain only letters, digits, `-`, `_` and
`.`. The log exporter discards the whole of `OTEL_EXPORTER_OTLP_LOGS_HEADERS` if it
holds any other name, and sends `OTEL_EXPORTER_OTLP_HEADERS` instead, so the TLS
check applies to those headers. The metric exporter drops only the invalid entry.

The OTLP/HTTP exporters refuse HTTP redirects rather than following them. Set
`otlp.endpoint` to the direct collector URL. Standard OpenTelemetry HTTP environment
settings for TLS certificates (`OTEL_EXPORTER_OTLP_CERTIFICATE`,
`OTEL_EXPORTER_OTLP_*_CERTIFICATE`, and client key/certificate pairs), timeouts
(`OTEL_EXPORTER_OTLP_TIMEOUT`, `OTEL_EXPORTER_OTLP_*_TIMEOUT`), and proxies
(`HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`) remain in effect.

## Sender registry

```yaml
senders:
  - address: "10.0.0.139"
    name: "office"
```

Each address must be an IPv4 or IPv6 literal without a zone identifier. If upgrading
with hostnames or scoped IPv6 addresses in `senders[].address`, replace them with the
corresponding unscoped source IP addresses before restarting. An invalid address stops
startup.

Surrounding whitespace is ignored. Equivalent IP spellings count as the same address,
including IPv4-mapped IPv6 and the corresponding IPv4 address. Configure each address
only once. Names must be non-empty and unique after lowercasing, and `unknown` is
reserved in any capitalisation. A configured address maps to its trimmed name,
preserving the name's spelling. Every unconfigured address maps to the single
`unknown` value. This is a cardinality control: never derive metric sender names from
IP addresses, SIP identities, or call IDs.

Before upgrading, remove duplicate IP entries and rename senders whose names are
reserved or become identical after trimming and lowercasing. Otherwise, configuration
validation fails and the collector does not start.

With `n` configured names, the sender-name metric cardinality is at most `n + 1`
because `unknown` is always the only fallback. The configuration does not block an
unknown sender; it bounds its telemetry label.

## Logs and resource identity

```yaml
log:
  level: "info"
service:
  name: "rfc6035-2otel"
  version: "dev"
```

`log.level` is `debug`, `info`, `warn`, or `error`. The debug message `SIP datagram
discarded` has a `reason` of `oversized`, `malformed`, or `rejected`; a rejected
request also has its SIP `status`. The listener logs at most once per second for each
reason and status. These records contain no datagram contents or sender identifiers.

`service.name` and `service.version` must be non-empty and become OpenTelemetry
resource attributes. The runtime also sets `service.instance.id` from the hostname,
falling back to `unknown`.
These explicit service values override the same keys from the standard OpenTelemetry
environment; all other `OTEL_RESOURCE_ATTRIBUTES` values are retained.
