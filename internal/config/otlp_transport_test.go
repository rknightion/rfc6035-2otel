package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRejectsCredentialHeadersOverUnencryptedNonLoopback(t *testing.T) {
	const secret = "synthetic-secret-value"

	cases := []struct {
		name     string
		protocol string
		endpoint string
		yamlHdrs map[string]string
		envVars  map[string]string
		wantKey  string
	}{
		{
			name:     "http yaml authorization",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			yamlHdrs: map[string]string{"Authorization": "Bearer " + secret},
			wantKey:  "otlp.headers",
		},
		{
			name:     "http yaml proxy-authorization",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			yamlHdrs: map[string]string{"Proxy-Authorization": "Basic " + secret},
			wantKey:  "otlp.headers",
		},
		{
			name:     "http yaml x-api-key",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			yamlHdrs: map[string]string{"X-API-Key": secret},
			wantKey:  "otlp.headers",
		},
		{
			name:     "http yaml cookie",
			protocol: "http",
			endpoint: "http://[2001:db8::1]:4318",
			yamlHdrs: map[string]string{"Cookie": "session=" + secret},
			wantKey:  "otlp.headers",
		},
		{
			name:     "http app env authorization",
			protocol: "http",
			endpoint: "http://192.0.2.10:4318",
			envVars: map[string]string{
				EnvPrefix + "OTLP__HEADERS__AUTHORIZATION": "Bearer " + secret,
			},
			wantKey: "otlp.headers",
		},
		{
			name:     "http otel headers env",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS": "X-Tenant=team-a,Authorization=Bearer " + secret,
			},
			wantKey: "OTEL_EXPORTER_OTLP_HEADERS",
		},
		{
			name:     "http otel metrics headers env",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_METRICS_HEADERS": "x-api-key=" + secret,
			},
			wantKey: "OTEL_EXPORTER_OTLP_METRICS_HEADERS",
		},
		{
			name:     "http otel logs headers env",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_LOGS_HEADERS": "X-Auth-Token=" + secret,
			},
			wantKey: "OTEL_EXPORTER_OTLP_LOGS_HEADERS",
		},
		{
			name:     "http otel headers inherited by logs when only metrics overridden",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS":         "Authorization=Bearer " + secret,
				"OTEL_EXPORTER_OTLP_METRICS_HEADERS": "X-Tenant=team-a",
			},
			wantKey: "OTEL_EXPORTER_OTLP_HEADERS",
		},
		{
			name:     "http otel headers inherited by metrics when only logs overridden",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS":      "Authorization=Bearer " + secret,
				"OTEL_EXPORTER_OTLP_LOGS_HEADERS": "X-Tenant=team-a",
			},
			wantKey: "OTEL_EXPORTER_OTLP_HEADERS",
		},
		{
			name:     "http otel headers inherited when metrics override is whitespace",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS":         "Authorization=Bearer " + secret,
				"OTEL_EXPORTER_OTLP_METRICS_HEADERS": "   ",
				"OTEL_EXPORTER_OTLP_LOGS_HEADERS":    "X-Tenant=team-a",
			},
			wantKey: "OTEL_EXPORTER_OTLP_HEADERS",
		},
		{
			name:     "http otel headers inherited when logs override is malformed",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS":         "Authorization=Bearer " + secret,
				"OTEL_EXPORTER_OTLP_METRICS_HEADERS": "X-Tenant=team-a",
				"OTEL_EXPORTER_OTLP_LOGS_HEADERS":    "malformed-no-equals",
			},
			wantKey: "OTEL_EXPORTER_OTLP_HEADERS",
		},
		{
			name:     "http otel metrics credential header despite https per-signal endpoint env",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS":          "X-Tenant=team-a",
				"OTEL_EXPORTER_OTLP_METRICS_HEADERS":  "x-api-key=" + secret,
				"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": "https://secure.example.test:4318/v1/metrics",
			},
			wantKey: "OTEL_EXPORTER_OTLP_METRICS_HEADERS",
		},
		{
			name:     "http otel logs credential header despite https per-signal endpoint env",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS":       "X-Tenant=team-a",
				"OTEL_EXPORTER_OTLP_LOGS_HEADERS":  "X-Auth-Token=" + secret,
				"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT": "https://secure.example.test:4318/v1/logs",
			},
			wantKey: "OTEL_EXPORTER_OTLP_LOGS_HEADERS",
		},
		{
			name:     "grpc insecure yaml authorization",
			protocol: "grpc",
			endpoint: "http://collector.example.test:4317",
			yamlHdrs: map[string]string{"Authorization": "Bearer " + secret},
			wantKey:  "otlp.headers",
		},
		{
			name:     "grpc insecure otel headers env",
			protocol: "grpc",
			endpoint: "http://192.0.2.10:4317",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS": "X-Secret=" + secret,
			},
			wantKey: "OTEL_EXPORTER_OTLP_HEADERS",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.envVars {
				t.Setenv(k, v)
			}
			var b strings.Builder
			fmt.Fprintf(&b, "otlp:\n  protocol: %q\n  endpoint: %q\n", tc.protocol, tc.endpoint)
			if len(tc.yamlHdrs) > 0 {
				b.WriteString("  headers:\n")
				for k, v := range tc.yamlHdrs {
					fmt.Fprintf(&b, "    %s: %q\n", k, v)
				}
			}
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil {
				t.Fatalf("Load() succeeded for unencrypted non-loopback endpoint %q with credential headers", tc.endpoint)
			}
			if !strings.Contains(err.Error(), tc.wantKey) {
				t.Fatalf("Load() error = %v, want substring %q", err, tc.wantKey)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("Load() error leaked header value: %v", err)
			}
		})
	}
}

