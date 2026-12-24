package selfobs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	otelsemconv "go.opentelemetry.io/otel/semconv/v1.43.0"

	"github.com/rknightion/rfc6035-2otel/internal/sendername"
	"github.com/rknightion/rfc6035-2otel/internal/telemetry/semconv"
)

const instrumentationName = "github.com/rknightion/rfc6035-2otel/internal/selfobs"

// collectorName is the exporter's one collector: the pipeline that handles each
// received voice-quality report. One report is one collection.
const collectorName = "reports"

// BuildInfo is immutable build metadata emitted on build_info.
type BuildInfo struct {
	Version   string
	Revision  string
	Date      string
	GoVersion string
}

// Recorder is the narrow self-observability boundary used by SIP handling and
// report export. Methods reject missing or out-of-registry dimensions rather
// than silently creating a new time series.
type Recorder interface {
	RecordDatagram(context.Context, string) error
	RecordReport(context.Context, string, string, string) error
	RecordDuplicate(context.Context, string) error
	RecordResponse(context.Context, int) error
	RecordExport(ctx context.Context, signal, protocol string, count int64, err error) error
	RecordDedupeCacheChange(context.Context, int64)
	RecordCollection(ctx context.Context, duration time.Duration, errorType string) error
}

type recorder struct {
	senders            map[string]string
	datagrams          metric.Int64Counter
	reports            metric.Int64Counter
	collectorErrors    metric.Int64Counter
	duplicates         metric.Int64Counter
	responses          metric.Int64Counter
	logsExported       metric.Int64Counter
	metricsExported    metric.Int64Counter
	dedupeUsage        metric.Int64UpDownCounter
	collectionDuration metric.Float64Histogram
}

// New constructs the fixed signal catalog using a caller-owned meter provider.
// senderNames is the complete finite sender-name registry for this process.
//
// SIP should call RecordDatagram, RecordDuplicate, RecordResponse, and
// RecordDedupeCacheChange. The report-processing path should call RecordReport
// and RecordCollection. The OTLP exporters should call RecordExport when an
// export finishes, whether it succeeded or failed.
func New(meterProvider metric.MeterProvider, build BuildInfo, senderNames []string) (Recorder, error) {
	if meterProvider == nil {
		return nil, errors.New("selfobs: nil meter provider")
	}
	build, err := validateBuildInfo(build)
	if err != nil {
		return nil, err
	}
	senders, err := senderRegistry(senderNames)
	if err != nil {
		return nil, err
	}
	meter := meterProvider.Meter(instrumentationName)
	// Do not set an explicit unit here. The gauge's constant value is
	// dimensionless, but Prometheus compatibility translation renders an
	// explicit OTel unit of "1" as a _ratio suffix. The frozen public series is
	// rfc6035_2otel_build_info, matching the sibling collector's build metric.
	buildInfo, err := meter.Float64ObservableGauge(
		semconv.Rfc60352otelBuildInfoName,
		metric.WithDescription(semconv.Rfc60352otelBuildInfoDescription),
	)
	if err != nil {
		return nil, err
	}
	if _, err := meter.RegisterCallback(func(_ context.Context, observer metric.Observer) error {
		observer.ObserveFloat64(buildInfo, 1, metric.WithAttributes(
			otelsemconv.ServiceVersion(build.Version),
			otelsemconv.VCSRefHeadRevision(build.Revision),
			semconv.Rfc60352otelBuildDateKey.String(build.Date),
			semconv.Rfc60352otelBuildGoVersionKey.String(build.GoVersion),
		))
		return nil
	}, buildInfo); err != nil {
		return nil, err
	}
	newCounter := func(name, unit, description string) (metric.Int64Counter, error) {
		return meter.Int64Counter(name, metric.WithUnit(unit), metric.WithDescription(description))
	}
	datagrams, err := newCounter(semconv.Rfc60352otelDatagramsName, semconv.Rfc60352otelDatagramsUnit, semconv.Rfc60352otelDatagramsDescription)
	if err != nil {
		return nil, err
	}
	reports, err := newCounter(semconv.Rfc60352otelReportsName, semconv.Rfc60352otelReportsUnit, semconv.Rfc60352otelReportsDescription)
	if err != nil {
		return nil, err
	}
	collectorErrors, err := newCounter(semconv.IoM7kniExporterCollectorErrorsName, semconv.IoM7kniExporterCollectorErrorsUnit, semconv.IoM7kniExporterCollectorErrorsDescription)
	if err != nil {
		return nil, err
	}
	duplicates, err := newCounter(semconv.Rfc60352otelDuplicatesName, semconv.Rfc60352otelDuplicatesUnit, semconv.Rfc60352otelDuplicatesDescription)
	if err != nil {
		return nil, err
	}
	responses, err := newCounter(semconv.Rfc60352otelResponsesName, semconv.Rfc60352otelResponsesUnit, semconv.Rfc60352otelResponsesDescription)
	if err != nil {
		return nil, err
	}
	logsExported, err := newCounter(semconv.OtelSdkExporterLogExportedName, semconv.OtelSdkExporterLogExportedUnit, semconv.OtelSdkExporterLogExportedDescription)
	if err != nil {
		return nil, err
	}
	metricsExported, err := newCounter(semconv.OtelSdkExporterMetricDataPointExportedName, semconv.OtelSdkExporterMetricDataPointExportedUnit, semconv.OtelSdkExporterMetricDataPointExportedDescription)
	if err != nil {
		return nil, err
	}
	dedupeUsage, err := meter.Int64UpDownCounter(
		semconv.Rfc60352otelDedupeCacheUsageName,
		metric.WithUnit(semconv.Rfc60352otelDedupeCacheUsageUnit),
		metric.WithDescription(semconv.Rfc60352otelDedupeCacheUsageDescription),
	)
	if err != nil {
		return nil, err
	}
	// One report takes well under a second, so the SDK's default bounds would
	// put every collection in the first bucket.
	collectionDuration, err := meter.Float64Histogram(
		semconv.IoM7kniExporterCollectorDurationName,
		metric.WithUnit(semconv.IoM7kniExporterCollectorDurationUnit),
		metric.WithDescription(semconv.IoM7kniExporterCollectorDurationDescription),
		metric.WithExplicitBucketBoundaries(0.0001, 0.0005, 0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1, 5),
	)
	if err != nil {
		return nil, err
	}
	return &recorder{
		senders: senders, datagrams: datagrams, reports: reports, collectorErrors: collectorErrors,
		duplicates: duplicates, responses: responses, logsExported: logsExported, metricsExported: metricsExported,
		dedupeUsage: dedupeUsage, collectionDuration: collectionDuration,
	}, nil
}

