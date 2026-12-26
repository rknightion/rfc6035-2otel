package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadYAMLAndEnvironmentPrecedence(t *testing.T) {
	t.Setenv("RFC6035_2OTEL_OTLP__ENDPOINT", "https://environment.example")
	t.Setenv("RFC6035_2OTEL_OTLP__HEADERS__AUTHORIZATION", "Bearer token")
	path := filepath.Join(t.TempDir(), "config.yaml")
	contents := []byte("listen:\n  address: 127.0.0.1\n  port: 5514\notlp:\n  endpoint: https://file.example\n  headers:\n    X-Tenant: tenant\n  protocol: grpc\ndedupe_window: 45s\nlog:\n  level: debug\nservice:\n  name: test-collector\n  version: 1.2.3\n")
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OTLP.Endpoint != "https://environment.example" {
		t.Fatalf("endpoint = %q", cfg.OTLP.Endpoint)
	}
	if cfg.OTLP.Headers["authorization"] != "Bearer token" {
		t.Fatalf("environment header = %q", cfg.OTLP.Headers["authorization"])
	}
	if cfg.OTLP.Headers["X-Tenant"] != "tenant" {
		t.Fatalf("YAML header = %q", cfg.OTLP.Headers["X-Tenant"])
	}
	if cfg.Listen.Port != 5514 || cfg.DedupeWindow != 45*time.Second || cfg.Service.Name != "test-collector" {
		t.Fatalf("loaded config = %#v", cfg)
	}
}

func TestLoadInvalidConfigurationNamesKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("otlp:\n  endpoint: https://example.invalid\nlisten:\n  port: 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "listen.port") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsInvalidAddresses(t *testing.T) {
	for _, tc := range []struct {
		name, endpoint, sender, wantKey string
	}{
		{"OTLP HTTP endpoint without a scheme", "192.0.2.10:4318", "192.0.2.20", "otlp.endpoint"},
		{"sender hostname", "https://collector.example.test", "phone-a.example.test", "senders[0].address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EnvPrefix+"OTLP__ENDPOINT", tc.endpoint)
			t.Setenv(EnvPrefix+"OTLP__PROTOCOL", "http")
			path := filepath.Join(t.TempDir(), "config.yaml")
			yaml := fmt.Sprintf("senders:\n  - address: %q\n    name: PHONE-A\n", tc.sender)
			if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), tc.wantKey) {
				t.Fatalf("Load() error = %v, want %s", err, tc.wantKey)
			}
		})
	}
}

func TestLoadRejectsUnknownYAMLKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("otlp:\n  endpoint: https://example.invalid\n  unexpected: value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "unexpected") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadSenderNames(t *testing.T) {
	const yaml = `otlp:
  endpoint: https://example.invalid
senders:
  - address: 192.0.2.1
    name: " Desk-Σ "
  - address: 192.0.2.2
    name: %q
`
	for _, test := range []struct {
		name, sender, wantError string
	}{
		{"case-insensitive duplicate", "desk-σ", `senders[1].name duplicates "desk-σ"`},
		{"reserved fallback", " UnKnOwN ", `senders[1].name "UnKnOwN" is reserved`},
		// Lowercasing keeps the two forms of lowercase sigma distinct.
		{"distinct display names", "Desk-ς", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(fmt.Sprintf(yaml, test.sender)), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("Load() error = %v, want %q", err, test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for address, want := range map[string]string{
				"192.0.2.1": "Desk-Σ",
				"192.0.2.2": "Desk-ς",
				"192.0.2.3": "unknown",
			} {
				if got := cfg.SenderName(address); got != want {
					t.Errorf("SenderName(%q) = %q, want %q", address, got, want)
				}
			}
		})
	}
}

func TestSenderAddressIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, configured, source, other string
	}{
		{"IPv6 spellings", "2001:0DB8:0000:0000:0000:0000:0000:0001", "2001:db8::1", "2001:db8::2"},
		{"IPv4-mapped IPv6", "::ffff:192.0.2.1", "192.0.2.1", "192.0.2.2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			cfg.OTLP.Endpoint = "https://example.invalid"
			cfg.Senders = []Sender{{Address: tc.configured, Name: "PHONE-A"}}
			if err := cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			if got := cfg.SenderName(tc.source); got != "PHONE-A" {
				t.Errorf("equivalent sender = %q, want PHONE-A", got)
			}
			if got := cfg.SenderName(tc.other); got != "unknown" {
				t.Errorf("different sender = %q, want unknown", got)
			}
			cfg.Senders = append(cfg.Senders, Sender{Address: tc.source, Name: "PHONE-B"})
			err := cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), "senders[1].address duplicates") {
				t.Fatalf("Validate() error = %v, want senders[1].address duplicates", err)
			}
			if strings.Contains(err.Error(), tc.configured) || strings.Contains(err.Error(), tc.source) {
				t.Errorf("duplicate error exposes an address: %v", err)
			}
		})
	}
}

func TestSendersLookupAndValidation(t *testing.T) {
	cfg := Default()
	cfg.OTLP.Endpoint = "https://example.invalid"
	cfg.Senders = []Sender{
		{Address: "10.0.0.139", Name: "deskie"},
		{Address: "10.0.50.175", Name: "extra"},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := cfg.SenderName("10.0.0.139"); got != "deskie" {
		t.Fatalf("known sender = %q", got)
	}
	if got := cfg.SenderName("192.0.2.1"); got != "unknown" {
		t.Fatalf("unknown sender = %q", got)
	}

	for _, senders := range [][]Sender{
		{{Address: "", Name: "deskie"}},
		{{Address: "10.0.0.139", Name: ""}},
		{{Address: "10.0.0.139", Name: "deskie"}, {Address: "10.0.0.139", Name: "extra"}},
		{{Address: "10.0.0.139", Name: "deskie"}, {Address: "10.0.50.175", Name: "deskie"}},
	} {
		cfg.Senders = senders
		if err := cfg.Validate(); err == nil {
			t.Fatalf("Validate(%#v) succeeded", senders)
		}
	}
}