// otlploggrpc accepts only letters, digits, "-", "_" and "." in header names.
// Any other name makes it discard OTEL_EXPORTER_OTLP_LOGS_HEADERS and send the
// general headers instead, so the guard must check those.
func TestValidateOTLPUsesGRPCHeaderNameRule(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_HEADERS", "x-tenant=a")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_HEADERS", "x!tenant=a")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=synthetic-secret-value")

	cfg := Default()
	cfg.OTLP.Endpoint = "http://collector.example.test:4317"
	cfg.OTLP.Protocol = "grpc"
	err := cfg.ValidateOTLP()
	if err == nil || !strings.Contains(err.Error(), `OTEL_EXPORTER_OTLP_HEADERS header "Authorization"`) {
		t.Fatalf("grpc ValidateOTLP() = %v, want rejection of the fallback Authorization header", err)
	}

	// otlploghttp accepts the name, so the logs headers stay in effect.
	cfg.OTLP.Protocol = "http"
	if err := cfg.ValidateOTLP(); err != nil {
		t.Fatalf("http ValidateOTLP() = %v, want nil", err)
	}
}

func TestLoadAllowsSafeTransportAndNonCredentialHeaders(t *testing.T) {
	const secret = "synthetic-secret-value"

	cases := []struct {
		name     string
		protocol string
		endpoint string
		yamlHdrs map[string]string
		envVars  map[string]string
	}{
		{
			name:     "http localhost",
			protocol: "http",
			endpoint: "http://localhost:4318",
			yamlHdrs: map[string]string{"Authorization": "Bearer " + secret},
		},
		{
			name:     "http 127.0.0.1",
			protocol: "http",
			endpoint: "http://127.0.0.1:4318",
			yamlHdrs: map[string]string{"Authorization": "Bearer " + secret},
		},
		{
			name:     "http ipv6 loopback",
			protocol: "http",
			endpoint: "http://[::1]:4318",
			yamlHdrs: map[string]string{"Authorization": "Bearer " + secret},
		},
		{
			name:     "http ipv4-mapped ipv6 loopback",
			protocol: "http",
			endpoint: "http://[::ffff:127.0.0.1]:4318",
			yamlHdrs: map[string]string{"Authorization": "Bearer " + secret},
		},
		{
			name:     "http 127.0.1.1 with otel headers env",
			protocol: "http",
			endpoint: "http://127.0.1.1:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS": "Authorization=Bearer " + secret,
			},
		},
		{
			name:     "grpc insecure localhost",
			protocol: "grpc",
			endpoint: "http://localhost:4317",
			yamlHdrs: map[string]string{"Authorization": "Bearer " + secret},
		},
		{
			name:     "grpc insecure 127.0.0.1 with otel headers env",
			protocol: "grpc",
			endpoint: "http://127.0.0.1:4317",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS": "Authorization=Bearer " + secret,
			},
		},
		{
			name:     "grpc insecure ipv6 loopback",
			protocol: "grpc",
			endpoint: "http://[::1]:4317",
			yamlHdrs: map[string]string{"Authorization": "Bearer " + secret},
		},
		{
			name:     "grpc bare tls host:port",
			protocol: "grpc",
			endpoint: "collector.example.test:4317",
			yamlHdrs: map[string]string{"Authorization": "Bearer " + secret},
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS": "X-API-Key=" + secret,
			},
		},
		{
			name:     "grpc https",
			protocol: "grpc",
			endpoint: "https://collector.example.test:4317",
			yamlHdrs: map[string]string{"Authorization": "Bearer " + secret},
		},
		{
			name:     "http https",
			protocol: "http",
			endpoint: "https://collector.example.test:4318",
			yamlHdrs: map[string]string{"Authorization": "Bearer " + secret},
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS": "X-API-Key=" + secret,
			},
		},
		{
			name:     "http remote non-credential headers",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			yamlHdrs: map[string]string{"X-Tenant": "tenant-a", "X-Author": "docs"},
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS": "X-Scope-OrgID=team-a",
			},
		},
		{
			name:     "http remote no headers",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
		},
		{
			name:     "http remote unused traces credential header",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_TRACES_HEADERS": "Authorization=Bearer " + secret,
			},
		},
		{
			name:     "http remote unused profiles credential header",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_PROFILES_HEADERS": "X-API-Key=" + secret,
			},
		},
		{
			name:     "grpc insecure remote unused traces credential header",
			protocol: "grpc",
			endpoint: "http://collector.example.test:4317",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_TRACES_HEADERS": "Authorization=Bearer " + secret,
			},
		},
		{
			name:     "http remote both active signals override otel headers",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS":         "Authorization=Bearer " + secret,
				"OTEL_EXPORTER_OTLP_METRICS_HEADERS": "X-Tenant=metrics",
				"OTEL_EXPORTER_OTLP_LOGS_HEADERS":    "X-Tenant=logs",
			},
		},
		{
			name:     "http remote explicit yaml headers override otel env headers",
			protocol: "http",
			endpoint: "http://collector.example.test:4318",
			yamlHdrs: map[string]string{"X-Tenant": "team-a"},
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_HEADERS":         "Authorization=Bearer " + secret,
				"OTEL_EXPORTER_OTLP_METRICS_HEADERS": "X-API-Key=" + secret,
				"OTEL_EXPORTER_OTLP_LOGS_HEADERS":    "X-Auth-Token=" + secret,
			},
		},
		{
			name:     "https remote per-signal credential headers despite http per-signal endpoint env",
			protocol: "http",
			endpoint: "https://collector.example.test:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_METRICS_HEADERS":  "Authorization=Bearer " + secret,
				"OTEL_EXPORTER_OTLP_LOGS_HEADERS":     "X-API-Key=" + secret,
				"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": "http://insecure.example.test:4318/v1/metrics",
				"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT":    "http://insecure.example.test:4318/v1/logs",
			},
		},
		{
			name:     "http loopback per-signal credential headers",
			protocol: "http",
			endpoint: "http://127.0.0.1:4318",
			envVars: map[string]string{
				"OTEL_EXPORTER_OTLP_METRICS_HEADERS": "Authorization=Bearer " + secret,
				"OTEL_EXPORTER_OTLP_LOGS_HEADERS":    "X-API-Key=" + secret,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.envVars {
				t.Setenv(k, v)
			}
			var b strings.Builder
			fmt.Fprintf(&b, "otlp:\n  protocol: %q\n  endpoint: %q\n", tc.protocol, tc.endpoint)
			if len(tc.yamlHdrs) > 0 {
				b.WriteString("  headers:\n")
				for k, v := range tc.yamlHdrs {
					fmt.Fprintf(&b, "    %s: %q\n", k, v)
				}
			}
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path); err != nil {
				t.Fatalf("Load() unexpected error: %v", err)
			}
		})
	}
}
