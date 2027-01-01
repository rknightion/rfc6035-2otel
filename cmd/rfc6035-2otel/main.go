// Command rfc6035-2otel receives RFC 6035 SIP PUBLISH reports and exports
// voice-quality observations over OTLP.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"golang.org/x/net/http/httpproxy"

	"github.com/rknightion/rfc6035-2otel/internal/config"
	"github.com/rknightion/rfc6035-2otel/internal/otelexport"
	"github.com/rknightion/rfc6035-2otel/internal/selfobs"
	"github.com/rknightion/rfc6035-2otel/internal/sip"
	"github.com/rknightion/rfc6035-2otel/internal/vqreport"
)

var (
	version   = "dev"
	commit    = "unknown"
	buildDate = "unknown"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("rfc6035-2otel", flag.ContinueOnError)
	flags.SetOutput(stderr)
	configPath := flags.String("config", "", "path to YAML configuration")
	healthAddress := flags.String("healthcheck", "", "send a SIP liveness probe to host:port or auto for the configured listener")
	showVersion := flags.Bool("version", false, "print version and exit")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		_, _ = fmt.Fprintf(stdout, "%s (commit %s, built %s)\n", version, commit, buildDate)
		return 0
	}
	if *healthAddress != "" {
		if err := healthcheck(ctx, *healthAddress, *configPath); err != nil {
			_, _ = fmt.Fprintf(stderr, "healthcheck: %v\n", err)
			return 1
		}
		return 0
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "load configuration: %v\n", err)
		return 1
	}
	address := net.JoinHostPort(cfg.Listen.Address, strconv.Itoa(cfg.Listen.Port))
	logger, err := newLogger(cfg.Log.Level, stderr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "configure logging: %v\n", err)
		return 1
	}
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		logger.Error("OpenTelemetry SDK error", "error", err)
	}))

	providers, err := newProviders(ctx, *cfg)
	if err != nil {
		logger.Error("build OpenTelemetry providers", "error", err)
		return 1
	}
	senderNames := make([]string, 0, len(cfg.Senders)+1)
	senderNames = append(senderNames, "unknown")
	for _, sender := range cfg.Senders {
		senderNames = append(senderNames, sender.Name)
	}
	selfRecorder, err := selfobs.New(providers.metrics, selfobs.BuildInfo{
		Version: version, Revision: commit, Date: buildDate, GoVersion: runtime.Version(),
	}, senderNames)
	if err != nil {
		logger.Error("build self-observability recorder", "error", err)
		_ = providers.Shutdown(context.Background())
		return 1
	}
	providers.outcomes.Set(selfRecorder)
	exporter, err := otelexport.New(providers.metrics, providers.logs, cfg.SenderName)
	if err != nil {
		logger.Error("build report exporter", "error", err)
		_ = providers.Shutdown(context.Background())
		return 1
	}

	listener, err := sip.New(sip.Config{
		Address:      address,
		DedupeWindow: cfg.DedupeWindow,
		Observer:     selfRecorder,
		SenderName:   cfg.SenderName,
		Logger:       logger,
		Handler: func(handlerCtx context.Context, publish sip.Publish) {
			started := time.Now()
			report, parseErr := vqreport.Parse(publish.Body)
			if parseErr != nil {
				_ = selfRecorder.RecordCollection(handlerCtx, time.Since(started), parseErrorType(parseErr))
				logger.Warn("reject voice-quality report", "source", publish.RemoteAddr.String(), "sip_call_id", publish.CallID, "error", parseErr)
				return
			}
			sender := cfg.SenderName(sourceAddress(publish.RemoteAddr))
			_ = selfRecorder.RecordReport(handlerCtx, report.Dialect.String(), report.ReportType, sender)
			exporter.Export(handlerCtx, exportReport(report, publish))
			_ = selfRecorder.RecordCollection(handlerCtx, time.Since(started), "")
			logger.Info("export voice-quality report", "source", publish.RemoteAddr.String(), "call_id", report.CallID, "report_type", report.ReportType, "dialect", report.Dialect.String())
		},
	})
	if err != nil {
		logger.Error("configure SIP listener", "error", err)
		_ = providers.Shutdown(context.Background())
		return 1
	}

	logger.Info("rfc6035-2otel started", "version", version, "commit", commit, "listen", address)
	serveErr := listener.ListenAndServe(ctx)
	// The listener has already used its share of the ten-second shutdown budget.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second-sip.ReadPollInterval-sip.DrainTimeout)
	defer cancel()
	shutdownErr := providers.Shutdown(shutdownCtx)
	if serveErr != nil {
		logger.Error("SIP listener stopped", "error", serveErr)
	}
	if shutdownErr != nil {
		logger.Error("shutdown OpenTelemetry providers", "error", shutdownErr)
	}
	if serveErr != nil || shutdownErr != nil {
		return 1
	}
	logger.Info("rfc6035-2otel stopped")
	return 0
}

