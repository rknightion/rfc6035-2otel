package selfobs

import (
	"context"
	"encoding/json"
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

	"github.com/rknightion/rfc6035-2otel/internal/telemetry/semconv"
)

type signalCatalogFile struct {
	Metrics []struct {
		Name       string   `json:"name"`
		Kind       string   `json:"kind"`
		Unit       string   `json:"unit"`
		Attributes []string `json:"attributes"`
	} `json:"metrics"`
}

func TestRecorderMatchesRegistryAndSemconv(t *testing.T) {
	// The catalogue holds the local registry definitions and the imported names;
	// otelexport's TestRegistryMatchesSignalCatalog ties it to both.
	catData, err := os.ReadFile(filepath.Join("..", "..", "spec", "signal-catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cat signalCatalogFile
	if err := json.Unmarshal(catData, &cat); err != nil {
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
	if err := recorder.RecordCollection(ctx, time.Millisecond, "invalid_input"); err != nil {
		t.Fatal(err)
	}
	if err := recorder.RecordDuplicate(ctx, "deskie"); err != nil {
		t.Fatal(err)
	}
	if err := recorder.RecordResponse(ctx, 200); err != nil {
		t.Fatal(err)
	}
	for _, signal := range []string{"metrics", "logs"} {
		if err := recorder.RecordExport(ctx, signal, "grpc", 1, context.DeadlineExceeded); err != nil {
			t.Fatal(err)
		}
	}
	recorder.RecordDedupeCacheChange(ctx, 1)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatal(err)
	}
	emitted := selfobsMetrics(rm)

	semconvMetrics := map[string]string{
		semconv.Rfc60352otelBuildInfoName:                  semconv.Rfc60352otelBuildInfoUnit,
		semconv.Rfc60352otelDatagramsName:                  semconv.Rfc60352otelDatagramsUnit,
		semconv.Rfc60352otelReportsName:                    semconv.Rfc60352otelReportsUnit,
		semconv.IoM7kniExporterCollectorErrorsName:         semconv.IoM7kniExporterCollectorErrorsUnit,
		semconv.Rfc60352otelDuplicatesName:                 semconv.Rfc60352otelDuplicatesUnit,
		semconv.Rfc60352otelResponsesName:                  semconv.Rfc60352otelResponsesUnit,
		semconv.OtelSdkExporterLogExportedName:             semconv.OtelSdkExporterLogExportedUnit,
		semconv.OtelSdkExporterMetricDataPointExportedName: semconv.OtelSdkExporterMetricDataPointExportedUnit,
		semconv.Rfc60352otelDedupeCacheUsageName:           semconv.Rfc60352otelDedupeCacheUsageUnit,
		semconv.IoM7kniExporterCollectorDurationName:       semconv.IoM7kniExporterCollectorDurationUnit,
	}

	wantCount := 0
	for _, g := range cat.Metrics {
		if strings.HasPrefix(g.Name, "rfc6035.call.") {
			continue
		}
		wantCount++
		unit, ok := semconvMetrics[g.Name]
		if !ok {
			t.Fatalf("missing generated semconv constant for %s", g.Name)
		}
		if unit != g.Unit {
			t.Fatalf("%s semconv unit = %q, catalogue = %q", g.Name, unit, g.Unit)
		}
		m, ok := emitted[g.Name]
		if !ok {
			t.Fatalf("recorder did not emit registry metric %s", g.Name)
		}
		// build_info leaves the OTel SDK instrument unit unset so Prometheus does not append _ratio.
		if g.Name != semconv.Rfc60352otelBuildInfoName && m.Unit != g.Unit {
			t.Fatalf("%s emitted unit = %q, registry = %q", g.Name, m.Unit, g.Unit)
		}
		if kind := instrumentKind(m.Data); kind != g.Kind {
			t.Fatalf("%s kind = %q, catalogue = %q", g.Name, kind, g.Kind)
		}

		wantAttrs := slices.Clone(g.Attributes)
		slices.Sort(wantAttrs)

		gotAttrs := firstPointAttributeKeys(t, g.Name, m.Data)
		if !reflect.DeepEqual(gotAttrs, wantAttrs) {
			t.Fatalf("%s emitted attrs %v != registry %v", g.Name, gotAttrs, wantAttrs)
		}
	}
	if len(emitted) != wantCount {
		t.Fatalf("emitted %d selfobs metrics, registry defines %d", len(emitted), wantCount)
	}
}

func instrumentKind(data metricdata.Aggregation) string {
	switch d := data.(type) {
	case metricdata.Gauge[float64]:
		return "gauge"
	case metricdata.Sum[int64]:
		if d.IsMonotonic {
			return "counter"
		}
		return "updowncounter"
	case metricdata.Histogram[float64]:
		return "histogram"
	}
	return ""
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
