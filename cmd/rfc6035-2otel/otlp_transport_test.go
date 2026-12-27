package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rknightion/rfc6035-2otel/internal/config"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
)

func freeUDPPort(t *testing.T) string {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, port, err := net.SplitHostPort(conn.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func TestRunRejectsRemotePlaintextAuthorizationHeader(t *testing.T) {
	const secret = "synthetic-startup-secret"

	cases := []struct {
		name     string
		protocol string
		endpoint string
		yamlHdrs string
		envVars  map[string]string
	}{
		{
			name:     "http yaml authorization",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			yamlHdrs: fmt.Sprintf("  headers:\n    Authorization: \"Bearer %s\"\n", secret),
		},
		{
			name:     "http otel headers env",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS": "Authorization=Bearer " + secret,
			},
		},
		{
			name:     "grpc insecure yaml authorization",
			protocol: "grpc",
			endpoint: "http://collector.example.test:4317",
			yamlHdrs: fmt.Sprintf("  headers:\n    Authorization: \"Bearer %s\"\n", secret),
		},
		{
			name:     "http otel headers inherited by logs when only metrics overridden",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS":         "Authorization=Bearer " + secret,
				"OTEL_EXPORTER_OTLP_METRICS_HEADERS": "X-Signal=metrics",
			},
		},
		{
			name:     "http otel metrics credential header despite https per-signal endpoint env",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_METRICS_HEADERS":  "Authorization=Bearer " + secret,
				"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": "https://secure.example.test:4318/v1/metrics",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.envVars {
				t.Setenv(k, v)
			}
			port := freeUDPPort(t)
			cfgPath := filepath.Join(t.TempDir(), "config.yaml")
			body := fmt.Sprintf("listen:\n  address: 127.0.0.1\n  port: %s\notlp:\n  protocol: %q\n  endpoint: %q\n%s",
				port, tc.protocol, tc.endpoint, tc.yamlHdrs)
			if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
			defer cancel()
			var stderr bytes.Buffer
			code := run(ctx, []string{"-config", cfgPath}, io.Discard, &stderr)
			if code == 0 {
				t.Fatalf("run() exited 0, expected startup failure; stderr=%s", stderr.String())
			}
			if strings.Contains(stderr.String(), secret) {
				t.Fatalf("stderr leaked credential value: %s", stderr.String())
			}
		})
	}
}

func TestOTLPHTTPRefusesRedirects(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
		for _, signal := range []string{"metrics", "logs"} {
			t.Run(fmt.Sprintf("%d/%s", status, signal), func(t *testing.T) {
				var targetHits atomic.Int64
				target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					targetHits.Add(1)
					w.WriteHeader(http.StatusOK)
				}))
				defer target.Close()

				var redirectHits atomic.Int64
				redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					redirectHits.Add(1)
					http.Redirect(w, &http.Request{Method: http.MethodPost}, target.URL+"/v1/"+signal, status)
				}))
				defer redirector.Close()

				cfg := config.Default()
				cfg.OTLP.Protocol = "http"
				cfg.OTLP.Endpoint = redirector.URL
				cfg.OTLP.Headers = map[string]string{"Authorization": "Bearer loopback-token"}

				p, err := newProviders(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					defer cancel()
					_ = p.Shutdown(ctx)
				})

				if err := exportThreeItems(t, p, signal); err == nil {
					t.Fatalf("ForceFlush succeeded despite HTTP %d redirect", status)
				}
				if redirectHits.Load() == 0 {
					t.Fatal("redirector received no requests")
				}
				if got := targetHits.Load(); got != 0 {
					t.Fatalf("redirect target received %d request(s), want 0", got)
				}
			})
		}
	}
}