func newLogger(level string, writer io.Writer) (*slog.Logger, error) {
	levels := map[string]slog.Level{
		"debug": slog.LevelDebug,
		"info":  slog.LevelInfo,
		"warn":  slog.LevelWarn,
		"error": slog.LevelError,
	}
	parsed, ok := levels[level]
	if !ok {
		return nil, fmt.Errorf("unknown log level %q", level)
	}
	return slog.New(slog.NewJSONHandler(writer, &slog.HandlerOptions{Level: parsed})), nil
}

type providers struct {
	metrics  *sdkmetric.MeterProvider
	logs     *sdklog.LoggerProvider
	outcomes *exportOutcomeSink
}

func newProviders(ctx context.Context, cfg config.Config) (*providers, error) {
	if err := cfg.ValidateOTLP(); err != nil {
		return nil, err
	}
	var metricExporter sdkmetric.Exporter
	var logExporter sdklog.Exporter
	var err error
	switch cfg.OTLP.Protocol {
	case "http":
		plaintextHTTP := isPlaintextHTTP(cfg.OTLP.Endpoint)
		metricsClient, err := newOTLPHTTPClient(cfg.OTLP.Endpoint, "METRICS")
		if err != nil {
			return nil, fmt.Errorf("configure OTLP/HTTP metric client: %w", err)
		}
		metricOpts := []otlpmetrichttp.Option{
			otlpmetrichttp.WithEndpointURL(otlpHTTPURL(cfg.OTLP.Endpoint, "metrics")),
			otlpmetrichttp.WithHTTPClient(metricsClient),
		}
		if plaintextHTTP {
			// Clear SDK-level TLS env config on plaintext HTTP so inherited
			// OTEL_EXPORTER_OTLP*_CERTIFICATE variables remain unused instead of
			// triggering errInsecureEndpointWithTLS inside otlpmetrichttp.New.
			metricOpts = append(metricOpts, otlpmetrichttp.WithTLSClientConfig(nil))
		}
		if len(cfg.OTLP.Headers) > 0 {
			metricOpts = append(metricOpts, otlpmetrichttp.WithHeaders(cfg.OTLP.Headers))
		}
		metricExporter, err = otlpmetrichttp.New(ctx, metricOpts...)
		if err != nil {
			return nil, fmt.Errorf("create OTLP/HTTP metric exporter: %w", err)
		}

		logsClient, err := newOTLPHTTPClient(cfg.OTLP.Endpoint, "LOGS")
		if err != nil {
			return nil, fmt.Errorf("configure OTLP/HTTP log client: %w", err)
		}
		logOpts := []otlploghttp.Option{
			otlploghttp.WithEndpointURL(otlpHTTPURL(cfg.OTLP.Endpoint, "logs")),
			otlploghttp.WithHTTPClient(logsClient),
		}
		if plaintextHTTP {
			logOpts = append(logOpts, otlploghttp.WithTLSClientConfig(nil))
		}
		if len(cfg.OTLP.Headers) > 0 {
			logOpts = append(logOpts, otlploghttp.WithHeaders(cfg.OTLP.Headers))
		}
		logExporter, err = otlploghttp.New(ctx, logOpts...)
		if err != nil {
			return nil, fmt.Errorf("create OTLP/HTTP log exporter: %w", err)
		}
	case "grpc":
		endpoint, insecure, parseErr := grpcEndpoint(cfg.OTLP.Endpoint)
		if parseErr != nil {
			return nil, parseErr
		}
		var metricOptions []otlpmetricgrpc.Option
		var logOptions []otlploggrpc.Option
		if insecure {
			metricOptions = append(metricOptions, otlpmetricgrpc.WithEndpoint(endpoint), otlpmetricgrpc.WithInsecure())
			logOptions = append(logOptions, otlploggrpc.WithEndpoint(endpoint), otlploggrpc.WithInsecure())
		} else {
			// Pass an explicit https:// target so OTEL_EXPORTER_OTLP_*INSECURE
			// cannot downgrade TLS-enabled or bare host:port gRPC endpoints.
			metricOptions = append(metricOptions, otlpmetricgrpc.WithEndpointURL("https://"+endpoint))
			logOptions = append(logOptions, otlploggrpc.WithEndpointURL("https://"+endpoint))
		}
		if len(cfg.OTLP.Headers) > 0 {
			metricOptions = append(metricOptions, otlpmetricgrpc.WithHeaders(cfg.OTLP.Headers))
			logOptions = append(logOptions, otlploggrpc.WithHeaders(cfg.OTLP.Headers))
		}
		metricExporter, err = otlpmetricgrpc.New(ctx, metricOptions...)
		if err != nil {
			return nil, fmt.Errorf("create OTLP/gRPC metric exporter: %w", err)
		}
		logExporter, err = otlploggrpc.New(ctx, logOptions...)
		if err != nil {
			return nil, fmt.Errorf("create OTLP/gRPC log exporter: %w", err)
		}
	default:
		return nil, fmt.Errorf("unsupported OTLP protocol %q", cfg.OTLP.Protocol)
	}

	outcomes := &exportOutcomeSink{}
	metricExporter = metricExporterWithOutcomes{Exporter: metricExporter, protocol: cfg.OTLP.Protocol, outcomes: outcomes}
	logExporter = logExporterWithOutcomes{Exporter: logExporter, protocol: cfg.OTLP.Protocol, outcomes: outcomes}

	res, err := newResource(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create OpenTelemetry resource: %w", err)
	}
	metricProvider := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExporter, sdkmetric.WithInterval(5*time.Second))),
	)
	logProvider := sdklog.NewLoggerProvider(
		sdklog.WithResource(res),
		sdklog.WithProcessor(sdklog.NewBatchProcessor(logExporter)),
	)
	return &providers{metrics: metricProvider, logs: logProvider, outcomes: outcomes}, nil
}

