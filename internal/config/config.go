// Package config loads the collector configuration from YAML and environment variables.
package config

import (
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/rknightion/rfc6035-2otel/internal/sendername"
)

const EnvPrefix = "RFC6035_2OTEL_"

// Config contains all runtime configuration. Values are loaded in this order:
// defaults, YAML, then RFC6035_2OTEL_ environment variables. A double underscore
// in an environment variable represents YAML nesting; for example,
// RFC6035_2OTEL_OTLP__ENDPOINT overrides otlp.endpoint.
type Config struct {
	Listen       ListenConfig  `yaml:"listen"`
	OTLP         OTLPConfig    `yaml:"otlp"`
	DedupeWindow time.Duration `yaml:"dedupe_window"`
	Log          LogConfig     `yaml:"log"`
	Service      ServiceConfig `yaml:"service"`
	Senders      []Sender      `yaml:"senders"`
}

type ListenConfig struct {
	Address string `yaml:"address"`
	Port    int    `yaml:"port"`
}

type OTLPConfig struct {
	Endpoint string            `yaml:"endpoint"`
	Headers  map[string]string `yaml:"headers"`
	Protocol string            `yaml:"protocol"`
}

type LogConfig struct {
	Level string `yaml:"level"`
}

type ServiceConfig struct {
	Name    string `yaml:"name"`
	Version string `yaml:"version"`
}

// Sender gives a stable, bounded name to a report source address. Names become
// metric attributes, so the map must remain a small, explicit configuration.
type Sender struct {
	Address string `yaml:"address"`
	Name    string `yaml:"name"`
}

func Default() Config {
	return Config{
		Listen:       ListenConfig{Address: "0.0.0.0", Port: 5060},
		OTLP:         OTLPConfig{Headers: map[string]string{}, Protocol: "http"},
		DedupeWindow: 32 * time.Second,
		Log:          LogConfig{Level: "info"},
		Service:      ServiceConfig{Name: "rfc6035-2otel", Version: "dev"},
	}
}

const configFileEnv = EnvPrefix + "CONFIG_FILE"