func writeTestCertPEM(t *testing.T, dir, name string, der []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func generateTestClientCert(t *testing.T, dir string) (certPath, keyPath string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test-client"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPath = writeTestCertPEM(t, dir, "client.crt", der)
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPath = filepath.Join(dir, "client.key")
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

func TestOTLPHTTPPreservesTLSAndTimeoutAndProxyEnvironment(t *testing.T) {
	t.Run("tls_certificate_and_client_cert_env", func(t *testing.T) {
		var mu sync.Mutex
		var gotAuth []string
		var gotClientCerts int
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			gotAuth = append(gotAuth, r.Header.Get("Authorization"))
			if r.TLS != nil {
				gotClientCerts += len(r.TLS.PeerCertificates)
			}
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
		srv.TLS = &tls.Config{
			ClientAuth: tls.RequireAnyClientCert,
			MinVersion: tls.VersionTLS12,
		}
		srv.StartTLS()
		defer srv.Close()

		dir := t.TempDir()
		caPath := writeTestCertPEM(t, dir, "ca.crt", srv.Certificate().Raw)
		clientCertPath, clientKeyPath := generateTestClientCert(t, dir)

		t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", caPath)
		t.Setenv("OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE", clientCertPath)
		t.Setenv("OTEL_EXPORTER_OTLP_CLIENT_KEY", clientKeyPath)

		cfg := config.Default()
		cfg.OTLP.Protocol = "http"
		cfg.OTLP.Endpoint = srv.URL
		cfg.OTLP.Headers = map[string]string{"Authorization": "Bearer tls-token"}

		p, err := newProviders(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = p.Shutdown(ctx)
		})

		for _, signal := range []string{"metrics", "logs"} {
			if err := exportThreeItems(t, p, signal); err != nil {
				t.Fatalf("%s ForceFlush over HTTPS with env TLS failed: %v", signal, err)
			}
		}

		mu.Lock()
		defer mu.Unlock()
		if len(gotAuth) != 2 {
			t.Fatalf("TLS server received %d requests, want 2", len(gotAuth))
		}
		for i, auth := range gotAuth {
			if auth != "Bearer tls-token" {
				t.Errorf("request %d Authorization = %q, want Bearer tls-token", i, auth)
			}
		}
		if gotClientCerts != 2 {
			t.Fatalf("TLS server observed %d client certs, want 2", gotClientCerts)
		}
	})

	t.Run("timeout_env", func(t *testing.T) {
		for _, tc := range []struct {
			signal string
			envKey string
		}{
			{"metrics", "OTEL_EXPORTER_OTLP_METRICS_TIMEOUT"},
			{"logs", "OTEL_EXPORTER_OTLP_LOGS_TIMEOUT"},
		} {
			t.Run(tc.signal, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.Copy(io.Discard, r.Body)
					select {
					case <-time.After(150 * time.Millisecond):
						w.WriteHeader(http.StatusOK)
					case <-r.Context().Done():
					}
				}))
				defer srv.Close()

				t.Setenv(tc.envKey, "40")

				cfg := config.Default()
				cfg.OTLP.Protocol = "http"
				cfg.OTLP.Endpoint = srv.URL

				p, err := newProviders(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					defer cancel()
					_ = p.Shutdown(ctx)
				})

				flushCtx, cancelFlush := context.WithTimeout(t.Context(), 500*time.Millisecond)
				defer cancelFlush()
				var flushErr error
				if tc.signal == "metrics" {
					c, err := p.metrics.Meter("test").Int64Counter("test.timeout")
					if err != nil {
						t.Fatal(err)
					}
					c.Add(flushCtx, 1)
					flushErr = p.metrics.ForceFlush(flushCtx)
				} else {
					var rec log.Record
					rec.SetBody(attribute.StringValue("timeout-test"))
					p.logs.Logger("test").Emit(flushCtx, rec)
					flushErr = p.logs.ForceFlush(flushCtx)
				}
				if flushErr == nil {
					t.Fatal("ForceFlush succeeded despite 40ms OTLP timeout on 150ms server")
				}
			})
		}
	})

	t.Run("proxy_env", func(t *testing.T) {
		var mu sync.Mutex
		var proxiedPaths []string
		proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			proxiedPaths = append(proxiedPaths, r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
		defer proxySrv.Close()

		t.Setenv("HTTP_PROXY", proxySrv.URL)
		t.Setenv("NO_PROXY", "")

		cfg := config.Default()
		cfg.OTLP.Protocol = "http"
		cfg.OTLP.Endpoint = "http://collector.example.invalid:4318"

		p, err := newProviders(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = p.Shutdown(ctx)
		})

		for _, signal := range []string{"metrics", "logs"} {
			if err := exportThreeItems(t, p, signal); err != nil {
				t.Fatalf("%s ForceFlush through HTTP_PROXY failed: %v", signal, err)
			}
		}

		mu.Lock()
		defer mu.Unlock()
		if len(proxiedPaths) != 2 {
			t.Fatalf("proxy received %v, want 2 requests (/v1/metrics and /v1/logs)", proxiedPaths)
		}
	})
}

