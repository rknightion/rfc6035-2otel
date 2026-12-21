package sip

import (
	"context"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestServeLimitsConcurrentHandlers(t *testing.T) {
	server, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	var running atomic.Int32
	release := make(chan struct{})
	defer close(release)
	listener, err := New(Config{Handler: func(context.Context, Publish) {
		running.Add(1)
		<-release
		running.Add(-1)
	}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- listener.Serve(ctx, server) }()

	client, err := net.DialUDP("udp", nil, server.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	for i := range 100 {
		request := fmt.Sprintf("PUBLISH sip:x SIP/2.0\r\nVia: SIP/2.0/UDP phone\r\nFrom: <sip:a>;tag=f\r\nTo: <sip:b>\r\n"+
			"Call-ID: call-%d\r\nCSeq: 1 PUBLISH\r\nEvent: vq-rtcpxr\r\nContent-Type: application/vq-rtcpxr\r\n\r\nbody", i)
		if _, err := client.Write([]byte(request)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	deadline := time.Now().Add(5 * time.Second)
	for running.Load() < 32 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // Allow any handler beyond the limit to start.
	if got := running.Load(); got != 32 {
		t.Errorf("handlers running = %d, want 32", got)
	}

	// Cancellation must still stop the listener while every slot is busy.
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("listener did not stop after cancellation")
	}
}
