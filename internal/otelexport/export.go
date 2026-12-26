// Package otelexport exports RFC 6035 voice-quality reports as OpenTelemetry
// metrics and logs.
//
// The OpenTelemetry semantic-convention registry has no voice-quality domain,
// so this package uses the documented rfc6035. prefix. Metrics carry only bounded
// dimensions: parser-owned closed-enum report dialect and type, direction, and
// jitter kind. Call IDs, network addresses, SIP identities, parsed field
// values, and other unbounded data are deliberately log-only. A completed call
// is a point observation, so each metric is a synchronous histogram; this
// retains distributions without pretending reports are counters. No traces are
// emitted: a VQ report is not a distributed-trace operation.
package otelexport

import (
	"context"
	"errors"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	otelsemconv "go.opentelemetry.io/otel/semconv/v1.43.0"

	"github.com/rknightion/rfc6035-2otel/internal/telemetry/semconv"
)

const (
	instrumentationName = "github.com/rknightion/rfc6035-2otel/internal/otelexport"
	maxRepeatedSuffix   = 8
)

// Report is the exporter-owned, parser-neutral view of a voice-quality report.
// Nil metric pointers mean that the report did not contain that observation and
// therefore must not produce a zero-valued metric.
type Report struct {
	Dialect       string
	ReportType    string
	CallID        string
	Timestamp     time.Time
	SourceAddress string
	SourcePort    int
	RawReport     string
	Fields        map[string]string

	LocalMOSLQ  *float64
	RemoteMOSLQ *float64
	LocalMOSCQ  *float64
	RemoteMOSCQ *float64

	LocalRFactorLQ  *float64
	RemoteRFactorLQ *float64
	LocalRFactorCQ  *float64
	RemoteRFactorCQ *float64

	LocalPacketLoss   *float64
	RemotePacketLoss  *float64
	LocalDiscardRate  *float64
	RemoteDiscardRate *float64
	LocalRTD          *float64
	RemoteRTD         *float64
	LocalOneWayDelay  *float64
	RemoteOneWayDelay *float64
	LocalIAJ          *float64
	RemoteIAJ         *float64
	LocalMAJ          *float64
	RemoteMAJ         *float64
}

// Exporter owns the synchronous instruments and native OTLP logger used for
// report observations. It is safe for concurrent use.
type Exporter struct {
	logger     log.Logger
	senderName func(string) string

	mosLQ, mosCQ, rFactorLQ, rFactorCQ  metric.Float64Histogram
	packetLoss, discardRate             metric.Float64Histogram
	roundTripDelay, oneWayDelay, jitter metric.Float64Histogram
}

// New creates an exporter using caller-owned providers. This makes resource
// configuration and SDK lifecycle the application's responsibility and permits
// in-memory SDK providers in tests.
func New(meterProvider metric.MeterProvider, loggerProvider log.LoggerProvider, senderNames ...func(string) string) (*Exporter, error) {
	if meterProvider == nil {
		return nil, errors.New("otelexport: nil meter provider")
	}
	if loggerProvider == nil {
		return nil, errors.New("otelexport: nil logger provider")
	}
	meter := meterProvider.Meter(instrumentationName)
	newHistogram := func(name, unit, description string, boundaries []float64) (metric.Float64Histogram, error) {
		return meter.Float64Histogram(
			name,
			metric.WithUnit(unit),
			metric.WithDescription(description),
			metric.WithExplicitBucketBoundaries(boundaries...),
		)
	}
	mosBounds := []float64{1, 1.5, 2, 2.5, 3, 3.5, 3.8, 4, 4.2, 4.4, 5}
	rFactorBounds := []float64{0, 20, 40, 50, 60, 70, 80, 90, 94, 100}
	lossBounds := []float64{0, 0.001, 0.005, 0.01, 0.02, 0.05, 0.1, 0.2, 0.5, 1}
	delayBounds := []float64{0.001, 0.005, 0.01, 0.02, 0.05, 0.1, 0.15, 0.2, 0.3, 0.5, 1}

	mosLQ, err := newHistogram(semconv.CallMosLqName, semconv.CallMosLqUnit, semconv.CallMosLqDescription, mosBounds)
	if err != nil {
		return nil, err
	}
	mosCQ, err := newHistogram(semconv.CallMosCqName, semconv.CallMosCqUnit, semconv.CallMosCqDescription, mosBounds)
	if err != nil {
		return nil, err
	}
	rFactorLQ, err := newHistogram(semconv.CallRFactorLqName, semconv.CallRFactorLqUnit, semconv.CallRFactorLqDescription, rFactorBounds)
	if err != nil {
		return nil, err
	}
	rFactorCQ, err := newHistogram(semconv.CallRFactorCqName, semconv.CallRFactorCqUnit, semconv.CallRFactorCqDescription, rFactorBounds)
	if err != nil {
		return nil, err
	}
	packetLoss, err := newHistogram(semconv.CallPacketLossName, semconv.CallPacketLossUnit, semconv.CallPacketLossDescription, lossBounds)
	if err != nil {
		return nil, err
	}
	discardRate, err := newHistogram(semconv.CallDiscardRateName, semconv.CallDiscardRateUnit, semconv.CallDiscardRateDescription, lossBounds)
	if err != nil {
		return nil, err
	}
	roundTripDelay, err := newHistogram(semconv.CallRoundTripDelayName, semconv.CallRoundTripDelayUnit, semconv.CallRoundTripDelayDescription, delayBounds)
	if err != nil {
		return nil, err
	}
	oneWayDelay, err := newHistogram(semconv.CallOneWayDelayName, semconv.CallOneWayDelayUnit, semconv.CallOneWayDelayDescription, delayBounds)
	if err != nil {
		return nil, err
	}
	jitter, err := newHistogram(semconv.CallJitterName, semconv.CallJitterUnit, semconv.CallJitterDescription, delayBounds)
	if err != nil {
		return nil, err
	}

	senderName := func(string) string { return "unknown" }
	if len(senderNames) > 0 && senderNames[0] != nil {
		senderName = senderNames[0]
	}
	return &Exporter{
		logger: loggerProvider.Logger(instrumentationName), senderName: senderName,
		mosLQ: mosLQ, mosCQ: mosCQ, rFactorLQ: rFactorLQ, rFactorCQ: rFactorCQ,
		packetLoss: packetLoss, discardRate: discardRate,
		roundTripDelay: roundTripDelay, oneWayDelay: oneWayDelay, jitter: jitter,
	}, nil
}