func newResource(ctx context.Context, cfg config.Config) (*resource.Resource, error) {
	res, err := resource.New(ctx,
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
		resource.WithHost(),
		// Explicit application identity is last so it overrides values from the
		// standard environment while all other OTEL_RESOURCE_ATTRIBUTES survive.
		resource.WithAttributes(
			semconv.ServiceName(cfg.Service.Name),
			semconv.ServiceVersion(cfg.Service.Version),
			semconv.ServiceInstanceID(hostname()),
		),
	)
	if err != nil && !errors.Is(err, resource.ErrPartialResource) && !errors.Is(err, resource.ErrSchemaURLConflict) {
		return nil, err
	}
	return res, nil
}

func parseErrorType(err error) string {
	if errors.Is(err, vqreport.ErrUnrecognizedDialect) {
		return "unrecognized_dialect"
	}
	if errors.Is(err, vqreport.ErrInvalidInput) {
		return "invalid_input"
	}
	return "invalid_value"
}

func (p *providers) Shutdown(ctx context.Context) error {
	return errors.Join(p.metrics.Shutdown(ctx), p.logs.Shutdown(ctx))
}

var errHTTPRedirectNotAllowed = errors.New("HTTP redirects are not allowed")

func isPlaintextHTTP(endpoint string) bool {
	parsed, err := url.Parse(endpoint)
	return err == nil && parsed.Scheme == "http"
}