func (r *recorder) RecordDatagram(ctx context.Context, outcome string) error {
	outcome, err := closed("datagram outcome", outcome,
		semconv.Rfc60352otelDatagramOutcomeAccepted.Value.AsString(),
		semconv.Rfc60352otelDatagramOutcomeRejected.Value.AsString(),
		semconv.Rfc60352otelDatagramOutcomeMalformed.Value.AsString(),
	)
	if err != nil {
		return err
	}
	r.datagrams.Add(ctx, 1, metric.WithAttributes(semconv.Rfc60352otelDatagramOutcomeKey.String(outcome)))
	return nil
}
func (r *recorder) RecordReport(ctx context.Context, dialect, reportType, sender string) error {
	dialect, err := closed("report dialect", dialect,
		semconv.ReportDialectStandard.Value.AsString(),
		semconv.ReportDialectPrestandard.Value.AsString(),
	)
	if err != nil {
		return err
	}
	reportType, err = canonical("report type", reportType,
		semconv.ReportTypeVqSessionReport.Value.AsString(),
		semconv.ReportTypeVqIntervalReport.Value.AsString(),
		semconv.ReportTypeVqAlertReport.Value.AsString(),
	)
	if err != nil {
		return err
	}
	sender, err = r.sender(sender)
	if err != nil {
		return err
	}
	r.reports.Add(ctx, 1, metric.WithAttributes(
		semconv.ReportDialectKey.String(dialect),
		semconv.ReportTypeKey.String(reportType),
		semconv.SenderNameKey.String(sender),
	))
	return nil
}
func (r *recorder) RecordDuplicate(ctx context.Context, sender string) error {
	sender, err := r.sender(sender)
	if err != nil {
		return err
	}
	r.duplicates.Add(ctx, 1, metric.WithAttributes(semconv.SenderNameKey.String(sender)))
	return nil
}
func (r *recorder) RecordResponse(ctx context.Context, status int) error {
	var statusAttr attribute.KeyValue
	switch status {
	case 200:
		statusAttr = semconv.ResponseStatusCodeStatus200
	case 405:
		statusAttr = semconv.ResponseStatusCodeStatus405
	case 415:
		statusAttr = semconv.ResponseStatusCodeStatus415
	case 489:
		statusAttr = semconv.ResponseStatusCodeStatus489
	default:
		return fmt.Errorf("selfobs: unsupported response status %d", status)
	}
	r.responses.Add(ctx, 1, metric.WithAttributes(statusAttr))
	return nil
}

