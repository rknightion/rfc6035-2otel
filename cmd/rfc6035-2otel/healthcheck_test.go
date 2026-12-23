package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHealthcheckEffectiveListener(t *testing.T) {
	server, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	address := server.LocalAddr().String()
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := fmt.Sprintf("listen: {address: 0.0.0.0, port: %s}\notlp: {endpoint: http://localhost:4318}\n", port)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	probe := func(args ...string) {
		t.Helper()
		if err := server.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		request := make(chan string, 1)
		go func() {
			buf := make([]byte, 1024)
			n, peer, err := server.ReadFrom(buf)
			if err == nil {
				_, _ = server.WriteTo([]byte("SIP/2.0 405 Method Not Allowed\r\n\r\n"), peer)
			}
			request <- string(buf[:n])
		}()
		var stderr bytes.Buffer
		if code := run(t.Context(), args, io.Discard, &stderr); code != 0 {
			t.Fatalf("probe exited %d: %s", code, stderr.String())
		}
		if got := <-request; !strings.HasPrefix(got, "OPTIONS sip:"+address+" SIP/2.0\r\n") {
			t.Fatalf("wrong probe target: %q", got)
		}
	}
	t.Setenv("RFC6035_2OTEL_CONFIG_FILE", path)
	probe("-healthcheck", "auto")
	t.Setenv("RFC6035_2OTEL_CONFIG_FILE", path+".missing")
	probe("-config", path, "-healthcheck", "auto")
	t.Setenv("RFC6035_2OTEL_LISTEN__PORT", port)
	t.Setenv("RFC6035_2OTEL_LISTEN__ADDRESS", "127.0.0.1")
	t.Setenv("RFC6035_2OTEL_OTLP__ENDPOINT", "http://localhost:4318")
	t.Setenv("RFC6035_2OTEL_CONFIG_FILE", "")
	probe("-healthcheck", "auto")
	t.Setenv("RFC6035_2OTEL_LISTEN__PORT", "invalid")
	if run(t.Context(), []string{"-config", path, "-healthcheck", "auto"}, io.Discard, io.Discard) == 0 {
		t.Fatal("automatic probe ignored invalid port override")
	}
	probe("-healthcheck", address)
}

func TestProbeHost(t *testing.T) {
	for host, want := range map[string]string{
		"::":          "::1",
		"2001:db8::1": "2001:db8::1",
		"localhost":   "localhost",
	} {
		if got := probeHost(host); got != want {
			t.Errorf("probeHost(%q) = %q, want %q", host, got, want)
		}
	}
}