// newOTLPHTTPClient constructs a non-redirecting HTTP client while preserving
// the standard OTel environment timeout, TLS certificate, and proxy settings
// that WithHTTPClient would otherwise bypass.
func newOTLPHTTPClient(endpoint, signalPrefix string) (*http.Client, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}
	insecure := parsed.Scheme == "http"

	proxyFunc := httpproxy.FromEnvironment().ProxyFunc()
	transport := &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) {
			return proxyFunc(req.URL)
		},
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	if !insecure {
		tlsCfg, tlsErr := otlpHTTPTLSFromEnv(signalPrefix)
		if tlsErr != nil {
			return nil, fmt.Errorf("load OTLP TLS configuration: %w", tlsErr)
		}
		transport.TLSClientConfig = tlsCfg
	}

	return &http.Client{
		Transport: transport,
		Timeout:   otlpHTTPTimeoutFromEnv(signalPrefix),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errHTTPRedirectNotAllowed
		},
	}, nil
}

func otlpHTTPTimeoutFromEnv(signalPrefix string) time.Duration {
	const defaultTimeout = 10 * time.Second
	for _, key := range []string{
		"OTEL_EXPORTER_OTLP_" + signalPrefix + "_TIMEOUT",
		"OTEL_EXPORTER_OTLP_TIMEOUT",
	} {
		if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
			ms, err := strconv.Atoi(raw)
			if err == nil {
				return time.Duration(ms) * time.Millisecond
			}
			otel.Handle(fmt.Errorf("invalid %s value %q: %w", key, raw, err))
		}
	}
	return defaultTimeout
}

func otlpHTTPTLSFromEnv(signalPrefix string) (*tls.Config, error) {
	var rootCAs *x509.CertPool
	var tlsErr error
	for _, key := range []string{
		"OTEL_EXPORTER_OTLP_" + signalPrefix + "_CERTIFICATE",
		"OTEL_EXPORTER_OTLP_CERTIFICATE",
	} {
		if path := strings.TrimSpace(os.Getenv(key)); path != "" {
			rootCAs, tlsErr = loadCertPool(path)
			break
		}
	}
	var certs []tls.Certificate
	for _, pair := range [][2]string{
		{"OTEL_EXPORTER_OTLP_" + signalPrefix + "_CLIENT_CERTIFICATE", "OTEL_EXPORTER_OTLP_" + signalPrefix + "_CLIENT_KEY"},
		{"OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE", "OTEL_EXPORTER_OTLP_CLIENT_KEY"},
	} {
		certPath := strings.TrimSpace(os.Getenv(pair[0]))
		keyPath := strings.TrimSpace(os.Getenv(pair[1]))
		if certPath != "" && keyPath != "" {
			var err error
			certs, err = loadClientCertificates(certPath, keyPath)
			tlsErr = errors.Join(tlsErr, err)
			break
		}
	}
	if tlsErr != nil {
		return nil, tlsErr
	}
	if rootCAs == nil && len(certs) == 0 {
		return nil, nil
	}
	return &tls.Config{
		RootCAs:      rootCAs,
		Certificates: certs,
		MinVersion:   tls.VersionTLS12,
	}, nil
}

func loadCertPool(path string) (*x509.CertPool, error) {
	pemBytes, err := os.ReadFile(path) //nolint:gosec // G304: path comes from operator-configured OTLP TLS environment variables.
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, errors.New("certificate not added")
	}
	return pool, nil
}

func loadClientCertificates(certPath, keyPath string) ([]tls.Certificate, error) {
	certPEM, err := os.ReadFile(certPath) //nolint:gosec // G304: path comes from operator-configured OTLP TLS environment variables.
	if err != nil {
		return nil, err
	}
	keyPEM, err := os.ReadFile(keyPath) //nolint:gosec // G304: path comes from operator-configured OTLP TLS environment variables.
	if err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	return []tls.Certificate{cert}, nil
}

