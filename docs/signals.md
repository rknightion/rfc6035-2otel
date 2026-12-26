---
kind: reference
reader: operator
---

# Signals

This is the public signal contract. The metric names, kinds, units, Prometheus names,
and attributes match `spec/signal-catalog.json`. OTLP backends may render names and
units in their own query syntax; the Prometheus column is the canonical Prometheus
translation, including counter `_total` and seconds suffixes.

## Complete metric catalog

<!-- BEGIN GENERATED SIGNAL CATALOG -->

| OTLP metric | Prometheus name | Kind | Unit | Attributes |
| --- | --- | --- | --- | --- |
| `rfc6035.call.mos_lq` | `rfc6035_call_mos_lq` | histogram | `1` | `rfc6035.report.dialect`, `rfc6035.report.type`, `rfc6035.report.side`, `rfc6035.sender.name` |
| `rfc6035.call.mos_cq` | `rfc6035_call_mos_cq` | histogram | `1` | `rfc6035.report.dialect`, `rfc6035.report.type`, `rfc6035.report.side`, `rfc6035.sender.name` |
| `rfc6035.call.r_factor_lq` | `rfc6035_call_r_factor_lq` | histogram | `1` | `rfc6035.report.dialect`, `rfc6035.report.type`, `rfc6035.report.side`, `rfc6035.sender.name` |
| `rfc6035.call.r_factor_cq` | `rfc6035_call_r_factor_cq` | histogram | `1` | `rfc6035.report.dialect`, `rfc6035.report.type`, `rfc6035.report.side`, `rfc6035.sender.name` |
| `rfc6035.call.packet_loss` | `rfc6035_call_packet_loss` | histogram | `1` | `rfc6035.report.dialect`, `rfc6035.report.type`, `rfc6035.report.side`, `rfc6035.sender.name` |
| `rfc6035.call.discard_rate` | `rfc6035_call_discard_rate` | histogram | `1` | `rfc6035.report.dialect`, `rfc6035.report.type`, `rfc6035.report.side`, `rfc6035.sender.name` |
| `rfc6035.call.round_trip_delay` | `rfc6035_call_round_trip_delay_seconds` | histogram | `s` | `rfc6035.report.dialect`, `rfc6035.report.type`, `rfc6035.report.side`, `rfc6035.sender.name` |
| `rfc6035.call.one_way_delay` | `rfc6035_call_one_way_delay_seconds` | histogram | `s` | `rfc6035.report.dialect`, `rfc6035.report.type`, `rfc6035.report.side`, `rfc6035.sender.name` |
| `rfc6035.call.jitter` | `rfc6035_call_jitter_seconds` | histogram | `s` | `rfc6035.report.dialect`, `rfc6035.report.type`, `rfc6035.report.side`, `rfc6035.sender.name`, `rfc6035.jitter.kind` |
| `rfc6035_2otel.build_info` | `rfc6035_2otel_build_info` | gauge | `1` | `service.version`, `vcs.ref.head.revision`, `rfc6035_2otel.build.date`, `rfc6035_2otel.build.go_version` |
| `rfc6035_2otel.datagrams` | `rfc6035_2otel_datagrams_total` | counter | `{datagram}` | `rfc6035_2otel.datagram.outcome` |
| `rfc6035_2otel.reports` | `rfc6035_2otel_reports_total` | counter | `{report}` | `rfc6035.report.dialect`, `rfc6035.report.type`, `rfc6035.sender.name` |
| `io.m7kni.exporter.collector.errors` | `io_m7kni_exporter_collector_errors_total` | counter | `{error}` | `io.m7kni.exporter.collector.name`, `error.type` |
| `rfc6035_2otel.duplicates` | `rfc6035_2otel_duplicates_total` | counter | `{report}` | `rfc6035.sender.name` |
| `rfc6035_2otel.responses` | `rfc6035_2otel_responses_total` | counter | `{response}` | `rfc6035.response.status_code` |
| `otel.sdk.exporter.log.exported` | `otel_sdk_exporter_log_exported_total` | counter | `{log_record}` | `otel.component.name`, `otel.component.type`, `error.type` |
| `otel.sdk.exporter.metric_data_point.exported` | `otel_sdk_exporter_metric_data_point_exported_total` | counter | `{data_point}` | `otel.component.name`, `otel.component.type`, `error.type` |
| `rfc6035_2otel.dedupe_cache.usage` | `rfc6035_2otel_dedupe_cache_usage` | updowncounter | `{entry}` | none |
| `io.m7kni.exporter.collector.duration` | `io_m7kni_exporter_collector_duration_seconds` | histogram | `s` | `io.m7kni.exporter.collector.name`, `error.type` |

