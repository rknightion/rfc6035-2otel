---
kind: guide
reader: operator
---

# Troubleshooting

## The endpoint retries or reports no successful publish

Check UDP reachability first. The listener accepts only SIP `PUBLISH` with
`Content-Type: application/vq-rtcpxr` and `Event: vq-rtcpxr`:

| SIP response | Meaning |
| --- | --- |
| `200 OK` | SIP request accepted; response includes `SIP-ETag` and a granted `Expires` value. |
| `405 Method Not Allowed` | The request method was not `PUBLISH`. |
| `415 Unsupported Media Type` | The `Content-Type` header was missing or was not `application/vq-rtcpxr`. |
| `489 Bad Event` | The `Event` header was missing or was not `vq-rtcpxr`. |

Use the built-in `--healthcheck <listener-host>:5060` probe from the listener host. It
intentionally expects `405`, so exit status zero verifies a live UDP listener and
response path rather than a successful report upload.

A `200 OK` does not confirm that the report body was parsed or exported. If telemetry
is missing, check for `reject voice-quality report` in the application log and inspect
`io.m7kni.exporter.collector.errors`. Correct an invalid report at the sender.

If a datagram gets no reply or is rejected, enable debug logging and check for
`SIP datagram discarded`. See [Configuration](configuration.md) for the diagnostic
fields and rate limit. Check the sender's request and datagram size for the reported
reason; the diagnostic does not include the packet itself.

## Accepted reports appear only once

This is normal for a retransmission. The listener serves the cached response and omits a
second handler call when `Call-ID` and `CSeq` repeat inside `dedupe_window`. Inspect
`rfc6035_2otel.duplicates` and adjust only after understanding endpoint retry behaviour.

## A quality metric is missing

Missing is meaningful. The exporter does not synthesize a zero for an omitted wire
field, so query for observations rather than assuming a zero-valued series. An unavailable
sentinel or invalid value also produces no observation. Inspect the corresponding
`rfc6035.report.received` log, its `rfc6035.field.*` attributes, and the raw log body to
check the source value. See [Signals](signals.md#call-quality-metric-values) for accepted
values and [log timestamps](signals.md#sender-cardinality-and-logs) when selecting a time range.

Packet loss and discard rate are converted from wire percent to unit fraction; delay and
jitter are converted from wire milliseconds to seconds. Check those units before setting
thresholds. See [Signals](signals.md).

## Metrics or logs are absent from the backend

Verify `otlp.endpoint`, protocol, TLS expectation, and headers. HTTP endpoints receive
`/v1/metrics` and `/v1/logs`; see [Configuration](configuration.md) for accepted
gRPC endpoints. The process records `otel.sdk.exporter.log.exported` and
`otel.sdk.exporter.metric_data_point.exported` with `error.type` when an export fails.
These counters need a working metrics export to reach the backend, so check the
application log for `OpenTelemetry SDK error` if metrics delivery is failing. A
successful health check does not test OTLP delivery. See [Signals](signals.md) for
counter semantics.

## An expected sender label is `unknown`

`senders[].address` is compared to the UDP source address, not a hostname, SIP URI, or
address embedded in the report. Add the exact reporting IP and a stable name to YAML,
then restart. Do not use dynamic sender names to work around the fallback; that defeats
the cardinality bound.
