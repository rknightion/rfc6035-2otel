package selfobs

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"gopkg.in/yaml.v3"

	"github.com/rknightion/rfc6035-2otel/internal/telemetry/semconv"
)

type registryMetricsFile struct {
	Groups []struct {
		Type       string `yaml:"type"`
		MetricName string `yaml:"metric_name"`
		Instrument string `yaml:"instrument"`
		Unit       string `yaml:"unit"`
		Attributes []struct {
			Ref string `yaml:"ref"`
		} `yaml:"attributes"`
	} `yaml:"groups"`
}

func TestRecorderMatchesRegistryAndSemconv(t *testing.T) {
	regData, err := os.ReadFile(filepath.Join("..", "..", "telemetry", "registry", "metrics.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var reg registryMetricsFile
	if err := yaml.Unmarshal(regData, &reg); err != nil {
		t.Fatal(err)
	}

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	recorder, err := New(provider, BuildInfo{
		Version: "v1.2.3", Revision: "abc123", Date: "2026-08-12", GoVersion: "go1.27.4",
	}, []string{"deskie"})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if err := recorder.RecordDatagram(ctx, "accepted"); err != nil {
		t.Fatal(err)
	}
	if err := recorder.RecordReport(ctx, "standard", "VQSessionReport", "deskie"); err != nil {
		t.Fatal(err)
	}
	if err := recorder.RecordParseError(ctx, "invalid_input"); err != nil {
		t.Fatal(err)
	}
	if err := recorder.RecordDuplicate(ctx, "deskie"); err != nil {
		t.Fatal(err)
	}
	if err := recorder.RecordResponse(ctx, 200); err != nil {
		t.Fatal(err)
	}
	if err := recorder.RecordExportFailure(ctx, "metrics"); err != nil {
		t.Fatal(err)
	}
	recorder.RecordDedupeCacheChange(ctx, 1)
	if err := recorder.RecordProcessDuration(ctx, "standard", time.Millisecond); err != nil {
		t.Fatal(err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatal(err)
	}
	emitted := selfobsMetrics(rm)

	semconvMetrics := map[string]string{
		semconv.Rfc60352otelBuildInfoName:             semconv.Rfc60352otelBuildInfoUnit,
		semconv.Rfc60352otelDatagramsName:             semconv.Rfc60352otelDatagramsUnit,
		semconv.Rfc60352otelReportsName:               semconv.Rfc60352otelReportsUnit,
		semconv.Rfc60352otelParseErrorsName:           semconv.Rfc60352otelParseErrorsUnit,
		semconv.Rfc60352otelDuplicatesName:            semconv.Rfc60352otelDuplicatesUnit,
		semconv.Rfc60352otelResponsesName:             semconv.Rfc60352otelResponsesUnit,
		semconv.Rfc60352otelExportFailuresName:        semconv.Rfc60352otelExportFailuresUnit,
		semconv.Rfc60352otelDedupeCacheUsageName:      semconv.Rfc60352otelDedupeCacheUsageUnit,
		semconv.Rfc60352otelReportProcessDurationName: semconv.Rfc60352otelReportProcessDurationUnit,
	}

	regCount := 0
	for _, g := range reg.Groups {
		if g.Type != "metric" || !strings.HasPrefix(g.MetricName, "rfc6035_2otel.") {
			continue
		}
		regCount++
		unit, ok := semconvMetrics[g.MetricName]
		if !ok {
			t.Fatalf("missing generated semconv constant for %s", g.MetricName)
		}
		if unit != g.Unit {
			t.Fatalf("%s semconv unit = %q, registry = %q", g.MetricName, unit, g.Unit)
		}
		m, ok := emitted[g.MetricName]
		if !ok {
			t.Fatalf("recorder did not emit registry metric %s", g.MetricName)
		}
		// build_info leaves the OTel SDK instrument unit unset so Prometheus does not append _ratio.
		if g.MetricName != semconv.Rfc60352otelBuildInfoName && m.Unit != g.Unit {
			t.Fatalf("%s emitted unit = %q, registry = %q", g.MetricName, m.Unit, g.Unit)
		}

		wantAttrs := make([]string, 0, len(g.Attributes))
		for _, a := range g.Attributes {
			wantAttrs = append(wantAttrs, a.Ref)
		}
		slices.Sort(wantAttrs)

		gotAttrs := firstPointAttributeKeys(t, g.MetricName, m.Data)
		if !reflect.DeepEqual(gotAttrs, wantAttrs) {
			t.Fatalf("%s emitted attrs %v != registry %v", g.MetricName, gotAttrs, wantAttrs)
		}
	}
	if len(emitted) != regCount {
		t.Fatalf("emitted %d selfobs metrics, registry defines %d", len(emitted), regCount)
	}
}

func firstPointAttributeKeys(t *testing.T, name string, data metricdata.Aggregation) []string {
	t.Helper()
	var set attribute.Set
	switch d := data.(type) {
	case metricdata.Gauge[float64]:
		set = d.DataPoints[0].Attributes
	case metricdata.Sum[int64]:
		set = d.DataPoints[0].Attributes
	case metricdata.Histogram[float64]:
		set = d.DataPoints[0].Attributes
	default:
		t.Fatalf("%s unexpected aggregation %T", name, data)
	}
	keys := make([]string, 0, set.Len())
	for _, kv := range set.ToSlice() {
		keys = append(keys, string(kv.Key))
	}
	slices.Sort(keys)
	return keys
}