// Export records all present metric observations and exactly one native OTLP
// log record for report. It does not create spans.
func (e *Exporter) Export(ctx context.Context, report Report) {
	base := []attribute.KeyValue{
		semconv.ReportDialectKey.String(boundedDialect(report.Dialect)),
		semconv.ReportTypeKey.String(boundedReportType(report.ReportType)),
		semconv.SenderNameKey.String(e.boundedSenderName(report.SourceAddress)),
	}
	e.recordDirection(ctx, e.mosLQ, report.LocalMOSLQ, base, semconv.ReportSideLocal, 1)
	e.recordDirection(ctx, e.mosLQ, report.RemoteMOSLQ, base, semconv.ReportSideRemote, 1)
	e.recordDirection(ctx, e.mosCQ, report.LocalMOSCQ, base, semconv.ReportSideLocal, 1)
	e.recordDirection(ctx, e.mosCQ, report.RemoteMOSCQ, base, semconv.ReportSideRemote, 1)
	e.recordDirection(ctx, e.rFactorLQ, report.LocalRFactorLQ, base, semconv.ReportSideLocal, 1)
	e.recordDirection(ctx, e.rFactorLQ, report.RemoteRFactorLQ, base, semconv.ReportSideRemote, 1)
	e.recordDirection(ctx, e.rFactorCQ, report.LocalRFactorCQ, base, semconv.ReportSideLocal, 1)
	e.recordDirection(ctx, e.rFactorCQ, report.RemoteRFactorCQ, base, semconv.ReportSideRemote, 1)
	e.recordDirection(ctx, e.packetLoss, report.LocalPacketLoss, base, semconv.ReportSideLocal, 0.01)
	e.recordDirection(ctx, e.packetLoss, report.RemotePacketLoss, base, semconv.ReportSideRemote, 0.01)
	e.recordDirection(ctx, e.discardRate, report.LocalDiscardRate, base, semconv.ReportSideLocal, 0.01)
	e.recordDirection(ctx, e.discardRate, report.RemoteDiscardRate, base, semconv.ReportSideRemote, 0.01)
	e.recordDirection(ctx, e.roundTripDelay, report.LocalRTD, base, semconv.ReportSideLocal, 0.001)
	e.recordDirection(ctx, e.roundTripDelay, report.RemoteRTD, base, semconv.ReportSideRemote, 0.001)
	e.recordDirection(ctx, e.oneWayDelay, report.LocalOneWayDelay, base, semconv.ReportSideLocal, 0.001)
	e.recordDirection(ctx, e.oneWayDelay, report.RemoteOneWayDelay, base, semconv.ReportSideRemote, 0.001)
	e.recordJitter(ctx, report.LocalIAJ, base, semconv.ReportSideLocal, semconv.JitterKindInterarrival)
	e.recordJitter(ctx, report.RemoteIAJ, base, semconv.ReportSideRemote, semconv.JitterKindInterarrival)
	e.recordJitter(ctx, report.LocalMAJ, base, semconv.ReportSideLocal, semconv.JitterKindMeanAbsolute)
	e.recordJitter(ctx, report.RemoteMAJ, base, semconv.ReportSideRemote, semconv.JitterKindMeanAbsolute)

	record := log.Record{}
	if !report.Timestamp.IsZero() {
		record.SetTimestamp(report.Timestamp)
	}
	record.SetEventName(semconv.ReportReceivedEvent)
	record.SetSeverity(log.SeverityInfo)
	record.SetBody(attribute.StringValue(report.RawReport))
	record.AddAttributes(e.logAttributes(report)...)
	e.logger.Emit(ctx, record)
}