func otlpHTTPURL(base, signal string) string {
	base = strings.TrimRight(base, "/")
	for _, existing := range []string{"metrics", "logs"} {
		base = strings.TrimSuffix(base, "/v1/"+existing)
	}
	return base + "/v1/" + signal
}

func grpcEndpoint(raw string) (endpoint string, insecure bool, err error) {
	if !strings.Contains(raw, "://") {
		return raw, false, nil
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", false, fmt.Errorf("parse OTLP/gRPC endpoint: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", false, fmt.Errorf("otlp.endpoint scheme must be http or https for gRPC")
	}
	if parsed.Host == "" || (parsed.Path != "" && parsed.Path != "/") {
		return "", false, fmt.Errorf("otlp.endpoint for gRPC must contain only a host and optional port")
	}
	return parsed.Host, parsed.Scheme == "http", nil
}

func hostname() string {
	name, err := os.Hostname()
	if err != nil || strings.TrimSpace(name) == "" {
		return "unknown"
	}
	return name
}

func exportReport(report vqreport.Report, publish sip.Publish) otelexport.Report {
	fields := make(map[string]string, len(report.Fields)+2)
	// next remembers the last number tried for each repeated name.
	next := make(map[string]int)
	for _, field := range report.Fields {
		key := field.Key
		if _, exists := fields[key]; exists {
			n := max(next[key], 1)
			for {
				n++
				candidate := fmt.Sprintf("%s[%d]", key, n)
				if _, found := fields[candidate]; !found {
					next[key], key = n, candidate
					break
				}
			}
		}
		fields[key] = field.Value
	}
	fields["SIP.Call-ID"] = publish.CallID
	fields["SIP.CSeq"] = publish.CSeq
	return otelexport.Report{
		Dialect:           report.Dialect.String(),
		ReportType:        report.ReportType,
		CallID:            report.CallID,
		Timestamp:         report.EventTime(),
		SourceAddress:     sourceAddress(publish.RemoteAddr),
		SourcePort:        sourcePort(publish.RemoteAddr),
		RawReport:         string(publish.Body),
		Fields:            fields,
		LocalMOSLQ:        report.LocalMetrics.MOSLQ,
		RemoteMOSLQ:       report.RemoteMetrics.MOSLQ,
		LocalMOSCQ:        report.LocalMetrics.MOSCQ,
		RemoteMOSCQ:       report.RemoteMetrics.MOSCQ,
		LocalRFactorLQ:    report.LocalMetrics.RLQ,
		RemoteRFactorLQ:   report.RemoteMetrics.RLQ,
		LocalRFactorCQ:    report.LocalMetrics.RCQ,
		RemoteRFactorCQ:   report.RemoteMetrics.RCQ,
		LocalPacketLoss:   report.LocalMetrics.PacketLoss,
		RemotePacketLoss:  report.RemoteMetrics.PacketLoss,
		LocalDiscardRate:  report.LocalMetrics.DiscardRate,
		RemoteDiscardRate: report.RemoteMetrics.DiscardRate,
		LocalRTD:          report.LocalMetrics.RoundTripDelay,
		RemoteRTD:         report.RemoteMetrics.RoundTripDelay,
		LocalOneWayDelay:  report.LocalMetrics.OneWayDelay,
		RemoteOneWayDelay: report.RemoteMetrics.OneWayDelay,
		LocalIAJ:          report.LocalMetrics.IAJ,
		RemoteIAJ:         report.RemoteMetrics.IAJ,
		LocalMAJ:          report.LocalMetrics.MAJ,
		RemoteMAJ:         report.RemoteMetrics.MAJ,
	}
}

func sourcePort(address net.Addr) int {
	if udp, ok := address.(*net.UDPAddr); ok {
		return udp.Port
	}
	_, rawPort, err := net.SplitHostPort(address.String())
	if err != nil {
		return 0
	}
	port, _ := strconv.Atoi(rawPort)
	return port
}

