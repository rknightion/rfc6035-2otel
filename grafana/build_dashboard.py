"""Generate the RFC 6035 operational Dashboard v2 resource."""

from __future__ import annotations

import argparse

from common import ROOT, catalog, dump_json, own_series, write_or_check
from panels import PANEL_REGISTRY

OUT = ROOT / "dashboards" / "rfc6035-2otel.json"
SIGNALS_DOC = ROOT / "docs" / "signals.md"
SIGNALS_START = "<!-- BEGIN GENERATED SIGNAL CATALOG -->"
SIGNALS_END = "<!-- END GENERATED SIGNAL CATALOG -->"

PROMETHEUS = "${ds_prometheus}"
LOKI = "${ds_loki}"
DEFAULT_SERVICE = "rfc6035-2otel"
LOG_FILTER = 'service_name=~`${service_name:regex}`,service_instance_id=~"$site"'
SENDER_LEGEND = "{{service_instance_id}} / {{rfc6035_sender_name}}"
QUALITY_LEGEND = SENDER_LEGEND + " / {{rfc6035_report_side}}"
JITTER_LEGEND = QUALITY_LEGEND + " / {{rfc6035_jitter_kind}}"
QUALITY_LABELS = "service_instance_id, rfc6035_sender_name, rfc6035_report_side"
QUALITY_FILTER = 'service_instance_id=~"$site", rfc6035_sender_name=~"$sender"'
TREND_WINDOW = "24h"

# Display guides, not alert rules. The values are in the exported units:
# MOS score, loss/discard fraction, and seconds for jitter and RTT.
MOS_THRESHOLDS = ((None, "red"), (3.5, "orange"), (4.0, "green"))
LOSS_THRESHOLDS = ((None, "green"), (0.01, "orange"), (0.05, "red"))
JITTER_THRESHOLDS = ((None, "green"), (0.02, "orange"), (0.05, "red"))
RTT_THRESHOLDS = ((None, "green"), (0.15, "orange"), (0.3, "red"))
SHARED_PREFIXES = ("io.m7kni.", "otel.sdk.")
RAW_REPORTS_URL = (
    "/d/rfc6035-2otel?dtab=Raw-Reports&${__url_time_range}"
    "&var-site=${__field.labels.service_instance_id}"
    "&var-sender=${__field.labels.rfc6035_sender_name}"
    "&${service_name:queryparam}&${ds_prometheus:queryparam}&${ds_loki:queryparam}"
)
RAW_REPORTS_FALLBACK_URL = (
    "/d/rfc6035-2otel?dtab=Raw-Reports&${__url_time_range}"
    "&${site:queryparam}&${sender:queryparam}"
    "&${service_name:queryparam}&${ds_prometheus:queryparam}&${ds_loki:queryparam}"
)


def metric_by_name(metrics: list[dict]) -> dict[str, dict]:
    return {metric["name"]: metric for metric in metrics}


def prometheus_label(attribute: str) -> str:
    return attribute.replace(".", "_")


def render_signal_catalog() -> str:
    lines = [
        "| OTLP metric | Prometheus name | Kind | Unit | Attributes |",
        "| --- | --- | --- | --- | --- |",
    ]
    for metric in catalog()["metrics"]:
        attributes = ", ".join(f"`{name}`" for name in metric["attributes"]) or "none"
        lines.append(
            f"| `{metric['name']}` | `{metric['prometheus']}` | "
            f"{metric['kind']} | `{metric['unit']}` | {attributes} |"
        )
    return "\n".join(lines)


def render_signals_doc() -> str:
    current = SIGNALS_DOC.read_text(encoding="utf-8")
    before, separator, remainder = current.partition(SIGNALS_START)
    if not separator:
        raise SystemExit(f"missing generated marker: {SIGNALS_START}")
    _, separator, after = remainder.partition(SIGNALS_END)
    if not separator:
        raise SystemExit(f"missing generated marker: {SIGNALS_END}")
    return before + SIGNALS_START + "\n\n" + render_signal_catalog() + "\n\n" + SIGNALS_END + after


