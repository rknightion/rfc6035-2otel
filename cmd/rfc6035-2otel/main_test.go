package main

import (
	"context"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/rknightion/rfc6035-2otel/internal/config"
	"github.com/rknightion/rfc6035-2otel/internal/otelexport"
	"github.com/rknightion/rfc6035-2otel/internal/sip"
	"github.com/rknightion/rfc6035-2otel/internal/vqreport"
)

func TestExportReportMapsTypedMetricsAndLosslessFields(t *testing.T) {
	mos := 4.1
	report := vqreport.Report{
		Dialect: vqreport.Standard, ReportType: "VQSessionReport", CallID: "body-call",
		LocalMetrics: vqreport.Metrics{MOSLQ: &mos},
		Fields: []vqreport.Field{
			{Key: "Signal.RERL", Value: "127"},
			{Key: "X-Vendor", Value: "first"},
			{Key: "X-Vendor", Value: "second"},
		},
	}
	got := exportReport(report, sip.Publish{
		Body:   []byte("VQSessionReport\nCallID: body-call\n"),
		CallID: "sip-call", CSeq: "1 PUBLISH",
		RemoteAddr: &net.UDPAddr{IP: net.ParseIP("192.0.2.8"), Port: 5060},
	})
	if got.LocalMOSLQ != &mos || got.RemoteMOSLQ != nil {
		t.Fatalf("metric mapping = %#v", got)
	}
	if got.CallID != "body-call" || got.SourceAddress != "192.0.2.8" || got.SourcePort != 5060 {
		t.Fatalf("identity mapping = %#v", got)
	}
	if got.RawReport != "VQSessionReport\nCallID: body-call\n" {
		t.Fatalf("raw report = %q", got.RawReport)
	}
	for key, want := range map[string]string{
		"Signal.RERL": "127", "X-Vendor": "first", "X-Vendor[2]": "second",
		"SIP.Call-ID": "sip-call", "SIP.CSeq": "1 PUBLISH",
	} {
		if got.Fields[key] != want {
			t.Errorf("field %s = %q, want %q", key, got.Fields[key], want)
		}
	}
}

