package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/rknightion/rfc6035-2otel/internal/config"
	"github.com/rknightion/rfc6035-2otel/internal/selfobs"
)

// encodePartialSuccessResponse encodes an OTLP Export{Metrics,Logs}ServiceResponse
// whose field 1 (partial_success) carries field 1 (rejected count) and field 2 (error message).
func encodePartialSuccessResponse(rejected int64, message string) []byte {
	var partial []byte
	if rejected != 0 {
		partial = append(partial, 0x08) // field 1, wire type varint
		partial = binary.AppendUvarint(partial, uint64(rejected))
	}
	if message != "" {
		partial = append(partial, 0x12) // field 2, wire type length-delimited
		partial = binary.AppendUvarint(partial, uint64(len(message)))
		partial = append(partial, message...)
	}
	var resp []byte
	resp = append(resp, 0x0a) // field 1 (partial_success), wire type length-delimited
	resp = binary.AppendUvarint(resp, uint64(len(partial)))
	resp = append(resp, partial...)
	return resp
}

func encodeGRPCFrame(payload []byte) []byte {
	frame := make([]byte, 5+len(payload))
	binary.BigEndian.PutUint32(frame[1:5], uint32(len(payload)))
	copy(frame[5:], payload)
	return frame
}

type exportOutcomeRow struct {
	componentType string
	componentName string
	errorType     string
	value         int64
}

func collectExportOutcomes(t *testing.T, reader *sdkmetric.ManualReader, metricName string) []exportOutcomeRow {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &collected); err != nil {
		t.Fatal(err)
	}
	var rows []exportOutcomeRow
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != metricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s aggregation = %T, want Sum[int64]", metricName, m.Data)
			}
			for _, dp := range sum.DataPoints {
				var row exportOutcomeRow
				row.value = dp.Value
				for _, kv := range dp.Attributes.ToSlice() {
					switch string(kv.Key) {
					case "otel.component.type":
						row.componentType = kv.Value.AsString()
					case "otel.component.name":
						row.componentName = kv.Value.AsString()
					case "error.type":
						row.errorType = kv.Value.AsString()
					}
				}
				rows = append(rows, row)
			}
		}
	}
	return rows
}

func startOTLPServer(t *testing.T, protocol string, handler func(w http.ResponseWriter, r *http.Request)) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(handler))
	if protocol == "grpc" {
		protocols := new(http.Protocols)
		protocols.SetUnencryptedHTTP2(true)
		srv.Config.Protocols = protocols
	}
	srv.Start()
	t.Cleanup(srv.Close)
	return "http://" + srv.Listener.Addr().String()
}

func newExportOutcomeProviders(t *testing.T, protocol, endpoint string) (*providers, *sdkmetric.ManualReader, selfobs.Recorder) {
	t.Helper()
	cfg := config.Default()
	cfg.OTLP.Protocol = protocol
	cfg.OTLP.Endpoint = endpoint
	p, err := newProviders(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = p.Shutdown(ctx)
	})

	reader := sdkmetric.NewManualReader()
	obsProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = obsProvider.Shutdown(context.Background()) })
	rec, err := selfobs.New(obsProvider, selfobs.BuildInfo{
		Version: "v0.0.0-test", Revision: "test", Date: "2026-01-01", GoVersion: "go1.27",
	}, []string{"unknown"})
	if err != nil {
		t.Fatal(err)
	}
	p.outcomes.Set(rec)
	return p, reader, rec
}

func exportThreeItems(t *testing.T, p *providers, signal string) error {
	t.Helper()
	ctx := t.Context()
	if signal == "metrics" {
		counter, err := p.metrics.Meter("test").Int64Counter("test.items")
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"a", "b", "c"} {
			counter.Add(ctx, 1, metric.WithAttributes(attribute.String("item", id)))
		}
		return p.metrics.ForceFlush(ctx)
	}
	logger := p.logs.Logger("test")
	for range 3 {
		var rec log.Record
		rec.SetBody(attribute.StringValue("test-log"))
		logger.Emit(ctx, rec)
	}
	return p.logs.ForceFlush(ctx)
}