def datasource_variable(name: str, label: str, plugin_id: str, default: str) -> dict:
    return {
        "kind": "DatasourceVariable",
        "spec": {
            "name": name,
            "label": label,
            "pluginId": plugin_id,
            "current": {"text": default, "value": default},
            "options": [],
            "multi": False,
            "includeAll": False,
            "allowCustomValue": True,
            "hide": "dontHide",
            "refresh": "onDashboardLoad",
            "regex": "",
            "skipUrlSync": False,
        },
    }


def query_variable(name: str, label: str, query: str, *, hidden: bool = False) -> dict:
    return {
        "kind": "QueryVariable",
        "spec": {
            "name": name,
            "label": label,
            "hide": "hideVariable" if hidden else "dontHide",
            "query": {
                "kind": "DataQuery",
                "version": "v0",
                "group": "",
                "datasource": {"name": PROMETHEUS},
                "spec": {"query": query, "refId": name},
            },
            "current": {"text": "", "value": ""} if hidden else {"text": "All", "value": "$__all"},
            "options": [],
            "multi": not hidden,
            "includeAll": not hidden,
            "allowCustomValue": not hidden,
            "refresh": "onTimeRangeChanged",
            "regex": "",
            "skipUrlSync": hidden,
            "sort": "disabled" if hidden else "alphabeticalAsc",
            **({} if hidden else {"allValue": ".*"}),
        },
    }


def data_query(
    datasource: str, expr: str, *, ref_id: str, instant: bool, fmt: str, legend: str
) -> dict:
    return {
        "kind": "DataQuery",
        "version": "v0",
        "group": "loki" if datasource == LOKI else "",
        "datasource": {"name": datasource},
        "spec": {
            "expr": expr,
            "refId": ref_id,
            "instant": instant,
            "range": not instant,
            "legendFormat": legend,
            "format": fmt,
        },
    }


def panel_query(
    datasource: str,
    expr: str,
    *,
    ref_id: str = "A",
    instant: bool = False,
    fmt: str = "time_series",
    legend: str = "",
) -> dict:
    return {
        "kind": "PanelQuery",
        "spec": {
            "refId": ref_id,
            "hidden": False,
            "datasource": {"uid": datasource},
            "query": data_query(
                datasource, expr, ref_id=ref_id, instant=instant, fmt=fmt, legend=legend
            ),
        },
    }


def raw_link() -> dict:
    return {"title": "Open raw reports", "url": RAW_REPORTS_FALLBACK_URL, "targetBlank": False}


def panel_element_name(panel_id: int) -> str:
    return f"panel-{panel_id}"


def panel(
    key: str,
    queries: list[dict],
    *,
    description: str,
    viz: str = "timeseries",
    unit: str = "short",
    field_link: bool = False,
    thresholds: tuple[tuple[float | None, str], ...] = (),
) -> tuple[str, dict]:
    panel_id, title, _ = PANEL_REGISTRY[key]
    defaults: dict = {"unit": unit}
    if viz not in {"logs", "table"}:
        defaults["noValue"] = "No data"
    if thresholds:
        defaults["thresholds"] = {
            "mode": "absolute",
            "steps": [{"value": value, "color": color} for value, color in thresholds],
        }
        if viz == "timeseries":
            defaults["custom"] = {"thresholdsStyle": {"mode": "line"}}
        else:
            defaults["color"] = {"mode": "thresholds"}
    if field_link:
        defaults["links"] = [
            {"title": "Open matching raw reports", "url": RAW_REPORTS_URL, "targetBlank": False}
        ]
    return (
        panel_element_name(panel_id),
        {
            "kind": "Panel",
            "spec": {
                "id": panel_id,
                "title": title,
                "description": description,
                "links": [raw_link()] if field_link else [],
                "data": {
                    "kind": "QueryGroup",
                    "spec": {"queries": queries, "queryOptions": {}, "transformations": []},
                },
                "vizConfig": {
                    "kind": "VizConfig",
                    "group": viz,
                    "version": "12.1.0",
                    "spec": {"options": {}, "fieldConfig": {"defaults": defaults, "overrides": []}},
                },
            },
        },
    )