<!-- END GENERATED SIGNAL CATALOG -->

## Shared exporter names

The `io.m7kni.exporter.*` names come from the registry every exporter shares, and the
`otel.sdk.exporter.*` names from the OpenTelemetry semantic conventions. Other services report
them too, and `service.name` is configurable, so keep this collector's series by joining its
build info, as the shipped dashboard and alert do:

```promql
rate(io_m7kni_exporter_collector_errors_total[5m])
  and on (job, service_instance_id) last_over_time(rfc6035_2otel_build_info[5m])
```

The collector has one unit of collection, `reports`: handling one received report.
`io.m7kni.exporter.collector.duration` records every collection and carries `error.type` only
when it failed. Each failed collection also adds one to
`io.m7kni.exporter.collector.errors`. There is no
`io.m7kni.exporter.collector.last_success.timestamp`: reports arrive only when a call is made,
so a quiet phone system would look like a failed collector.

The `otel.sdk.exporter.*` counters count log records and metric data points for which an
export has finished. On an OTLP partial-success response, rejected items are recorded with
`error.type="rejected"` and accepted items omit `error.type`; a partial-success warning
with zero rejected items records the whole batch without `error.type`. Any other export
error records all items in the batch with `error.type`. Successful exports omit
`error.type`. Export errors use the OpenTelemetry error type, which may come from an
error's `ErrorType()` method or its Go type. The exporter does not attach `server.address`
or `server.port` to these counters.

### Renamed metrics

These names changed with no period in which both exist. Update your own queries and alerts;
otherwise they will stop receiving current data after the upgrade.

| Old OTLP name | New OTLP name | Old Prometheus name | New Prometheus name |
| --- | --- | --- | --- |
| `rfc6035_2otel.report.process.duration` | `io.m7kni.exporter.collector.duration` | `rfc6035_2otel_report_process_duration_seconds` | `io_m7kni_exporter_collector_duration_seconds` |
| `rfc6035_2otel.parse_errors` | `io.m7kni.exporter.collector.errors` | `rfc6035_2otel_parse_errors_total` | `io_m7kni_exporter_collector_errors_total` |
| `rfc6035_2otel.export_failures` with `rfc6035_2otel.signal="logs"` | `otel.sdk.exporter.log.exported` with `error.type` | `rfc6035_2otel_export_failures_total` | `otel_sdk_exporter_log_exported_total` |
| `rfc6035_2otel.export_failures` with `rfc6035_2otel.signal="metrics"` | `otel.sdk.exporter.metric_data_point.exported` with `error.type` | `rfc6035_2otel_export_failures_total` | `otel_sdk_exporter_metric_data_point_exported_total` |

The duration metric no longer carries `rfc6035.report.dialect`, and now includes failed
reports. Group it by `io.m7kni.exporter.collector.name` and, for failed reports, `error.type`
instead. The export counters count items where the old counter counted failed export calls.
Filter for a non-empty `error.type` and use `otel.component.type` to distinguish exporters.

## Call-quality metric values

Each accepted source observation records one synchronous histogram. They describe
completed-call observations, not cumulative totals. All call metrics carry
`rfc6035.report.dialect`, `rfc6035.report.type`, `rfc6035.report.side`, and
`rfc6035.sender.name`; `rfc6035.call.jitter` additionally carries
`rfc6035.jitter.kind`.