// Load reads the supplied path or RFC6035_2OTEL_CONFIG_FILE, then applies
// environment overrides and validates the resulting configuration.
func Load(path string) (*Config, error) {
	if path == "" {
		path = os.Getenv(configFileEnv)
	}
	cfg := Default()
	if path != "" {
		contents, err := os.ReadFile(path) //nolint:gosec // G304: path is the operator-supplied configuration file path.
		if err != nil {
			return nil, fmt.Errorf("config file %q: %w", path, err)
		}
		decoder := yaml.NewDecoder(strings.NewReader(string(contents)))
		decoder.KnownFields(true)
		if err := decoder.Decode(&cfg); err != nil {
			return nil, fmt.Errorf("config file %q: %w", path, err)
		}
		if cfg.OTLP.Headers == nil {
			cfg.OTLP.Headers = map[string]string{}
		}
	}
	if err := applyEnvironment(&cfg, os.Environ()); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func applyEnvironment(cfg *Config, environ []string) error {
	for _, entry := range environ {
		key, value, found := strings.Cut(entry, "=")
		if !found || key == configFileEnv || !strings.HasPrefix(key, EnvPrefix) {
			continue
		}
		name := strings.ToLower(strings.TrimPrefix(key, EnvPrefix))
		name = strings.ReplaceAll(name, "__", ".")
		if err := applyEnvironmentValue(cfg, name, value); err != nil {
			return err
		}
	}
	return nil
}

func applyEnvironmentValue(cfg *Config, key, value string) error {
	parseInt := func() (int, error) {
		parsed, err := strconv.Atoi(value)
		if err != nil {
			return 0, fmt.Errorf("%s must be an integer: %w", key, err)
		}
		return parsed, nil
	}
	switch key {
	case "listen.address":
		cfg.Listen.Address = value
	case "listen.port":
		parsed, err := parseInt()
		if err != nil {
			return err
		}
		cfg.Listen.Port = parsed
	case "otlp.endpoint":
		cfg.OTLP.Endpoint = value
	case "otlp.protocol":
		cfg.OTLP.Protocol = value
	case "dedupe_window":
		parsed, err := time.ParseDuration(value)
		if err != nil {
			return fmt.Errorf("dedupe_window must be a duration: %w", err)
		}
		cfg.DedupeWindow = parsed
	case "log.level":
		cfg.Log.Level = value
	case "service.name":
		cfg.Service.Name = value
	case "service.version":
		cfg.Service.Version = value
	default:
		if strings.HasPrefix(key, "otlp.headers.") {
			header := strings.TrimPrefix(key, "otlp.headers.")
			if header == "" {
				return fmt.Errorf("otlp.headers key is empty")
			}
			if cfg.OTLP.Headers == nil {
				cfg.OTLP.Headers = map[string]string{}
			}
			cfg.OTLP.Headers[header] = value
			return nil
		}
		return fmt.Errorf("unknown environment configuration key %q", key)
	}
	return nil
}

func (c Config) Validate() error {
	if strings.TrimSpace(c.Listen.Address) == "" {
		return fmt.Errorf("listen.address is required")
	}
	if c.Listen.Port < 1 || c.Listen.Port > 65535 {
		return fmt.Errorf("listen.port must be between 1 and 65535")
	}
	if err := c.ValidateOTLP(); err != nil {
		return err
	}
	if c.DedupeWindow <= 0 {
		return fmt.Errorf("dedupe_window must be positive")
	}
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("log.level must be debug, info, warn, or error")
	}
	if strings.TrimSpace(c.Service.Name) == "" {
		return fmt.Errorf("service.name is required")
	}
	if strings.TrimSpace(c.Service.Version) == "" {
		return fmt.Errorf("service.version is required")
	}
	seenAddresses := make(map[netip.Addr]struct{}, len(c.Senders))
	seenNames := make(map[string]struct{}, len(c.Senders))
	for i, sender := range c.Senders {
		address := strings.TrimSpace(sender.Address)
		name := strings.TrimSpace(sender.Name)
		if address == "" {
			return fmt.Errorf("senders[%d].address is required", i)
		}
		ip := senderIP(address)
		if !ip.IsValid() {
			return fmt.Errorf("senders[%d].address must be an IP literal", i)
		}
		if name == "" {
			return fmt.Errorf("senders[%d].name is required", i)
		}
		if _, found := seenAddresses[ip]; found {
			return fmt.Errorf("senders[%d].address duplicates an earlier sender address", i)
		}
		seenAddresses[ip] = struct{}{}
		key := sendername.Key(name)
		if key == sendername.Unknown {
			return fmt.Errorf("senders[%d].name %q is reserved", i, name)
		}
		if _, found := seenNames[key]; found {
			return fmt.Errorf("senders[%d].name duplicates %q", i, name)
		}
		seenNames[key] = struct{}{}
	}
	return nil
}

// ValidateOTLP verifies that the OTLP endpoint, protocol, and transport-header
// configuration are valid and do not send credential headers over unencrypted
// transport to a non-loopback host.
func (c Config) ValidateOTLP() error {
	if strings.TrimSpace(c.OTLP.Endpoint) == "" {
		return fmt.Errorf("otlp.endpoint is required")
	}
	if c.OTLP.Protocol != "http" && c.OTLP.Protocol != "grpc" {
		return fmt.Errorf("otlp.protocol must be http or grpc")
	}
	host, unencrypted, err := validateEndpoint(c.OTLP.Endpoint, c.OTLP.Protocol)
	if err != nil {
		return err
	}
	if unencrypted && !isLoopbackHost(host) {
		if err := validateUnencryptedHeaders(c.OTLP.Headers, os.Environ()); err != nil {
			return err
		}
	}
	return nil
}