def quality_p95(metric: str, extra_labels: str = "", *, window: str = "$__range") -> str:
    labels = f"{QUALITY_LABELS}{', ' + extra_labels if extra_labels else ''}"
    return (
        f"histogram_quantile(0.95, sum by (le, {labels}) "
        f"(increase({metric}_bucket{{{QUALITY_FILTER}}}[{window}]))) "
        f"and on ({labels}) sum by ({labels}) (increase({metric}_count{{{QUALITY_FILTER}}}[{window}])) > 0"
    )


def quality_mean(metric: str, extra_labels: str = "", *, window: str = "$__range") -> str:
    labels = f"{QUALITY_LABELS}{', ' + extra_labels if extra_labels else ''}"
    return (
        f"(sum by ({labels}) (increase({metric}_sum{{{QUALITY_FILTER}}}[{window}])) / "
        f"sum by ({labels}) (increase({metric}_count{{{QUALITY_FILTER}}}[{window}]))) "
        f"and on ({labels}) sum by ({labels}) (increase({metric}_count{{{QUALITY_FILTER}}}[{window}])) > 0"
    )


def quality_trend_p95(metric: str, extra_labels: str = "") -> str:
    return quality_p95(metric, extra_labels, window=TREND_WINDOW)


def quality_trend_mean(metric: str, extra_labels: str = "") -> str:
    return quality_mean(metric, extra_labels, window=TREND_WINDOW)


def selection_filter(metric: dict) -> str:
    filters = ['service_instance_id=~"$site"']
    if "rfc6035.sender.name" in metric["attributes"]:
        filters.append('rfc6035_sender_name=~"$sender"')
    return ", ".join(filters)


def metric_expr(metric: dict) -> str:
    name = metric["prometheus"]
    labels = ", ".join(prometheus_label(attribute) for attribute in metric["attributes"])
    selector = selection_filter(metric)

    def rate(series: str) -> str:
        expr = f"rate({series}{{{selector}}}[5m])"
        return own_series(expr, "5m") if metric["name"].startswith(SHARED_PREFIXES) else expr

    if metric["kind"] == "histogram":
        return f"histogram_quantile(0.95, sum by (le{', ' if labels else ''}{labels}) ({rate(name + '_bucket')}))"
    if metric["kind"] == "counter":
        return f"sum by ({labels}) ({rate(name)})" if labels else f"sum({rate(name)})"
    return f"{name}{{{selector}}}"