func TestResourceHonorsEnvironmentWithExplicitServiceOverrides(t *testing.T) {
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "deployment.environment.name=test,service.name=from-env")
	t.Setenv("OTEL_SERVICE_NAME", "also-from-env")
	res, err := newResource(context.Background(), config.Config{
		Service: config.ServiceConfig{Name: "rfc6035-2otel", Version: "0.1.0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	attrs := make(map[string]attribute.Value)
	for _, kv := range res.Attributes() {
		attrs[string(kv.Key)] = kv.Value
	}
	for key, want := range map[string]string{
		"deployment.environment.name": "test",
		"service.name":                "rfc6035-2otel",
		"service.version":             "0.1.0",
		"service.instance.id":         hostname(),
		"telemetry.sdk.language":      "go",
	} {
		if got := attrs[key].AsString(); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestParseErrorType(t *testing.T) {
	if got := parseErrorType(vqreport.ErrUnrecognizedDialect); got != "unrecognized_dialect" {
		t.Fatalf("unrecognized dialect = %q", got)
	}
	if got := parseErrorType(vqreport.ErrInvalidInput); got != "invalid_input" {
		t.Fatalf("invalid input = %q", got)
	}
}

func TestOTLPEndpoints(t *testing.T) {
	if got := otlpHTTPURL("https://example.test/otlp/v1/metrics", "logs"); got != "https://example.test/otlp/v1/logs" {
		t.Fatalf("HTTP log endpoint = %q", got)
	}
	for _, test := range []struct {
		raw, endpoint string
		insecure      bool
	}{
		{"collector.example:4317", "collector.example:4317", false},
		{"http://collector.example:4317", "collector.example:4317", true},
		{"https://collector.example:4317", "collector.example:4317", false},
	} {
		endpoint, insecure, err := grpcEndpoint(test.raw)
		if err != nil || endpoint != test.endpoint || insecure != test.insecure {
			t.Fatalf("grpcEndpoint(%q) = %q, %t, %v", test.raw, endpoint, insecure, err)
		}
	}
	if _, _, err := grpcEndpoint("https://collector.example/otlp"); err == nil {
		t.Fatal("gRPC endpoint with a path was accepted")
	}
}

func TestExportPipelineEventTimestampAndUnavailableFiltering(t *testing.T) {
	publish := sip.Publish{
		CallID:     "sip-call",
		CSeq:       "1 PUBLISH",
		RemoteAddr: &net.UDPAddr{IP: net.ParseIP("192.0.2.8"), Port: 5060},
	}
	exportOne := func(t *testing.T, body string) (metricdata.ResourceMetrics, sdklog.Record) {
		t.Helper()
		parsed, err := vqreport.Parse(body)
		if err != nil {
			t.Fatalf("Parse failed: %v", err)
		}
		reader := sdkmetric.NewManualReader()
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		logs := &testLogExporter{}
		lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(logs)))
		t.Cleanup(func() { _ = mp.Shutdown(context.Background()); _ = lp.Shutdown(context.Background()) })

		exporter, err := otelexport.New(mp, lp)
		if err != nil {
			t.Fatal(err)
		}
		p := publish
		p.Body = []byte(body)
		exporter.Export(context.Background(), exportReport(parsed, p))

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatal(err)
		}
		if len(logs.records) != 1 {
			t.Fatalf("log records = %d, want 1", len(logs.records))
		}
		return rm, logs.records[0]
	}

	t.Run("prefers STOP over START and keeps raw fields", func(t *testing.T) {
		rm, rec := exportOne(t, "VQSessionReport: CallTerm\nCallID: c-1\nLocalMetrics:\n"+
			"Timestamps: START=2026-08-12T17:20:49Z STOP=2026-08-12T17:21:28Z\n"+
			"QualityEst: RLQ=127 RCQ=127 MOSLQ=12.7 MOSCQ=12.7\nSignal: RERL=127\n")
		want := time.Date(2026, 8, 12, 17, 21, 28, 0, time.UTC)
		if !rec.Timestamp().Equal(want) {
			t.Fatalf("log Timestamp = %v, want %v", rec.Timestamp(), want)
		}
		if rec.ObservedTimestamp().IsZero() {
			t.Fatal("ObservedTimestamp is zero")
		}
		if len(rm.ScopeMetrics) != 0 {
			t.Fatalf("unavailable sentinels produced %d metric scopes, want 0", len(rm.ScopeMetrics))
		}
		attrs := logAttrsMap(rec)
		for k, v := range map[string]string{
			"rfc6035.field.timestamps_start": "2026-08-12T17:20:49Z",
			"rfc6035.field.timestamps_stop":  "2026-08-12T17:21:28Z",
			"rfc6035.field.qualityest_rlq":   "127",
			"rfc6035.field.qualityest_moscq": "12.7",
		} {
			if attrs[k] != v {
				t.Errorf("attr %s = %q, want %q", k, attrs[k], v)
			}
		}
	})

	t.Run("falls back to START when STOP is unparseable", func(t *testing.T) {
		_, rec := exportOne(t, "VQSessionReport: CallTerm\nCallID: c-2\nLocalMetrics:\n"+
			"Timestamps: START=2026-08-12T17:20:49Z STOP=not-a-timestamp\n")
		want := time.Date(2026, 8, 12, 17, 20, 49, 0, time.UTC)
		if !rec.Timestamp().Equal(want) {
			t.Fatalf("log Timestamp = %v, want %v", rec.Timestamp(), want)
		}
	})

	t.Run("leaves event timestamp unset when neither parses", func(t *testing.T) {
		_, rec := exportOne(t, "VQSessionReport: CallTerm\nCallID: c-3\nLocalMetrics:\n"+
			"Timestamps: START=bad STOP=also-bad\n")
		if !rec.Timestamp().IsZero() {
			t.Fatalf("log Timestamp = %v, want zero", rec.Timestamp())
		}
		if rec.ObservedTimestamp().IsZero() {
			t.Fatal("ObservedTimestamp is zero")
		}
	})
}

func TestExportPipelineVendorAndGroupScopedMetrics(t *testing.T) {
	publish := sip.Publish{
		CallID:     "sip-call",
		CSeq:       "1 PUBLISH",
		RemoteAddr: &net.UDPAddr{IP: net.ParseIP("192.0.2.8"), Port: 5060},
	}
	exportOne := func(t *testing.T, body string) (metricdata.ResourceMetrics, sdklog.Record) {
		t.Helper()
		parsed, err := vqreport.Parse(body)
		if err != nil {
			t.Fatalf("Parse failed: %v", err)
		}
		reader := sdkmetric.NewManualReader()
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		logs := &testLogExporter{}
		lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(logs)))
		t.Cleanup(func() { _ = mp.Shutdown(context.Background()); _ = lp.Shutdown(context.Background()) })

		exporter, err := otelexport.New(mp, lp)
		if err != nil {
			t.Fatal(err)
		}
		p := publish
		p.Body = []byte(body)
		exporter.Export(context.Background(), exportReport(parsed, p))

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatal(err)
		}
		if len(logs.records) != 1 {
			t.Fatalf("log records = %d, want 1", len(logs.records))
		}
		return rm, logs.records[0]
	}

	t.Run("X-Vendor after QualityEst does not overwrite exported MOSLQ", func(t *testing.T) {
		rm, rec := exportOne(t, "VQSessionReport: CallTerm\nCallID: c-ext-1\nLocalMetrics:\n"+
			"QualityEst: MOSLQ=3.1\nX-Vendor: MOSLQ=4.2\n")
		var sum float64
		var count uint64
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != "rfc6035.call.mos_lq" {
					continue
				}
				hist := m.Data.(metricdata.Histogram[float64])
				for _, dp := range hist.DataPoints {
					count += dp.Count
					sum += dp.Sum
				}
			}
		}
		if count != 1 || sum != 3.1 {
			t.Fatalf("rfc6035.call.mos_lq count=%d sum=%v, want count=1 sum=3.1", count, sum)
		}
		attrs := logAttrsMap(rec)
		if attrs["rfc6035.field.x_vendor_moslq"] != "4.2" {
			t.Fatalf("log attr rfc6035.field.x_vendor_moslq = %q, want 4.2", attrs["rfc6035.field.x_vendor_moslq"])
		}
	})

	t.Run("X-Vendor alone emits no MOSLQ metric", func(t *testing.T) {
		rm, rec := exportOne(t, "VQSessionReport: CallTerm\nCallID: c-ext-2\nLocalMetrics:\n"+
			"X-Vendor: MOSLQ=4.2\n")
		if len(rm.ScopeMetrics) != 0 {
			t.Fatalf("X-Vendor alone produced %d metric scopes, want 0", len(rm.ScopeMetrics))
		}
		attrs := logAttrsMap(rec)
		if attrs["rfc6035.field.x_vendor_moslq"] != "4.2" {
			t.Fatalf("log attr rfc6035.field.x_vendor_moslq = %q, want 4.2", attrs["rfc6035.field.x_vendor_moslq"])
		}
	})
}

type testLogExporter struct {
	mu      sync.Mutex
	records []sdklog.Record
}

func (e *testLogExporter) Export(_ context.Context, records []sdklog.Record) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range records {
		e.records = append(e.records, r.Clone())
	}
	return nil
}
func (*testLogExporter) Shutdown(context.Context) error   { return nil }
func (*testLogExporter) ForceFlush(context.Context) error { return nil }

func logAttrsMap(rec sdklog.Record) map[string]string {
	out := map[string]string{}
	rec.WalkAttributes(func(kv attribute.KeyValue) bool {
		out[string(kv.Key)] = fmt.Sprint(kv.Value.AsInterface())
		return true
	})
	return out
}