func validateEndpoint(endpoint, protocol string) (host string, unencrypted bool, err error) {
	// A bare gRPC endpoint is a TLS target, not a URL. Parse its authority
	// with the same URL checks without rewriting the configured endpoint.
	bareGRPC := protocol == "grpc" && !strings.Contains(endpoint, "://")
	if bareGRPC {
		endpoint = "https://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		if protocol == "grpc" {
			return "", false, fmt.Errorf("otlp.endpoint must be a host with optional port or an http:// or https:// URL")
		}
		return "", false, fmt.Errorf("otlp.endpoint must be an http:// or https:// URL with a host")
	}
	if u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(endpoint, "#") {
		return "", false, fmt.Errorf("otlp.endpoint must not contain user information, a query, or a fragment")
	}
	if protocol == "grpc" && u.Path != "" && (bareGRPC || u.Path != "/") {
		return "", false, fmt.Errorf("otlp.endpoint for gRPC must contain only a host and optional port")
	}
	return u.Hostname(), u.Scheme == "http", nil
}

func isLoopbackHost(host string) bool {
	trimmed := strings.TrimSpace(host)
	normalized := strings.TrimSuffix(strings.ToLower(trimmed), ".")
	if normalized == "localhost" || strings.HasSuffix(normalized, ".localhost") {
		return true
	}
	ip, err := netip.ParseAddr(trimmed)
	return err == nil && ip.Zone() == "" && ip.Unmap().IsLoopback()
}

func validateUnencryptedHeaders(headers map[string]string, environ []string) error {
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if isCredentialHeader(k) {
			return fmt.Errorf("otlp.headers header %q requires TLS (https:// or TLS-enabled gRPC) for non-loopback endpoint", k)
		}
	}

	var envEntries []string
	for _, entry := range environ {
		envKey, _, found := strings.Cut(entry, "=")
		if found && strings.HasPrefix(envKey, "OTEL_EXPORTER_OTLP_") && strings.HasSuffix(envKey, "HEADERS") {
			envEntries = append(envEntries, entry)
		}
	}
	sort.Strings(envEntries)
	for _, entry := range envEntries {
		envKey, rawVal, _ := strings.Cut(entry, "=")
		for pair := range strings.SplitSeq(rawVal, ",") {
			rawHeader, _, found := strings.Cut(pair, "=")
			if !found {
				continue
			}
			header := strings.TrimSpace(rawHeader)
			if header != "" && isCredentialHeader(header) {
				return fmt.Errorf("%s header %q requires TLS (https:// or TLS-enabled gRPC) for non-loopback endpoint", envKey, header)
			}
		}
	}
	return nil
}

func isCredentialHeader(key string) bool {
	segments := strings.FieldsFunc(strings.ToLower(key), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	normalized := strings.Join(segments, "_")
	for _, word := range []string{
		"authorization",
		"password",
		"passwd",
		"secret",
		"credential",
		"bearer",
		"cookie",
		"api_key",
		"apikey",
		"access_key",
		"accesskey",
		"token",
	} {
		if strings.Contains(normalized, word) {
			return true
		}
	}
	return slices.Contains(segments, "auth")
}

func senderIP(address string) netip.Addr {
	ip, err := netip.ParseAddr(address)
	if err != nil || ip.Zone() != "" {
		return netip.Addr{}
	}
	// UDP sources are rendered by net.IP.String(), which also unmaps IPv4.
	return ip.Unmap()
}

// SenderName returns the bounded configured sender name for address. Unknown
// sources intentionally collapse to one value to prevent metric cardinality.
func (c Config) SenderName(address string) string {
	ip := senderIP(strings.TrimSpace(address))
	if !ip.IsValid() {
		return sendername.Unknown
	}
	for _, sender := range c.Senders {
		if senderIP(strings.TrimSpace(sender.Address)) == ip {
			return strings.TrimSpace(sender.Name)
		}
	}
	return sendername.Unknown
}
