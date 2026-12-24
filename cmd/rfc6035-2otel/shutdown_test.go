package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/rknightion/rfc6035-2otel/internal/sip"
)

type shutdownLogs struct{ body string }

func (s *shutdownLogs) Export(_ context.Context, records []sdklog.Record) error {
	for _, record := range records {
		s.body = record.Body().AsString()
	}
	return nil
}
func (*shutdownLogs) Shutdown(context.Context) error   { return nil }
func (*shutdownLogs) ForceFlush(context.Context) error { return nil }

func TestShutdownFlushesAcceptedPublish(t *testing.T) {
	server, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	client, err := net.Dial("udp", server.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	sink := &shutdownLogs{}
	p := providers{
		metrics: sdkmetric.NewMeterProvider(),
		logs: sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewBatchProcessor(sink,
			sdklog.WithExportInterval(time.Hour)))),
	}
	logger := p.logs.Logger("test")
	started := make(chan struct{})
	release, resume := context.WithCancel(t.Context())
	defer resume()
	listener, err := sip.New(sip.Config{Handler: func(ctx context.Context, publish sip.Publish) {
		close(started)
		<-release.Done()
		var record log.Record
		record.SetBody(attribute.StringValue(string(publish.Body)))
		logger.Emit(ctx, record)
	}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- listener.Serve(ctx, server) }()
	_, err = client.Write([]byte("PUBLISH sip:x SIP/2.0\r\nVia: SIP/2.0/UDP phone\r\nFrom: <sip:a>;tag=f\r\nTo: <sip:b>\r\n" +
		"Call-ID: call-end\r\nCSeq: 1 PUBLISH\r\nEvent: vq-rtcpxr\r\nContent-Type: application/vq-rtcpxr\r\n\r\nfinal report"))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("publish did not reach handler")
	}
	cancel()
	// Hold the report past the listener's 200 ms read poll.
	timer := time.AfterFunc(300*time.Millisecond, resume)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("listener did not stop")
	}
	shutdown, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	if err := p.Shutdown(shutdown); err != nil {
		t.Fatal(err)
	}
	if sink.body != "final report" {
		t.Fatalf("final flush delivered %q, want accepted report", sink.body)
	}
}

type readPollConn struct {
	net.PacketConn
	cancel   context.CancelFunc
	poll     time.Duration
	recorded bool
}

func (c *readPollConn) SetReadDeadline(t time.Time) error {
	if !c.recorded {
		c.poll = time.Until(t)
		c.recorded = true
		c.cancel()
		return c.PacketConn.SetReadDeadline(time.Now())
	}
	return c.PacketConn.SetReadDeadline(t)
}

func parseGRPCTimeout(raw string) (time.Duration, error) {
	if len(raw) < 2 {
		return 0, fmt.Errorf("malformed grpc-timeout %q", raw)
	}
	value, err := strconv.ParseInt(raw[:len(raw)-1], 10, 64)
	if err != nil {
		return 0, err
	}
	switch raw[len(raw)-1] {
	case 'H':
		return time.Duration(value) * time.Hour, nil
	case 'M':
		return time.Duration(value) * time.Minute, nil
	case 'S':
		return time.Duration(value) * time.Second, nil
	case 'm':
		return time.Duration(value) * time.Millisecond, nil
	case 'u':
		return time.Duration(value) * time.Microsecond, nil
	case 'n':
		return time.Duration(value) * time.Nanosecond, nil
	default:
		return 0, fmt.Errorf("unknown grpc-timeout unit in %q", raw)
	}
}

func TestShutdownBudgetAccountsForReadPollAndDrain(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_TIMEOUT", "")

	// Observe the actual UDP read poll interval the SIP listener sets.
	udpConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = udpConn.Close() }()
	pollCtx, cancelPoll := context.WithCancel(t.Context())
	defer cancelPoll()
	recorder := &readPollConn{PacketConn: udpConn, cancel: cancelPoll}
	listener, err := sip.New(sip.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := listener.Serve(pollCtx, recorder); err != nil {
		t.Fatal(err)
	}
	if recorder.poll <= 0 {
		t.Fatal("listener did not set a UDP read deadline")
	}

	// Capture the provider shutdown deadline exported over OTLP/gRPC.
	var mu sync.Mutex
	var timeouts []time.Duration
	otlp := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if raw := r.Header.Get("Grpc-Timeout"); raw != "" {
			if d, err := parseGRPCTimeout(raw); err == nil {
				mu.Lock()
				timeouts = append(timeouts, d)
				mu.Unlock()
			}
		}
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte{0, 0, 0, 0, 0})
		w.Header().Set("Grpc-Status", "0")
	}))
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	otlp.Config.Protocols = protocols
	otlp.Start()
	defer otlp.Close()

	udpProbe, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := udpProbe.LocalAddr().String()
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	_ = udpProbe.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfgBody := fmt.Sprintf("listen: {address: 127.0.0.1, port: %s}\notlp: {endpoint: http://%s, protocol: grpc}\n", port, otlp.Listener.Addr().String())
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	var stderr bytes.Buffer
	runCtx, cancelRun := context.WithCancel(t.Context())
	defer cancelRun()
	exitCode := make(chan int, 1)
	go func() {
		exitCode <- run(runCtx, []string{"-config", cfgPath}, io.Discard, &stderr)
	}()

	readyDeadline := time.Now().Add(2 * time.Second)
	for {
		if err := probe(t.Context(), address); err == nil {
			break
		}
		select {
		case code := <-exitCode:
			t.Fatalf("collector exited early with code %d: %s", code, stderr.String())
		default:
		}
		if time.Now().After(readyDeadline) {
			cancelRun()
			code := <-exitCode
			t.Fatalf("collector listener did not become ready (exit %d): %s", code, stderr.String())
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancelRun()
	select {
	case code := <-exitCode:
		if code != 0 {
			t.Fatalf("collector exited %d: %s", code, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("collector did not stop after cancellation")
	}

	mu.Lock()
	var providerTimeout time.Duration
	if len(timeouts) > 0 {
		providerTimeout = timeouts[len(timeouts)-1]
	}
	mu.Unlock()
	if providerTimeout == 0 {
		t.Fatal("shutdown did not export metrics with a gRPC timeout")
	}

	const shutdownBudget = 10 * time.Second
	worstCase := recorder.poll + sip.DrainTimeout + providerTimeout
	if worstCase > shutdownBudget {
		t.Fatalf("worst-case shutdown %s (read poll %s + drain %s + provider %s) exceeds %s budget",
			worstCase, recorder.poll, sip.DrainTimeout, providerTimeout, shutdownBudget)
	}
	if providerTimeout < shutdownBudget-sip.DrainTimeout-recorder.poll-time.Second {
		t.Fatalf("provider shutdown timeout %s leaves unexpectedly little flush time", providerTimeout)
	}
}
