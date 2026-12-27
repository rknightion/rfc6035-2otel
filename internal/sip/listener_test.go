package sip

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestListenerSurvivesHostileDatagramsAndDeduplicates(t *testing.T) {
	server, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	var handled atomic.Int32
	var logs bytes.Buffer
	observer := &recordingObserver{}
	listener, err := New(Config{
		MaxDatagram: 256,
		Logger:      slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Handler:     func(_ context.Context, _ Publish) { handled.Add(1) },
		Observer:    observer,
		SenderName: func(address string) string {
			if address == "127.0.0.1" {
				return "test-phone"
			}
			return "unknown"
		},
	})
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
	for _, hostile := range [][]byte{nil, {0, 255, 1, 2}, []byte("PUBLISH"), make([]byte, 300)} {
		if _, err := client.Write(hostile); err != nil {
			t.Fatalf("send hostile input: %v", err)
		}
	}
	valid := []byte("PUBLISH sip:collector@example.test SIP/2.0\r\n" +
		"Via: SIP/2.0/UDP phone;rport\r\nFrom: <sip:a>;tag=f\r\nTo: <sip:b>\r\n" +
		"Call-ID: call-1\r\nCSeq: 1 PUBLISH\r\nEvent: vq-rtcpxr\r\n" +
		"Content-Type: application/vq-rtcpxr\r\nExpires: 60\r\n\r\nbody")
	assertUDPResponse(t, client, valid, "SIP/2.0 200 OK")
	assertUDPResponse(t, client, valid, "SIP/2.0 200 OK")
	deadline := time.Now().Add(time.Second)
	for handled.Load() != 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := handled.Load(); got != 1 {
		t.Fatalf("handler calls = %d, want 1", got)
	}
	observer.waitCount(t, "datagram:accepted", 2)
	observer.waitCount(t, "duplicate:test-phone", 1)
	observer.waitCount(t, "response:200", 2)
	observer.waitCount(t, "cache", 1)

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("listener did not stop after cancellation")
	}
	for _, reason := range []string{"oversized", "malformed"} {
		if !strings.Contains(logs.String(), `"reason":"`+reason+`"`) {
			t.Errorf("no debug diagnostic for %s datagram: %s", reason, &logs)
		}
	}
}

func TestMalformedDiagnosticsAreBoundedAndDoNotLogDatagramContent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		listener, err := New(Config{
			Logger: slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		})
		if err != nil {
			t.Fatal(err)
		}
		for range 8 {
			listener.handleDatagram(t.Context(), nil, nil, []byte("datagram-payload"))
		}
		if got := bytes.Count(logs.Bytes(), []byte("\n")); got != 1 {
			t.Fatalf("during a burst logged %d diagnostics, want 1", got)
		}
		time.Sleep(time.Second)
		listener.handleDatagram(t.Context(), nil, nil, []byte("datagram-payload"))
		lines := bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n"))
		if len(lines) != 2 {
			t.Fatalf("after a second logged %d diagnostics, want 2", len(lines))
		}
		for _, line := range lines {
			var fields map[string]any
			if err := json.Unmarshal(line, &fields); err != nil {
				t.Fatal(err)
			}
			if fields["reason"] != "malformed" || fields["level"] != "DEBUG" || len(fields) != 4 || bytes.Contains(line, []byte("datagram-payload")) {
				t.Errorf("unexpected diagnostic: %s", line)
			}
		}
	})
}

type recordingObserver struct {
	mu     sync.Mutex
	counts map[string]int
}