func TestOTLPGRPCBareTLSWorks(t *testing.T) {
	var mu sync.Mutex
	var gotAuth []string
	var gotPaths []string
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = append(gotAuth, r.Header.Get("authorization"))
		gotPaths = append(gotPaths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte{0, 0, 0, 0, 0})
		w.Header().Set("Grpc-Status", "0")
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	caPath := writeTestCertPEM(t, t.TempDir(), "ca.crt", srv.Certificate().Raw)
	t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", caPath)
	// Even if OTEL_EXPORTER_OTLP_INSECURE is set, bare host:port gRPC must keep TLS enabled.
	t.Setenv("OTEL_EXPORTER_OTLP_INSECURE", "true")

	cfg := config.Default()
	cfg.OTLP.Protocol = "grpc"
	cfg.OTLP.Endpoint = srv.Listener.Addr().String()
	cfg.OTLP.Headers = map[string]string{"Authorization": "Bearer grpc-tls-token"}

	p, err := newProviders(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = p.Shutdown(ctx)
	})

	for _, signal := range []string{"metrics", "logs"} {
		if err := exportThreeItems(t, p, signal); err != nil {
			t.Fatalf("%s ForceFlush over bare TLS gRPC failed: %v", signal, err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(gotPaths) != 2 {
		t.Fatalf("gRPC TLS server received %v, want 2 requests", gotPaths)
	}
	for i, auth := range gotAuth {
		if auth != "Bearer grpc-tls-token" {
			t.Errorf("gRPC request %d authorization = %q, want Bearer grpc-tls-token", i, auth)
		}
	}
}

func TestOTLPHeaderPrecedenceAndUnusedSignals(t *testing.T) {
	const secret = "synthetic-unused-secret"

	cases := []struct {
		name        string
		cfgHeaders  map[string]string
		envVars     map[string]string
		wantHeaders map[string]map[string]string
	}{
		{
			name: "unused traces and profiles credential headers do not block or get sent",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_TRACES_HEADERS":   "Authorization=Bearer " + secret,
				"OTEL_EXPORTER_OTLP_PROFILES_HEADERS": "X-API-Key=" + secret,
			},
		},
		{
			name: "per-signal overrides replace OTEL_EXPORTER_OTLP_HEADERS",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS":         "Authorization=Bearer " + secret,
				"OTEL_EXPORTER_OTLP_METRICS_HEADERS": "X-Signal=metrics",
				"OTEL_EXPORTER_OTLP_LOGS_HEADERS":    "X-Signal=logs",
			},
			wantHeaders: map[string]map[string]string{
				"/v1/metrics": {"X-Signal": "metrics"},
				"/v1/logs":    {"X-Signal": "logs"},
			},
		},
		{
			name:       "explicit otlp.headers override OTEL_EXPORTER_OTLP* env headers",
			cfgHeaders: map[string]string{"X-App": "collector"},
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS":         "Authorization=Bearer " + secret,
				"OTEL_EXPORTER_OTLP_METRICS_HEADERS": "X-API-Key=" + secret,
				"OTEL_EXPORTER_OTLP_LOGS_HEADERS":    "X-Auth-Token=" + secret,
			},
			wantHeaders: map[string]map[string]string{
				"/v1/metrics": {"X-App": "collector"},
				"/v1/logs":    {"X-App": "collector"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			received := make(map[string]http.Header)
			proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				received[r.URL.Path] = r.Header.Clone()
				mu.Unlock()
				w.WriteHeader(http.StatusOK)
			}))
			defer proxySrv.Close()

			t.Setenv("HTTP_PROXY", proxySrv.URL)
			t.Setenv("NO_PROXY", "")
			for k, v := range tc.envVars {
				t.Setenv(k, v)
			}

			cfg := config.Default()
			cfg.OTLP.Protocol = "http"
			cfg.OTLP.Endpoint = "http://collector.example.invalid:4318"
			if len(tc.cfgHeaders) > 0 {
				cfg.OTLP.Headers = tc.cfgHeaders
			}

			p, err := newProviders(t.Context(), cfg)
			if err != nil {
				t.Fatalf("newProviders() unexpected error: %v", err)
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = p.Shutdown(ctx)
			})

			for _, signal := range []string{"metrics", "logs"} {
				if err := exportThreeItems(t, p, signal); err != nil {
					t.Fatalf("%s ForceFlush failed: %v", signal, err)
				}
			}

			mu.Lock()
			defer mu.Unlock()
			for _, path := range []string{"/v1/metrics", "/v1/logs"} {
				hdrs, ok := received[path]
				if !ok {
					t.Fatalf("collector received no request for %s", path)
				}
				for _, forbidden := range []string{"Authorization", "X-Api-Key", "X-Auth-Token"} {
					if got := hdrs.Get(forbidden); got != "" {
						t.Errorf("%s unexpectedly sent %s=%q", path, forbidden, got)
					}
				}
				for k, want := range tc.wantHeaders[path] {
					if got := hdrs.Get(k); got != want {
						t.Errorf("%s header %s = %q, want %q", path, k, got, want)
					}
				}
			}
		})
	}
}