type exportRecorder interface {
	RecordExport(ctx context.Context, signal, protocol string, count int64, err error) error
}

type exportOutcomeSink struct {
	mu       sync.RWMutex
	recorder exportRecorder
}

func (s *exportOutcomeSink) Set(recorder exportRecorder) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recorder = recorder
}

func (s *exportOutcomeSink) Record(ctx context.Context, signal, protocol string, count int, err error) {
	s.mu.RLock()
	recorder := s.recorder
	s.mu.RUnlock()
	if recorder == nil {
		return
	}
	if rejected, ok := partialSuccessRejected(err); ok {
		total := int64(count)
		rejected = max(0, min(rejected, total))
		accepted := total - rejected
		if accepted > 0 {
			_ = recorder.RecordExport(ctx, signal, protocol, accepted, nil)
		}
		if rejected > 0 {
			_ = recorder.RecordExport(ctx, signal, protocol, rejected, rejectedExportError{err: err})
		}
		return
	}
	// The exporters' PartialSuccess reports error.type "rejected", and error.type
	// is found anywhere in the chain. A batch that also failed for another
	// reason was not merely rejected, so name it by its outer type instead.
	var typed interface{ ErrorType() string }
	if errors.As(err, &typed) && typed.ErrorType() == "rejected" {
		err = mixedExportError{err: err}
	}
	_ = recorder.RecordExport(ctx, signal, protocol, int64(count), err)
}

type rejectedExportError struct {
	err error
}

func (e rejectedExportError) Error() string     { return e.err.Error() }
func (e rejectedExportError) ErrorType() string { return "rejected" }
func (e rejectedExportError) Unwrap() error     { return e.err }

type mixedExportError struct {
	err error
}

func (e mixedExportError) Error() string { return e.err.Error() }
func (e mixedExportError) Unwrap() error { return e.err }

// ErrorType names the type the way semconv.ErrorType does for an untyped
// error, looking past single fmt.Errorf wrappers.
func (e mixedExportError) ErrorType() string {
	err := e.err
	for reflect.TypeOf(err) == fmtWrapErrorType {
		next := errors.Unwrap(err)
		if next == nil {
			break
		}
		err = next
	}
	t := reflect.TypeOf(err)
	if t.PkgPath() != "" && t.Name() != "" {
		return t.PkgPath() + "." + t.Name()
	}
	return t.String()
}

// fmtWrapErrorType is the type fmt.Errorf returns for a single %w.
var fmtWrapErrorType = reflect.TypeOf(fmt.Errorf("%w", errors.ErrUnsupported))

const otlpExporterPkgPrefix = "go.opentelemetry.io/otel/exporters/otlp/"

// partialSuccessRejected reports whether err consists solely of OTLP
// PartialSuccess error(s) and returns the total rejected item count.
// The OTel Go OTLP exporters keep PartialSuccess in package-internal types,
// so this walks wrapped/joined error chains and reads RejectedItems by
// reflection. If any non-partial-success error is present alongside it, the
// function returns false so the full batch is counted as failed.
func partialSuccessRejected(err error) (int64, bool) {
	if err == nil {
		return 0, false
	}
	var rejected int64
	var found bool
	var walk func(error) bool
	walk = func(e error) bool {
		if e == nil {
			return true
		}
		if n, ok := otlpPartialSuccessRejected(e); ok {
			rejected += n
			found = true
			return true
		}
		switch unwrapped := e.(type) { //nolint:errorlint // inspects one wrapper layer at a time; errors.As would skip sibling branches.
		case interface{ Unwrap() []error }:
			subs := unwrapped.Unwrap()
			if len(subs) == 0 {
				return false
			}
			for _, sub := range subs {
				if !walk(sub) {
					return false
				}
			}
			return true
		case interface{ Unwrap() error }:
			next := unwrapped.Unwrap()
			if next == nil {
				return false
			}
			return walk(next)
		default:
			return false
		}
	}
	if !walk(err) || !found {
		return 0, false
	}
	return rejected, true
}