// RecordExport counts accepted or failed log records or metric data points
// from a finished export. When exportErr is non-nil, count is recorded with
// error.type.
func (r *recorder) RecordExport(ctx context.Context, signal, protocol string, count int64, exportErr error) error {
	protocol, err := closed("protocol", protocol, "http", "grpc")
	if err != nil {
		return err
	}
	signal, err = closed("signal", signal, "metrics", "logs")
	if err != nil {
		return err
	}
	if count < 0 {
		return errors.New("selfobs: export count must not be negative")
	}
	counter, componentType := r.logsExported, otelsemconv.OTelComponentTypeOtlpHTTPLogExporter
	switch {
	case signal == "logs" && protocol == "grpc":
		componentType = otelsemconv.OTelComponentTypeOtlpGRPCLogExporter
	case signal == "metrics" && protocol == "http":
		counter, componentType = r.metricsExported, otelsemconv.OTelComponentTypeOtlpHTTPMetricExporter
	case signal == "metrics":
		counter, componentType = r.metricsExported, otelsemconv.OTelComponentTypeOtlpGRPCMetricExporter
	}
	// The process has one exporter of each type, so the instance number is 0.
	attrs := []attribute.KeyValue{componentType, otelsemconv.OTelComponentName(componentType.Value.AsString() + "/0")}
	if exportErr != nil {
		attrs = append(attrs, otelsemconv.ErrorType(exportErr))
	}
	counter.Add(ctx, count, metric.WithAttributes(attrs...))
	return nil
}
func (r *recorder) RecordDedupeCacheChange(ctx context.Context, delta int64) {
	r.dedupeUsage.Add(ctx, delta)
}

// RecordCollection records one handled report. errorType is empty when the
// report was processed; otherwise the collection failed and also counts as one
// collector error.
func (r *recorder) RecordCollection(ctx context.Context, duration time.Duration, errorType string) error {
	if duration < 0 {
		return errors.New("selfobs: collection duration must not be negative")
	}
	attrs := []attribute.KeyValue{semconv.IoM7kniExporterCollectorNameKey.String(collectorName)}
	if errorType != "" {
		errorType, err := closed("error type", errorType, "invalid_input", "malformed_datagram", "malformed_sip", "unrecognized_dialect", "invalid_value", "export_failed")
		if err != nil {
			return err
		}
		attrs = append(attrs, otelsemconv.ErrorTypeKey.String(errorType))
		r.collectorErrors.Add(ctx, 1, metric.WithAttributes(attrs...))
	}
	r.collectionDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(attrs...))
	return nil
}

func validateBuildInfo(build BuildInfo) (BuildInfo, error) {
	build.Version, build.Revision = strings.TrimSpace(build.Version), strings.TrimSpace(build.Revision)
	build.Date, build.GoVersion = strings.TrimSpace(build.Date), strings.TrimSpace(build.GoVersion)
	if build.Version == "" || build.Revision == "" || build.Date == "" || build.GoVersion == "" {
		return BuildInfo{}, errors.New("selfobs: complete build info is required")
	}
	return build, nil
}
func senderRegistry(names []string) (map[string]string, error) {
	result := make(map[string]string, len(names))
	for _, name := range names {
		canonical := strings.TrimSpace(name)
		if canonical == "" {
			return nil, errors.New("selfobs: sender name is required")
		}
		key := sendername.Key(canonical)
		if _, duplicate := result[key]; duplicate {
			return nil, fmt.Errorf("selfobs: duplicate sender name %q", canonical)
		}
		result[key] = canonical
	}
	return result, nil
}
func (r *recorder) sender(value string) (string, error) {
	canonical, ok := r.senders[sendername.Key(value)]
	if !ok {
		return "", fmt.Errorf("selfobs: unregistered sender %q", value)
	}
	return canonical, nil
}
func closed(kind, value string, allowed ...string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	for _, candidate := range allowed {
		if value == candidate {
			return value, nil
		}
	}
	return "", fmt.Errorf("selfobs: unsupported %s %q", kind, value)
}
func canonical(kind, value string, allowed ...string) (string, error) {
	value = strings.TrimSpace(value)
	for _, candidate := range allowed {
		if strings.EqualFold(value, candidate) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("selfobs: unsupported %s %q", kind, value)
}