def grid_row(title: str, panel_keys: list[str], *, conditional: dict | None = None) -> dict:
    items = []
    width = 24 // min(4, len(panel_keys))
    for index, key in enumerate(panel_keys):
        items.append(
            {
                "kind": "GridLayoutItem",
                "spec": {
                    "x": (index % 4) * width,
                    "y": (index // 4) * 7,
                    "width": width,
                    "height": 7,
                    "element": {
                        "kind": "ElementReference",
                        "name": panel_element_name(PANEL_REGISTRY[key][0]),
                    },
                },
            }
        )
    spec: dict = {
        "title": title,
        "collapse": False,
        "layout": {"kind": "GridLayout", "spec": {"items": items}},
    }
    if conditional:
        spec["conditionalRendering"] = conditional
    return {"kind": "RowsLayoutRow", "spec": spec}


def tab(title: str, rows: list[dict]) -> dict:
    return {
        "kind": "TabsLayoutTab",
        "spec": {"title": title, "layout": {"kind": "RowsLayout", "spec": {"rows": rows}}},
    }


def render() -> dict:
    metrics = metric_by_name(catalog()["metrics"])
    failed_logs, failed_points = (
        f'increase({metrics[name]["prometheus"]}{{error_type!="",service_instance_id=~"$site"}}[$__range])'
        for name in (
            "otel.sdk.exporter.log.exported",
            "otel.sdk.exporter.metric_data_point.exported",
        )
    )
    elements = dict(
        [
            panel(
                "reports-exact",
                [
                    panel_query(
                        LOKI,
                        f'sum(count_over_time({{{LOG_FILTER}}} | event_name=`rfc6035.report.received` | rfc6035_sender_name=~"$sender" [$__range]))',
                        instant=True,
                        legend="Received reports",
                    )
                ],
                description="Counts received report logs in the selected time range, not an estimate from metrics.",
                viz="stat",
                unit="short",
            ),
            panel(
                "reporting-handsets",
                [
                    panel_query(
                        LOKI,
                        f'count(sum by (rfc6035_sender_name) (count_over_time({{{LOG_FILTER}}} | event_name=`rfc6035.report.received` | rfc6035_sender_name=~"$sender" [$__range])))',
                        instant=True,
                        legend="Reporting sender names",
                    )
                ],
                description="Counts distinct sender names with a received report log in the selected range. Unconfigured senders share one name.",
                viz="stat",
                unit="short",
            ),
            panel(
                "mos-lq-mean",
                [
                    panel_query(
                        PROMETHEUS,
                        quality_mean(metrics["rfc6035.call.mos_lq"]["prometheus"]),
                        instant=True,
                        legend=QUALITY_LEGEND,
                    )
                ],
                description="Mean listening quality score by site, sender and report side for the selected range. Higher is better.",
                thresholds=MOS_THRESHOLDS,
                viz="stat",
                unit="none",
                field_link=True,
            ),
            panel(
                "mos-lq-p95",
                [
                    panel_query(
                        PROMETHEUS,
                        quality_p95(metrics["rfc6035.call.mos_lq"]["prometheus"]),
                        instant=True,
                        legend=QUALITY_LEGEND,
                    )
                ],
                description="95th percentile listening quality score for the selected range. This is the upper tail of reported scores, not the worst calls.",
                thresholds=MOS_THRESHOLDS,
                viz="stat",
                unit="none",
                field_link=True,
            ),
            panel(
                "packet-loss-p95",
                [
                    panel_query(
                        PROMETHEUS,
                        quality_p95(metrics["rfc6035.call.packet_loss"]["prometheus"]),
                        instant=True,
                        legend=QUALITY_LEGEND,
                    )
                ],
                description="95th percentile network packet loss in the selected range, by site, sender and report side.",
                thresholds=LOSS_THRESHOLDS,
                viz="stat",
                unit="percentunit",
                field_link=True,
            ),
            panel(
                "unknown-sender-reports",
                [
                    panel_query(
                        PROMETHEUS,
                        f'sum(increase({metrics["rfc6035_2otel.reports"]["prometheus"]}{{rfc6035_sender_name="unknown",service_instance_id=~"$site"}}[$__range]))',
                        instant=True,
                        legend="Unknown-sender reports",
                    )
                ],
                description="Reports from UDP source addresses absent from the sender registry for the selected sites and time range.",
                viz="stat",
                unit="short",
            ),
            panel(
                "export-failures",
                [
                    panel_query(
                        PROMETHEUS,
                        f"sum({own_series(f'{failed_logs} or {failed_points}', '$__range')})",
                        instant=True,
                        legend="Failed exports",
                    )
                ],
                description="Failed log records and metric data points from this collector in the selected range.",
                viz="stat",
                unit="short",
            ),
            panel(
                "rtt-p95",
                [
                    panel_query(
                        PROMETHEUS,
                        quality_p95(metrics["rfc6035.call.round_trip_delay"]["prometheus"]),
                        instant=True,
                        legend=QUALITY_LEGEND,
                    )
                ],
                description="95th percentile round-trip delay for the selected range, by site, sender and report side.",
                thresholds=RTT_THRESHOLDS,
                viz="stat",
                unit="s",
                field_link=True,
            ),
            panel(
                "jitter-p95",
                [
                    panel_query(
                        PROMETHEUS,
                        quality_p95(
                            metrics["rfc6035.call.jitter"]["prometheus"], "rfc6035_jitter_kind"
                        ),
                        instant=True,
                        legend=JITTER_LEGEND,
                    )
                ],
                description="95th percentile jitter for the selected range. Interarrival and mean absolute jitter are separate series.",
                thresholds=JITTER_THRESHOLDS,
                viz="stat",
                unit="s",
                field_link=True,
            ),
            panel(
                "handset-quality",
                [
                    panel_query(
                        PROMETHEUS,
                        quality_p95(metrics["rfc6035.call.mos_lq"]["prometheus"]),
                        instant=True,
                        legend=QUALITY_LEGEND,
                    )
                ],
                description="Compare 95th percentile listening quality scores between reporting handsets and report sides.",
                thresholds=MOS_THRESHOLDS,
                viz="bargauge",
                unit="none",
                field_link=True,
            ),
            panel(
                "mos-lq-trend",
                [
                    panel_query(
                        PROMETHEUS,
                        quality_trend_mean(metrics["rfc6035.call.mos_lq"]["prometheus"]),
                        legend="Mean: " + QUALITY_LEGEND,
                    ),
                    panel_query(
                        PROMETHEUS,
                        quality_trend_p95(metrics["rfc6035.call.mos_lq"]["prometheus"]),
                        ref_id="B",
                        legend="p95: " + QUALITY_LEGEND,
                    ),
                ],
                description="Rolling 24-hour mean and 95th percentile listening quality scores. Higher is better.",
                thresholds=MOS_THRESHOLDS,
                unit="none",
                field_link=True,
            ),
            panel(
                "mos-cq-trend",
                [
                    panel_query(
                        PROMETHEUS,
                        quality_trend_mean(metrics["rfc6035.call.mos_cq"]["prometheus"]),
                        legend="Mean: " + QUALITY_LEGEND,
                    ),
                    panel_query(
                        PROMETHEUS,
                        quality_trend_p95(metrics["rfc6035.call.mos_cq"]["prometheus"]),
                        ref_id="B",
                        legend="p95: " + QUALITY_LEGEND,
                    ),
                ],
                description="Rolling 24-hour mean and 95th percentile conversational quality scores. Higher is better.",
                thresholds=MOS_THRESHOLDS,
                unit="none",
                field_link=True,
            ),
            panel(
                "packet-loss-trend",
                [
                    panel_query(
                        PROMETHEUS,
                        quality_trend_p95(metrics["rfc6035.call.packet_loss"]["prometheus"]),
                        legend=QUALITY_LEGEND,
                    )
                ],
                description="Rolling 24-hour 95th percentile network packet loss. No series appears until there are samples.",
                thresholds=LOSS_THRESHOLDS,
                unit="percentunit",
                field_link=True,
            ),
            panel(
                "jitter-trend",
                [
                    panel_query(
                        PROMETHEUS,
                        quality_trend_p95(
                            metrics["rfc6035.call.jitter"]["prometheus"], "rfc6035_jitter_kind"
                        ),
                        legend=JITTER_LEGEND,
                    )
                ],
                description="Rolling 24-hour 95th percentile jitter, separated by measurement kind and report side.",
                thresholds=JITTER_THRESHOLDS,
                unit="s",
                field_link=True,
            ),
            panel(
                "rtt-trend",
                [
                    panel_query(
                        PROMETHEUS,
                        quality_trend_p95(metrics["rfc6035.call.round_trip_delay"]["prometheus"]),
                        legend=QUALITY_LEGEND,
                    )
                ],
                description="Rolling 24-hour 95th percentile round-trip delay. Higher values mean longer round trips.",
                thresholds=RTT_THRESHOLDS,
                unit="s",
                field_link=True,
            ),
            panel(
                "report-volume",
                [
                    panel_query(
                        PROMETHEUS,
                        f"sum by (service_instance_id, rfc6035_sender_name) (increase({metrics['rfc6035_2otel.reports']['prometheus']}{{{QUALITY_FILTER}}}[{TREND_WINDOW}]))",
                        legend=SENDER_LEGEND,
                    )
                ],
                description="Estimated reports per site and sender in a rolling 24-hour window, from the report counter.",
                unit="short",
                field_link=True,
            ),
            panel(
                "raw-reports",
                [
                    panel_query(
                        LOKI,
                        f'{{{LOG_FILTER}}} | event_name="rfc6035.report.received" | rfc6035_sender_name=~"$sender"',
                        fmt="logs",
                    )
                ],
                description="Received report logs for the selected log service, sites, senders and time range.",
                viz="logs",
                unit="short",
            ),
            panel(
                "r-factor-lq",
                [
                    panel_query(
                        PROMETHEUS,
                        quality_p95(metrics["rfc6035.call.r_factor_lq"]["prometheus"]),
                        instant=True,
                        legend=QUALITY_LEGEND,
                    )
                ],
                description="95th percentile listening R-factor in the selected range. Higher scores indicate better listening quality.",
                viz="bargauge",
                unit="none",
                field_link=True,
            ),
            panel(
                "r-factor-cq",
                [
                    panel_query(
                        PROMETHEUS,
                        quality_p95(metrics["rfc6035.call.r_factor_cq"]["prometheus"]),
                        instant=True,
                        legend=QUALITY_LEGEND,
                    )
                ],
                description="95th percentile conversational R-factor in the selected range. Higher scores indicate better conversational quality.",
                viz="bargauge",
                unit="none",
                field_link=True,
            ),
            panel(
                "discard-rate",
                [
                    panel_query(
                        PROMETHEUS,
                        quality_p95(metrics["rfc6035.call.discard_rate"]["prometheus"]),
                        instant=True,
                        legend=QUALITY_LEGEND,
                    )
                ],
                description="95th percentile jitter-buffer discard rate for the selected range, separate from network packet loss.",
                thresholds=LOSS_THRESHOLDS,
                viz="bargauge",
                unit="percentunit",
                field_link=True,
            ),
            panel(
                "dialect-breakdown",
                [
                    panel_query(
                        PROMETHEUS,
                        metric_expr(metrics["rfc6035_2otel.reports"]),
                        legend="{{rfc6035_report_dialect}} / {{rfc6035_report_type}} / {{rfc6035_sender_name}}",
                    )
                ],
                description="Report rate by SIP report dialect for the selected sites and senders, using a five-minute rate.",
                unit="ops",
            ),
            panel(
                "report-type-breakdown",
                [
                    panel_query(
                        PROMETHEUS,
                        f"sum by (rfc6035_report_type) (increase({metrics['rfc6035_2otel.reports']['prometheus']}{{{QUALITY_FILTER}}}[$__range]))",
                        instant=True,
                        legend="{{rfc6035_report_type}}",
                    )
                ],
                description="Estimated number of reports for each report type in the selected range, from the report counter.",
                viz="bargauge",
                unit="short",
            ),
            panel(
                "endpoint-side-breakdown",
                [
                    panel_query(
                        PROMETHEUS,
                        quality_p95(
                            metrics["rfc6035.call.jitter"]["prometheus"], "rfc6035_jitter_kind"
                        ),
                        instant=True,
                        legend=JITTER_LEGEND,
                    )
                ],
                description="Compare 95th percentile jitter at the local and remote endpoints for each handset and jitter kind.",
                thresholds=JITTER_THRESHOLDS,
                viz="bargauge",
                unit="s",
                field_link=True,
            ),
            panel(
                "one-way-delay",
                [
                    panel_query(
                        PROMETHEUS,
                        quality_p95(metrics["rfc6035.call.one_way_delay"]["prometheus"]),
                        instant=True,
                        legend=QUALITY_LEGEND,
                    )
                ],
                description="95th percentile one-way delay in the selected range. This row appears only when the selection has this metric.",
                viz="bargauge",
                unit="s",
                field_link=True,
            ),
            panel(
                "build-info",
                [
                    panel_query(
                        PROMETHEUS,
                        metric_expr(metrics["rfc6035_2otel.build_info"]),
                        instant=True,
                        fmt="table",
                    )
                ],
                description="Collector version, revision, build date and Go version for each selected instance.",
                viz="table",
            ),
            panel(
                "datagrams",
                [
                    panel_query(
                        PROMETHEUS,
                        metric_expr(metrics["rfc6035_2otel.datagrams"]),
                        legend="{{rfc6035_2otel_datagram_outcome}}",
                    )
                ],
                description="Per-second rate of accepted, rejected and malformed SIP datagrams. Malformed includes oversized datagrams.",
                unit="ops",
            ),
            panel(
                "reports",
                [
                    panel_query(
                        PROMETHEUS,
                        metric_expr(metrics["rfc6035_2otel.reports"]),
                        legend="{{rfc6035_report_dialect}} / {{rfc6035_report_type}} / {{rfc6035_sender_name}}",
                    )
                ],
                description="Per-second rate of parsed reports by dialect, report type and sender name.",
                unit="ops",
            ),
            panel(
                "collector-errors",
                [
                    panel_query(
                        PROMETHEUS,
                        metric_expr(metrics["io.m7kni.exporter.collector.errors"]),
                        legend="{{io_m7kni_exporter_collector_name}} / {{error_type}}",
                    )
                ],
                description="Per-second rate of report collection errors from this collector, grouped by error type.",
                unit="ops",
            ),
            panel(
                "duplicates",
                [
                    panel_query(
                        PROMETHEUS,
                        metric_expr(metrics["rfc6035_2otel.duplicates"]),
                        legend="{{rfc6035_sender_name}}",
                    )
                ],
                description="Per-second rate of SIP retransmissions served from the deduplication cache, by sender.",
                unit="ops",
            ),
            panel(
                "responses",
                [
                    panel_query(
                        PROMETHEUS,
                        metric_expr(metrics["rfc6035_2otel.responses"]),
                        legend="SIP {{rfc6035_response_status_code}}",
                    )
                ],
                description="Per-second rate of SIP replies successfully sent, grouped by status code.",
                unit="ops",
            ),
            panel(
                "dedupe-cache-usage",
                [
                    panel_query(
                        PROMETHEUS,
                        metric_expr(metrics["rfc6035_2otel.dedupe_cache.usage"]),
                        legend="{{service_instance_id}}",
                    )
                ],
                description="Current retransmission cache entries for each selected collector instance.",
            ),
            panel(
                "collection-duration",
                [
                    panel_query(
                        PROMETHEUS,
                        metric_expr(metrics["io.m7kni.exporter.collector.duration"]),
                        legend="{{io_m7kni_exporter_collector_name}} / {{error_type}}",
                    )
                ],
                description="95th percentile time to process incoming reports, over a rolling five-minute window.",
                unit="s",
            ),
            panel(
                "collector-export-failures",
                [
                    panel_query(
                        PROMETHEUS,
                        f"sum by (service_instance_id, otel_component_type) ({own_series(failed_logs, '$__range')})",
                        instant=True,
                        legend="Logs: {{service_instance_id}} / {{otel_component_type}}",
                    ),
                    panel_query(
                        PROMETHEUS,
                        f"sum by (service_instance_id, otel_component_type) ({own_series(failed_points, '$__range')})",
                        ref_id="B",
                        instant=True,
                        legend="Metrics: {{service_instance_id}} / {{otel_component_type}}",
                    ),
                ],
                description="Failed log records and metric data points in the selected range, shown separately by site and exporter type.",
                viz="bargauge",
                unit="short",
            ),
        ]
    )
    one_way_condition = {
        "kind": "ConditionalRenderingGroup",
        "spec": {
            "visibility": "show",
            "condition": "and",
            "items": [
                {
                    "kind": "ConditionalRenderingVariable",
                    "spec": {"variable": "has_one_way_delay", "operator": "matches", "value": ".+"},
                }
            ],
        },
    }
    primary_row_titles = {
        "Operations": "Operational summary",
        "Call quality": "Quality by site and handset",
        "Raw Reports": "Received RFC 6035 reports",
        "Diagnostics": "Quality diagnostics",
        "Collector": "Collector self-observability",
    }
    panel_keys_by_tab: dict[str, list[str]] = {title: [] for title in primary_row_titles}
    # Registry order sets the panel order within each tab.
    for key, (_, _, tab_title) in PANEL_REGISTRY.items():
        panel_keys_by_tab[tab_title].append(key)

    one_way_key = "one-way-delay"
    tabs = []
    for title, row_title in primary_row_titles.items():
        keys = panel_keys_by_tab[title]
        rows = [grid_row(row_title, [key for key in keys if key != one_way_key])]
        if one_way_key in keys:
            rows.append(grid_row("One-way delay", [one_way_key], conditional=one_way_condition))
        tabs.append(tab(title, rows))

    return {
        "apiVersion": "dashboard.grafana.app/v2",
        "kind": "Dashboard",
        "metadata": {"name": "rfc6035-2otel"},
        "spec": {
            "title": "RFC 6035 voice quality",
            "description": "Operational quality and collector health for RFC 6035 reports. Generated by grafana/build_dashboard.py.",
            "tags": ["rfc6035", "generated"],
            "annotations": [],
            "links": [],
            "preload": False,
            "cursorSync": "Crosshair",
            "timeSettings": {
                "from": "now-6h",
                "to": "now",
                "autoRefresh": "1m",
                "autoRefreshIntervals": ["10s", "30s", "1m", "5m", "15m", "1h"],
                "timezone": "browser",
                "hideTimepicker": False,
                "fiscalYearStartMonth": 0,
            },
            "variables": [
                datasource_variable(
                    "ds_prometheus", "Prometheus", "prometheus", "grafanacloud-prom"
                ),
                datasource_variable("ds_loki", "Loki", "loki", "grafanacloud-logs"),
                {
                    "kind": "TextVariable",
                    "spec": {
                        "name": "service_name",
                        "label": "Log service name",
                        "description": "Match the collector's configured service.name for report logs.",
                        "hide": "dontHide",
                        "skipUrlSync": False,
                        "query": DEFAULT_SERVICE,
                        "current": {"text": DEFAULT_SERVICE, "value": DEFAULT_SERVICE},
                    },
                },
                query_variable(
                    "site",
                    "Site",
                    f"label_values({metrics['rfc6035_2otel.reports']['prometheus']}, service_instance_id)",
                ),
                query_variable(
                    "sender",
                    "Sender",
                    f'label_values({metrics["rfc6035_2otel.reports"]["prometheus"]}{{service_instance_id=~"$site"}}, rfc6035_sender_name)',
                ),
                query_variable(
                    "has_one_way_delay",
                    "has_one_way_delay",
                    'label_values(rfc6035_call_one_way_delay_seconds_count{service_instance_id=~"$site",rfc6035_sender_name=~"$sender"}, __name__)',
                    hidden=True,
                ),
            ],
            "elements": elements,
            "layout": {
                "kind": "TabsLayout",
                "spec": {"tabs": tabs},
            },
        },
    }


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--check", action="store_true")
    args = parser.parse_args()
    write_or_check(OUT, dump_json(render()), args.check)
    write_or_check(SIGNALS_DOC, render_signals_doc(), args.check)
    print(f"dashboard coverage: {len(catalog()['metrics'])} catalog metrics")


if __name__ == "__main__":
    main()