func otlpPartialSuccessRejected(err error) (int64, bool) {
	v := reflect.ValueOf(err)
	if !v.IsValid() {
		return 0, false
	}
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return 0, false
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return 0, false
	}
	t := v.Type()
	if t.Name() != "PartialSuccess" || !strings.HasPrefix(t.PkgPath(), otlpExporterPkgPrefix) {
		return 0, false
	}
	field := v.FieldByName("RejectedItems")
	if !field.IsValid() || !field.CanInt() {
		return 0, false
	}
	return field.Int(), true
}

type metricExporterWithOutcomes struct {
	sdkmetric.Exporter
	protocol string
	outcomes *exportOutcomeSink
}

func (e metricExporterWithOutcomes) Export(ctx context.Context, metrics *metricdata.ResourceMetrics) error {
	// Count first: the SDK may reuse metrics once Export returns.
	points := dataPoints(metrics)
	err := e.Exporter.Export(ctx, metrics)
	e.outcomes.Record(ctx, "metrics", e.protocol, points, err)
	return err
}

// dataPoints counts the points of the aggregations this process's instruments use.
func dataPoints(metrics *metricdata.ResourceMetrics) int {
	count := 0
	for _, scope := range metrics.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Gauge[float64]:
				count += len(data.DataPoints)
			case metricdata.Sum[int64]:
				count += len(data.DataPoints)
			case metricdata.Histogram[float64]:
				count += len(data.DataPoints)
			}
		}
	}
	return count
}

type logExporterWithOutcomes struct {
	sdklog.Exporter
	protocol string
	outcomes *exportOutcomeSink
}

func (e logExporterWithOutcomes) Export(ctx context.Context, records []sdklog.Record) error {
	count := len(records)
	err := e.Exporter.Export(ctx, records)
	e.outcomes.Record(ctx, "logs", e.protocol, count, err)
	return err
}

func sourceAddress(address net.Addr) string {
	if udp, ok := address.(*net.UDPAddr); ok {
		return udp.IP.String()
	}
	host, _, err := net.SplitHostPort(address.String())
	if err == nil {
		return host
	}
	return address.String()
}

func probeHost(host string) string {
	ip := net.ParseIP(host)
	if !ip.IsUnspecified() {
		return host
	}
	if ip.To4() != nil {
		return "127.0.0.1"
	}
	return "::1"
}

func healthcheck(ctx context.Context, address, configPath string) error {
	if address != "auto" {
		return probe(ctx, address)
	}
	// Docker retains probe output. Keep configuration values and SIP replies out of it.
	cfg, err := config.Load(configPath)
	if err != nil {
		return errors.New("cannot load configuration")
	}
	address = net.JoinHostPort(probeHost(cfg.Listen.Address), strconv.Itoa(cfg.Listen.Port))
	if err := probe(ctx, address); err != nil {
		return errors.New("SIP probe failed")
	}
	return nil
}

func probe(ctx context.Context, address string) error {
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "udp", address)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	deadline := time.Now().Add(2 * time.Second)
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	request := "OPTIONS sip:" + address + " SIP/2.0\r\n" +
		"Via: SIP/2.0/UDP 127.0.0.1:5061;branch=z9hG4bKhealth;rport\r\n" +
		"From: <sip:health@localhost>;tag=health\r\n" +
		"To: <sip:" + address + ">\r\n" +
		"Call-ID: healthcheck\r\n" +
		"CSeq: 1 OPTIONS\r\nContent-Length: 0\r\n\r\n"
	if _, err := io.WriteString(conn, request); err != nil {
		return err
	}
	response := make([]byte, 1024)
	n, err := conn.Read(response)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(string(response[:n]), "SIP/2.0 405 ") {
		return fmt.Errorf("unexpected SIP response %q", strings.TrimSpace(string(response[:n])))
	}
	return nil
}