func TestOTLPHTTPAllowsInheritedTLSEnvOnPlaintextEndpoint(t *testing.T) {
	dir := t.TempDir()
	clientCertPath, clientKeyPath := generateTestClientCert(t, dir)

	// Generate a valid self-signed CA certificate for inherited OTLP TLS env vars.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	caPath := writeTestCertPEM(t, dir, "ca.crt", srv.Certificate().Raw)
	srv.Close()

	var mu sync.Mutex
	var gotPaths []string
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotPaths = append(gotPaths, r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer httpSrv.Close()

	t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", caPath)
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_CERTIFICATE", caPath)
	t.Setenv("OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE", clientCertPath)
	t.Setenv("OTEL_EXPORTER_OTLP_CLIENT_KEY", clientKeyPath)
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_CLIENT_CERTIFICATE", clientCertPath)
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_CLIENT_KEY", clientKeyPath)

	cfg := config.Default()
	cfg.OTLP.Protocol = "http"
	cfg.OTLP.Endpoint = httpSrv.URL

	p, err := newProviders(t.Context(), cfg)
	if err != nil {
		t.Fatalf("newProviders() failed on plaintext HTTP endpoint with inherited TLS env vars: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = p.Shutdown(ctx)
	})

	for _, signal := range []string{"metrics", "logs"} {
		if err := exportThreeItems(t, p, signal); err != nil {
			t.Fatalf("%s ForceFlush on plaintext HTTP failed: %v", signal, err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(gotPaths) != 2 {
		t.Fatalf("plaintext HTTP server received %v, want 2 requests", gotPaths)
	}
}

func TestOTLPHTTPRejectsMissingCertOnHTTPS(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", filepath.Join(t.TempDir(), "missing.crt"))

	cfg := config.Default()
	cfg.OTLP.Protocol = "http"
	cfg.OTLP.Endpoint = "https://collector.example.invalid:4318"

	if _, err := newProviders(t.Context(), cfg); err == nil {
		t.Fatal("newProviders() succeeded on HTTPS endpoint with missing OTEL_EXPORTER_OTLP_CERTIFICATE")
	}
}