func (e *Exporter) recordDirection(ctx context.Context, histogram metric.Float64Histogram, value *float64, base []attribute.KeyValue, side attribute.KeyValue, scale float64) {
	if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) {
		return
	}
	converted := *value * scale
	attrs := append(append([]attribute.KeyValue{}, base...), side)
	histogram.Record(ctx, converted, metric.WithAttributes(attrs...))
}

func (e *Exporter) recordJitter(ctx context.Context, value *float64, base []attribute.KeyValue, side, kind attribute.KeyValue) {
	if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) {
		return
	}
	attrs := append(append([]attribute.KeyValue{}, base...), side, kind)
	e.jitter.Record(ctx, *value/1000, metric.WithAttributes(attrs...))
}

func (e *Exporter) logAttributes(report Report) []attribute.KeyValue {
	attrs := []attribute.KeyValue{
		semconv.ReportCallIDKey.String(report.CallID),
		semconv.ReportDialectKey.String(boundedDialect(report.Dialect)),
		semconv.ReportTypeKey.String(boundedReportType(report.ReportType)),
		semconv.SenderNameKey.String(e.boundedSenderName(report.SourceAddress)),
		otelsemconv.ClientAddress(report.SourceAddress),
		otelsemconv.ClientPort(report.SourcePort),
		otelsemconv.NetworkTransportUDP,
		otelsemconv.NetworkProtocolName("sip"),
	}
	keys := make([]string, 0, len(report.Fields))
	for key := range report.Fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	used := make(map[string]bool, len(keys))
	collisions := make(map[string]int)
	for _, key := range keys {
		if secretField(key) {
			continue
		}
		base := normalizeFieldKey(key)
		normalized := base
		// The first few colliding names gain one "x" per collision. Later ones are
		// numbered, which keeps every name short.
		for used[normalized] {
			collisions[base]++
			if n := collisions[base]; n <= maxRepeatedSuffix {
				normalized = base + "_" + strings.Repeat("x", n)
			} else {
				normalized = base + "_x" + strconv.Itoa(n+1)
			}
		}
		used[normalized] = true
		prefix := string(semconv.FieldKey) + "." + normalized
		attrs = append(attrs, attribute.String(prefix, report.Fields[key]))
		if key != normalized {
			attrs = append(attrs, attribute.String(prefix+".original_key", key))
		}
	}
	return attrs
}

func (e *Exporter) boundedSenderName(address string) string {
	name := strings.TrimSpace(e.senderName(address))
	if name == "" {
		return "unknown"
	}
	return name
}

func boundedDialect(value string) string {
	// The parser owns the closed dialect enum. Do not duplicate its cases here:
	// a measured third dialect must remain a one-file parser change.
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return "unknown"
	}
	return value
}

func boundedReportType(value string) string {
	switch value {
	case semconv.ReportTypeVqSessionReport.Value.AsString(),
		semconv.ReportTypeVqIntervalReport.Value.AsString(),
		semconv.ReportTypeVqAlertReport.Value.AsString():
		return value
	default:
		return semconv.ReportTypeUnknown.Value.AsString()
	}
}

func normalizeFieldKey(key string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(key) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	result := strings.Trim(b.String(), "_")
	if result == "" {
		return "unnamed"
	}
	return result
}

func secretField(key string) bool {
	// Fold every separator, including grouping dots and repeat numbers such as
	// "[2]", so that each word of the name can be matched on its own.
	segments := strings.FieldsFunc(strings.ToLower(key), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	normalized := strings.Join(segments, "_")
	for _, word := range []string{"authorization", "password", "passwd", "secret", "credential", "bearer", "cookie", "api_key", "apikey", "token"} {
		if strings.Contains(normalized, word) {
			return true
		}
	}
	// "auth" must be a whole word, so that names such as "Author" are kept.
	return slices.Contains(segments, "auth")
}