| OTLP metric | Wire field and wire unit | Exported value |
| --- | --- | --- |
| `rfc6035.call.mos_lq` | `MOSLQ`, score | unchanged score, unit `1` |
| `rfc6035.call.mos_cq` | `MOSCQ`, score | unchanged score, unit `1` |
| `rfc6035.call.r_factor_lq` | `RLQ`, score | unchanged score, unit `1` |
| `rfc6035.call.r_factor_cq` | `RCQ`, score | unchanged score, unit `1` |
| `rfc6035.call.packet_loss` | `NLR`, percent | percent ÷ 100, unit fraction `1` |
| `rfc6035.call.discard_rate` | `JDR`, percent | percent ÷ 100, unit fraction `1` |
| `rfc6035.call.round_trip_delay` | `RTD`, ms | ms ÷ 1000, seconds |
| `rfc6035.call.one_way_delay` | `SOWD`, ms | ms ÷ 1000, seconds |
| `rfc6035.call.jitter` | `IAJ` or `MAJ`, ms | ms ÷ 1000, seconds |

For jitter, `rfc6035.jitter.kind` is `interarrival` for `IAJ` and `mean_absolute` for
`MAJ`. `rfc6035.report.side` is `local` or `remote`. Report type is one of
`VQSessionReport`, `VQIntervalReport`, or `VQAlertReport`; the parser owns dialect
values (`standard`, `prestandard`).

**Absent is not zero.** If the report lacks one of these wire fields, the exporter
records no observation. A zero-valued metric would falsely claim a measurement and must
not be used to represent a missing MOS, loss, delay, or jitter field.

The parser accepts finite, non-negative values. `MOSLQ` and `MOSCQ` must be at most
`5`; `RLQ` and `RCQ` must be at most `120`; `NLR` and `JDR` must be at most `100`.
`12.7` and `127` for MOS, and `127` for R-factor, are unavailable values and do not
produce observations. Other out-of-range or non-finite values are also excluded. The raw
report and parsed field attributes retain these values for inspection.

After upgrading, review dashboards and alerts that relied on unavailable or invalid
values: those values no longer produce observations, so affected series may show no data.

## Collector self-observability values

The self-observability attribute values include:

- `rfc6035_2otel.datagram.outcome`: `accepted`, `rejected`, `malformed`.
- Collection `error.type`: `invalid_input`, `unrecognized_dialect`, `invalid_value`.
- `rfc6035.response.status_code`: `200`, `405`, `415`, `489`.
- `io.m7kni.exporter.collector.name`: `reports`.
- `otel.component.type`: `otlp_http_metric_exporter`, `otlp_http_log_exporter`,
  `otlp_grpc_metric_exporter`, `otlp_grpc_log_exporter`. `otel.component.name` is the type
  followed by `/0`.

## Sender cardinality and logs

`rfc6035.sender.name` is sourced only from `senders[].name`. For `n` configured
senders, its maximum metric cardinality is `n + 1`: every unmatched address collapses
to `unknown`. A call ID, SIP URI, source address, source port, and parsed field values
never become metric attributes.

Each successfully parsed report emits one native OTLP log with event name
`rfc6035.report.received`, severity `INFO`, and the raw report as its body. Its stable
attributes are `rfc6035.report.call_id`, `rfc6035.report.dialect`,
`rfc6035.report.type`, `rfc6035.sender.name`, `client.address`, `client.port`,
`network.transport=udp`, and `network.protocol.name=sip`. Parsed fields are included as
normalized `rfc6035.field.*` log attributes, except credential-like field names.

The log event timestamp uses the first valid RFC 3339 `Timestamps` value in this order:
local `STOP`, local `START`, remote `STOP`, remote `START`. Values are converted to UTC.
If none is valid, the event timestamp is unset; the SDK still records an observed
timestamp. The raw timestamp fields remain in the log attributes and body. Logs may appear
at the report's event time rather than its receipt time, so check your backend's time range
and retention rules when upgrading.

`DialogID` is retained as one `rfc6035.field.dialogid` attribute, including its
parameters. If your queries use separately parsed `DialogID` parameter attributes, update
them to read this full value; those separate attributes are no longer emitted.
