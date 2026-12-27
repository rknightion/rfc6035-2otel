package otelexport

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.yaml.in/yaml/v4"

	"github.com/rknightion/rfc6035-2otel/internal/telemetry/semconv"
)

type registryMetricsFile struct {
	Groups []struct {
		ID         string `yaml:"id"`
		Type       string `yaml:"type"`
		MetricName string `yaml:"metric_name"`
		Instrument string `yaml:"instrument"`
		Unit       string `yaml:"unit"`
		Attributes []struct {
			Ref string `yaml:"ref"`
		} `yaml:"attributes"`
	} `yaml:"groups"`
}

type registryEventsFile struct {
	Groups []struct {
		ID         string `yaml:"id"`
		Type       string `yaml:"type"`
		Name       string `yaml:"name"`
		Attributes []struct {
			Ref              string `yaml:"ref"`
			RequirementLevel any    `yaml:"requirement_level"`
		} `yaml:"attributes"`
	} `yaml:"groups"`
}

type signalCatalogFile struct {
	Metrics []struct {
		Name       string   `json:"name"`
		Kind       string   `json:"kind"`
		Unit       string   `json:"unit"`
		Attributes []string `json:"attributes"`
	} `json:"metrics"`
}

func TestRegistryMatchesSignalCatalog(t *testing.T) {
	regData, err := os.ReadFile(filepath.Join("..", "..", "telemetry", "registry", "metrics.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var reg registryMetricsFile
	if err := yaml.Unmarshal(regData, &reg); err != nil {
		t.Fatal(err)
	}

	catData, err := os.ReadFile(filepath.Join("..", "..", "spec", "signal-catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cat signalCatalogFile
	if err := json.Unmarshal(catData, &cat); err != nil {
		t.Fatal(err)
	}

	sharedData, err := os.ReadFile(filepath.Join("..", "..", "telemetry", "registry", "shared.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var shared struct {
		Imports struct {
			Metrics []string `yaml:"metrics"`
		} `yaml:"imports"`
	}
	if err := yaml.Unmarshal(sharedData, &shared); err != nil {
		t.Fatal(err)
	}

	type metricSpec struct {
		kind  string
		unit  string
		attrs []string
	}
	gotReg := make(map[string]metricSpec, len(reg.Groups))
	for _, g := range reg.Groups {
		if g.Type != "metric" {
			continue
		}
		attrs := make([]string, 0, len(g.Attributes))
		for _, a := range g.Attributes {
			attrs = append(attrs, a.Ref)
		}
		slices.Sort(attrs)
		gotReg[g.MetricName] = metricSpec{kind: g.Instrument, unit: g.Unit, attrs: attrs}
	}

	wantCat := make(map[string]metricSpec, len(cat.Metrics))
	for _, m := range cat.Metrics {
		attrs := slices.Clone(m.Attributes)
		slices.Sort(attrs)
		wantCat[m.Name] = metricSpec{kind: m.Kind, unit: m.Unit, attrs: attrs}
	}
	// Imported names are defined by the dependency, not by metrics.yaml. The
	// catalogue must list exactly those shared.yaml imports, and selfobs checks
	// their kind, unit and attributes against the registered instruments.
	for _, name := range shared.Imports.Metrics {
		if _, ok := wantCat[name]; !ok {
			t.Fatalf("shared.yaml imports %s, which spec/signal-catalog.json does not list", name)
		}
		delete(wantCat, name)
	}

	if !reflect.DeepEqual(gotReg, wantCat) {
		t.Fatalf("telemetry/registry/metrics.yaml != spec/signal-catalog.json\nregistry: %#v\ncatalog:  %#v", gotReg, wantCat)
	}
}

func TestExporterMatchesRegistryAndSemconv(t *testing.T) {
	regMetricsData, err := os.ReadFile(filepath.Join("..", "..", "telemetry", "registry", "metrics.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var regMetrics registryMetricsFile
	if err := yaml.Unmarshal(regMetricsData, &regMetrics); err != nil {
		t.Fatal(err)
	}

	regEventsData, err := os.ReadFile(filepath.Join("..", "..", "telemetry", "registry", "events.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var regEvents registryEventsFile
	if err := yaml.Unmarshal(regEventsData, &regEvents); err != nil {
		t.Fatal(err)
	}

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	logs := &recordingLogExporter{}
	lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(logs)))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()); _ = lp.Shutdown(context.Background()) })

	exporter, err := New(mp, lp, func(string) string { return "deskie" })
	if err != nil {
		t.Fatal(err)
	}
	v := 4.2
	exporter.Export(context.Background(), Report{
		Dialect: "standard", ReportType: "VQSessionReport", CallID: "call-1", SourceAddress: "192.0.2.10", SourcePort: 5060,
		RawReport: "VQSessionReport\r\n", Fields: map[string]string{"Signal.RERL": "15"},
		LocalMOSLQ: &v, LocalMOSCQ: &v, LocalRFactorLQ: &v, LocalRFactorCQ: &v,
		LocalPacketLoss: &v, LocalDiscardRate: &v, LocalRTD: &v, LocalOneWayDelay: &v, LocalIAJ: &v,
	})

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	emitted := flattenMetrics(rm)

	semconvNames := map[string]string{
		semconv.CallMosLqName:          semconv.CallMosLqUnit,
		semconv.CallMosCqName:          semconv.CallMosCqUnit,
		semconv.CallRFactorLqName:      semconv.CallRFactorLqUnit,
		semconv.CallRFactorCqName:      semconv.CallRFactorCqUnit,
		semconv.CallPacketLossName:     semconv.CallPacketLossUnit,
		semconv.CallDiscardRateName:    semconv.CallDiscardRateUnit,
		semconv.CallRoundTripDelayName: semconv.CallRoundTripDelayUnit,
		semconv.CallOneWayDelayName:    semconv.CallOneWayDelayUnit,
		semconv.CallJitterName:         semconv.CallJitterUnit,
	}

	callCount := 0
	for _, g := range regMetrics.Groups {
		if g.Type != "metric" || !strings.HasPrefix(g.MetricName, "rfc6035.call.") {
			continue
		}
		callCount++
		unit, ok := semconvNames[g.MetricName]
		if !ok {
			t.Fatalf("missing generated semconv constant for %s", g.MetricName)
		}
		if unit != g.Unit {
			t.Fatalf("%s semconv unit = %q, registry = %q", g.MetricName, unit, g.Unit)
		}
		m, ok := emitted[g.MetricName]
		if !ok {
			t.Fatalf("exporter did not emit registry metric %s", g.MetricName)
		}
		if m.Unit != g.Unit {
			t.Fatalf("%s emitted unit = %q, registry = %q", g.MetricName, m.Unit, g.Unit)
		}
		hist, ok := m.Data.(metricdata.Histogram[float64])
		if !ok || len(hist.DataPoints) == 0 {
			t.Fatalf("%s missing histogram datapoints", g.MetricName)
		}
		wantAttrs := make([]string, 0, len(g.Attributes))
		for _, a := range g.Attributes {
			wantAttrs = append(wantAttrs, a.Ref)
		}
		slices.Sort(wantAttrs)
		gotAttrs := sortedKeys(attributeSet(hist.DataPoints[0].Attributes))
		if !reflect.DeepEqual(gotAttrs, wantAttrs) {
			t.Fatalf("%s emitted attrs %v != registry %v", g.MetricName, gotAttrs, wantAttrs)
		}
	}
	if len(emitted) != callCount {
		t.Fatalf("emitted %d call metrics, registry defines %d", len(emitted), callCount)
	}

	if len(logs.records) != 1 {
		t.Fatalf("log records = %d, want 1", len(logs.records))
	}
	record := logs.records[0]
	if record.EventName() != semconv.ReportReceivedEvent {
		t.Fatalf("event name = %q, want %q", record.EventName(), semconv.ReportReceivedEvent)
	}
	var foundEvent bool
	for _, e := range regEvents.Groups {
		if e.Type != "event" || e.Name != semconv.ReportReceivedEvent {
			continue
		}
		foundEvent = true
		attrs := recordAttributes(record)
		for _, a := range e.Attributes {
			if a.Ref == string(semconv.FieldKey) {
				if _, ok := attrs[string(semconv.FieldKey)+".signal_rerl"]; !ok {
					t.Fatalf("missing normalised %s.* attribute on log", semconv.FieldKey)
				}
				continue
			}
			if _, ok := attrs[a.Ref]; !ok {
				t.Fatalf("log event %s missing registry attribute %s", e.Name, a.Ref)
			}
		}
	}
	if !foundEvent {
		t.Fatalf("event %s missing from telemetry/registry/events.yaml", semconv.ReportReceivedEvent)
	}
	_ = attribute.Key("")
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