func (o *recordingObserver) add(key string, delta int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.counts == nil {
		o.counts = make(map[string]int)
	}
	o.counts[key] += delta
}
func (o *recordingObserver) RecordDatagram(_ context.Context, outcome string) error {
	o.add("datagram:"+outcome, 1)
	return nil
}
func (o *recordingObserver) RecordDuplicate(_ context.Context, sender string) error {
	o.add("duplicate:"+sender, 1)
	return nil
}
func (o *recordingObserver) RecordResponse(_ context.Context, status int) error {
	o.add("response:"+strconv.Itoa(status), 1)
	return nil
}
func (o *recordingObserver) RecordDedupeCacheChange(_ context.Context, delta int64) {
	o.add("cache", int(delta))
}
func (o *recordingObserver) waitCount(t *testing.T, key string, want int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		o.mu.Lock()
		got := o.counts[key]
		all := make(map[string]int, len(o.counts))
		for name, count := range o.counts {
			all[name] = count
		}
		o.mu.Unlock()
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s = %d, want %d (all: %#v)", key, got, want, all)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestListenerRejectsWrongPublishShape(t *testing.T) {
	server, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	var logs bytes.Buffer
	observer := &recordingObserver{}
	listener, err := New(Config{
		Observer: observer,
		Logger:   slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- listener.Serve(ctx, server) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve returned %v", err)
		}
		for _, status := range []string{"405", "415", "489"} {
			if !strings.Contains(logs.String(), `"status":`+status) {
				t.Errorf("no debug diagnostic for SIP status %s: %s", status, &logs)
			}
		}
	}()
	client, err := net.DialUDP("udp", nil, server.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	base := "Via: SIP/2.0/UDP phone\r\nFrom: <sip:a>;tag=f\r\nTo: <sip:b>\r\nCall-ID: id\r\nCSeq: 1 PUBLISH\r\nContent-Type: application/vq-rtcpxr\r\nEvent: vq-rtcpxr\r\n\r\n"
	for _, test := range []struct{ request, want string }{
		{"OPTIONS sip:x SIP/2.0\r\n" + base, "405"},
		{"PUBLISH sip:x SIP/2.0\r\n" + strings.Replace(base, "application/vq-rtcpxr", "text/plain", 1), "415"},
		{"PUBLISH sip:x SIP/2.0\r\n" + strings.Replace(base, "Event: vq-rtcpxr", "Event: presence", 1), "489"},
	} {
		assertUDPResponse(t, client, []byte(test.request), "SIP/2.0 "+test.want)
	}
	observer.waitCount(t, "datagram:rejected", 3)
	observer.waitCount(t, "response:405", 1)
	observer.waitCount(t, "response:415", 1)
	observer.waitCount(t, "response:489", 1)
}

func TestListenerCompactHeaderParity(t *testing.T) {
	const long = "Via: SIP/2.0/UDP PHONE-A\r\nFrom: <sip:a>;tag=from\r\nTo: <sip:b>;tag=to\r\nCall-ID: %s\r\n"
	compact := strings.NewReplacer("Via:", "V:", "From:", "f:", "To:", "t:", "Call-ID:", "i:").Replace(long)
	mixed := "v: SIP/2.0/UDP PHONE-B\r\ni: other\r\n" + strings.Replace(long, "From:", "F:", 1) + "t: <sip:c>\r\n"
	variants := []struct{ name, headers, retry string }{
		{"long", long, compact},
		{"compact", compact, long},
		{"mixed", mixed, long},
		{"empty-long", "Call-ID:\r\n" + compact, long},
	}

	server, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	published := make(chan Publish, 2*len(variants))
	listener, err := New(Config{DedupeWindow: time.Hour, Handler: func(_ context.Context, p Publish) { published <- p }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- listener.Serve(ctx, server) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Serve returned %v", err)
			}
		case <-time.After(time.Second):
			t.Error("listener did not stop after cancellation")
		}
	}()
	client, err := net.DialUDP("udp", nil, server.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	for _, variant := range variants {
		t.Run(variant.name, func(t *testing.T) {
			const cseq = "1 PUBLISH"
			packet := func(headers string) []byte {
				return []byte("PUBLISH sip:x SIP/2.0\r\n" + fmt.Sprintf(headers, variant.name) +
					"CSeq: " + cseq + "\r\nContent-Type: application/vq-rtcpxr\r\nEvent: vq-rtcpxr\r\n\r\nbody")
			}
			reply := assertUDPResponse(t, client, packet(variant.headers), "SIP/2.0 200 OK\r\n")
			for _, want := range []string{
				"Via: SIP/2.0/UDP PHONE-A;received=127.0.0.1", "From: <sip:a>;tag=from", "To: <sip:b>;tag=to",
				"Call-ID: " + variant.name, "CSeq: " + cseq,
			} {
				if !strings.Contains(reply, "\r\n"+want+"\r\n") {
					t.Errorf("reply missing %q", want)
				}
			}
			select {
			case p := <-published:
				if p.CallID != variant.name || p.CSeq != cseq {
					t.Errorf("handler received Call-ID/CSeq %q/%q, want %q/%q", p.CallID, p.CSeq, variant.name, cseq)
				}
			case <-time.After(time.Second):
				t.Error("handler did not receive a new Call-ID")
			}
			if retry := assertUDPResponse(t, client, packet(variant.retry), "SIP/2.0 200 OK\r\n"); retry != reply {
				t.Error("retransmission with alternate header spelling did not reuse the reply")
			}
		})
	}

	for _, tc := range []struct{ status, method, contentType, event string }{
		{"405", "OPTIONS", "application/vq-rtcpxr", "vq-rtcpxr"},
		{"415", "PUBLISH", "text/plain", "vq-rtcpxr"},
		{"489", "PUBLISH", "application/vq-rtcpxr", "presence"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			packet := func(headers string) []byte {
				return []byte(tc.method + " sip:x SIP/2.0\r\n" + fmt.Sprintf(headers, "rejected") +
					"CSeq: 1 " + tc.method + "\r\nContent-Type: " + tc.contentType + "\r\nEvent: " + tc.event + "\r\n\r\n")
			}
			status := "SIP/2.0 " + tc.status + " "
			want := assertUDPResponse(t, client, packet(long), status)
			if got := assertUDPResponse(t, client, packet(compact), status); got != want {
				t.Errorf("compact %s reply differs from long reply: %q", tc.status, got)
			}
		})
	}

	t.Run("compact content-type and event", func(t *testing.T) {
		allCompact := []byte("PUBLISH sip:x SIP/2.0\r\n" +
			"v: SIP/2.0/UDP PHONE-A\r\n" +
			"f: <sip:a>;tag=from\r\n" +
			"t: <sip:b>;tag=to\r\n" +
			"i: compact-publish\r\n" +
			"CSeq: 1 PUBLISH\r\n" +
			"c: application/vq-rtcpxr\r\n ;charset=utf-8\r\n" +
			"O: vq-rtcpxr\r\n" +
			"m: <sip:phone@example.test>\r\n" +
			"l: 4\r\n\r\nbody")
		reply := assertUDPResponse(t, client, allCompact, "SIP/2.0 200 OK\r\n")
		select {
		case p := <-published:
			if p.CallID != "compact-publish" || p.CSeq != "1 PUBLISH" {
				t.Errorf("handler received Call-ID/CSeq %q/%q, want compact-publish/1 PUBLISH", p.CallID, p.CSeq)
			}
		case <-time.After(time.Second):
			t.Fatal("handler did not receive compact PUBLISH")
		}
		longRetry := []byte("PUBLISH sip:x SIP/2.0\r\n" +
			"Via: SIP/2.0/UDP PHONE-A\r\n" +
			"From: <sip:a>;tag=from\r\n" +
			"To: <sip:b>;tag=to\r\n" +
			"Call-ID: compact-publish\r\n" +
			"CSeq: 1 PUBLISH\r\n" +
			"Content-Type: application/vq-rtcpxr\r\n" +
			"Event: vq-rtcpxr\r\n\r\nbody")
		if retry := assertUDPResponse(t, client, longRetry, "SIP/2.0 200 OK\r\n"); retry != reply {
			t.Errorf("retransmission with long Content-Type/Event did not reuse cached reply")
		}

		badType := []byte("PUBLISH sip:x SIP/2.0\r\n" +
			"v: SIP/2.0/UDP PHONE-A\r\nf: <sip:a>;tag=from\r\nt: <sip:b>\r\ni: bad-c\r\nCSeq: 1 PUBLISH\r\n" +
			"c: text/plain\r\no: vq-rtcpxr\r\n\r\n")
		assertUDPResponse(t, client, badType, "SIP/2.0 415 ")

		badEvent := []byte("PUBLISH sip:x SIP/2.0\r\n" +
			"v: SIP/2.0/UDP PHONE-A\r\nf: <sip:a>;tag=from\r\nt: <sip:b>\r\ni: bad-o\r\nCSeq: 1 PUBLISH\r\n" +
			"c: application/vq-rtcpxr\r\no: presence\r\n\r\n")
		assertUDPResponse(t, client, badEvent, "SIP/2.0 489 ")
	})
}

func assertUDPResponse(t *testing.T, client *net.UDPConn, request []byte, want string) string {
	t.Helper()
	if _, err := client.Write(request); err != nil {
		t.Fatal(err)
	}
	if err := client.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 2048)
	n, err := client.Read(buffer)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	response := string(buffer[:n])
	if !strings.Contains(response, want) {
		t.Fatalf("response %q does not contain %q", response, want)
	}
	return response
}