func TestPartialSuccessExportOutcomes(t *testing.T) {
	exporters := []struct {
		signal        string
		protocol      string
		metricName    string
		componentType string
	}{
		{"metrics", "http", "otel.sdk.exporter.metric_data_point.exported", "otlp_http_metric_exporter"},
		{"metrics", "grpc", "otel.sdk.exporter.metric_data_point.exported", "otlp_grpc_metric_exporter"},
		{"logs", "http", "otel.sdk.exporter.log.exported", "otlp_http_log_exporter"},
		{"logs", "grpc", "otel.sdk.exporter.log.exported", "otlp_grpc_log_exporter"},
	}

	cases := []struct {
		name         string
		rejected     int64
		message      string
		wantAccepted int64
		wantRejected int64
	}{
		{
			name:         "partial_rejection",
			rejected:     1,
			message:      "one item rejected",
			wantAccepted: 2,
			wantRejected: 1,
		},
		{
			name:         "warning_zero_rejected",
			rejected:     0,
			message:      "receiver warning",
			wantAccepted: 3,
			wantRejected: 0,
		},
		{
			name:         "clamped_over_rejection",
			rejected:     5,
			message:      "overreported rejection",
			wantAccepted: 0,
			wantRejected: 3,
		},
	}

	for _, exp := range exporters {
		for _, tc := range cases {
			t.Run(exp.signal+"/"+exp.protocol+"/"+tc.name, func(t *testing.T) {
				payload := encodePartialSuccessResponse(tc.rejected, tc.message)
				var mu sync.Mutex
				requests := 0
				endpoint := startOTLPServer(t, exp.protocol, func(w http.ResponseWriter, _ *http.Request) {
					mu.Lock()
					requests++
					mu.Unlock()
					if exp.protocol == "grpc" {
						w.Header().Set("Content-Type", "application/grpc")
						w.Header().Set("Trailer", "Grpc-Status")
						w.WriteHeader(http.StatusOK)
						_, _ = w.Write(encodeGRPCFrame(payload))
						w.Header().Set("Grpc-Status", "0")
						return
					}
					w.Header().Set("Content-Type", "application/x-protobuf")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(payload)
				})

				p, reader, _ := newExportOutcomeProviders(t, exp.protocol, endpoint)
				flushErr := exportThreeItems(t, p, exp.signal)
				if exp.signal == "metrics" && flushErr == nil {
					t.Fatal("metrics ForceFlush returned nil, expected OTLP partial-success error")
				}

				mu.Lock()
				gotRequests := requests
				mu.Unlock()
				if gotRequests == 0 {
					t.Fatal("OTLP test server received no export requests")
				}

				rows := collectExportOutcomes(t, reader, exp.metricName)
				var gotAccepted, gotRejected int64
				var gotAcceptedPoint, gotRejectedPoint bool
				for _, row := range rows {
					if row.componentType != exp.componentType || row.componentName != exp.componentType+"/0" {
						t.Fatalf("unexpected component attributes: %+v", row)
					}
					switch row.errorType {
					case "":
						gotAccepted += row.value
						gotAcceptedPoint = true
					case "rejected":
						gotRejected += row.value
						gotRejectedPoint = true
					default:
						t.Fatalf("unexpected error.type %q (value %d); partial success must split accepted and rejected items", row.errorType, row.value)
					}
				}
				if gotAccepted != tc.wantAccepted || gotAcceptedPoint != (tc.wantAccepted > 0) {
					t.Fatalf("accepted = %d (present=%t), want %d (present=%t); rows=%+v",
						gotAccepted, gotAcceptedPoint, tc.wantAccepted, tc.wantAccepted > 0, rows)
				}
				if gotRejected != tc.wantRejected || gotRejectedPoint != (tc.wantRejected > 0) {
					t.Fatalf("rejected = %d (present=%t), want %d (present=%t); rows=%+v",
						gotRejected, gotRejectedPoint, tc.wantRejected, tc.wantRejected > 0, rows)
				}
			})
		}
	}
}

func TestExportOutcomesNonPartialAndMixedErrorsFailWholeBatch(t *testing.T) {
	t.Run("http_500_fails_whole_batch", func(t *testing.T) {
		endpoint := startOTLPServer(t, "http", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "internal error", http.StatusInternalServerError)
		})
		p, reader, _ := newExportOutcomeProviders(t, "http", endpoint)
		if err := exportThreeItems(t, p, "metrics"); err == nil {
			t.Fatal("metrics ForceFlush returned nil on HTTP 500")
		}
		rows := collectExportOutcomes(t, reader, "otel.sdk.exporter.metric_data_point.exported")
		if len(rows) != 1 || rows[0].value != 3 || rows[0].errorType == "" || rows[0].errorType == "rejected" {
			t.Fatalf("HTTP 500 outcome rows = %+v, want single failed series of 3 with transport error.type", rows)
		}
	})

	t.Run("mixed_partial_and_other_error_fails_whole_batch", func(t *testing.T) {
		payload := encodePartialSuccessResponse(1, "one item rejected")
		endpoint := startOTLPServer(t, "http", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/x-protobuf")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		})
		p, _, _ := newExportOutcomeProviders(t, "http", endpoint)
		partialErr := exportThreeItems(t, p, "metrics")
		if partialErr == nil {
			t.Fatal("metrics ForceFlush returned nil, expected partial-success error")
		}

		reader := sdkmetric.NewManualReader()
		obsProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		t.Cleanup(func() { _ = obsProvider.Shutdown(context.Background()) })
		rec, err := selfobs.New(obsProvider, selfobs.BuildInfo{
			Version: "v0.0.0-test", Revision: "test", Date: "2026-01-01", GoVersion: "go1.27",
		}, []string{"unknown"})
		if err != nil {
			t.Fatal(err)
		}
		sink := &exportOutcomeSink{}
		sink.Set(rec)
		mixed := errors.Join(partialErr, errors.New("body close failed"))
		sink.Record(t.Context(), "metrics", "http", 3, fmt.Errorf("upload: %w", mixed))

		rows := collectExportOutcomes(t, reader, "otel.sdk.exporter.metric_data_point.exported")
		if len(rows) != 1 || rows[0].value != 3 || rows[0].errorType != "*errors.joinError" {
			t.Fatalf("mixed error outcome rows = %+v, want single failed series of 3 with error.type of the unwrapped join", rows)
		}
	})
}
