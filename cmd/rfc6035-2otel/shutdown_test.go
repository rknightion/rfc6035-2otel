package main

import (
	"context"
	"net"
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
