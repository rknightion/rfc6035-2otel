// Package sip accepts RFC 6035 voice-quality PUBLISH requests over UDP.
package sip

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultDedupeWindow = 32 * time.Second
	defaultMaxDatagram  = 65535

	// The retransmission cache is bounded as well as time limited. A phone sends
	// a report per call or interval, so 4096 entries covers well over 100 new
	// reports a second for the whole default window. When either limit is
	// reached the oldest entry goes first.
	maxCachedResponses = 4096
	maxCachedBytes     = 4 << 20

	// Handling a report is short and CPU bound, so a small number in flight is
	// enough. Further datagrams wait in the socket buffer.
	maxInFlight = 32

	// Allow one debug record per drop reason and SIP status in this window.
	diagnosticInterval = time.Second

	// DrainTimeout bounds the part of shutdown reserved for in-flight datagrams.
	DrainTimeout = 500 * time.Millisecond

	// ReadPollInterval bounds how long Serve waits on a single UDP read before
	// checking whether its context has been cancelled.
	ReadPollInterval = 200 * time.Millisecond
)

// Publish is a validated SIP PUBLISH report delivered once per Call-ID/CSeq
// pair during the configured deduplication window.
type Publish struct {
	Body       []byte
	CallID     string
	CSeq       string
	RemoteAddr net.Addr
}

// Handler receives each non-duplicate, valid voice-quality PUBLISH request.
type Handler func(context.Context, Publish)

// Observer receives bounded operational events from the UDP/SIP boundary.
// Implementations must not retain raw datagrams or addresses.
type Observer interface {
	RecordDatagram(context.Context, string) error
	RecordDuplicate(context.Context, string) error
	RecordResponse(context.Context, int) error
	RecordDedupeCacheChange(context.Context, int64)
}

// Config configures a UDP SIP listener.
type Config struct {
	Address      string
	DedupeWindow time.Duration
	MaxDatagram  int
	Handler      Handler
	Observer     Observer
	SenderName   func(string) string
	Logger       *slog.Logger // Optional; logs datagram drops at debug level.
}

// Listener serves SIP requests and keeps its retransmission cache safe for
// concurrent datagram handling.
type Listener struct {
	config Config
	mu     sync.Mutex
	seen   map[string]cachedResponse
	// order holds the keys of seen, oldest first. Every entry has the same
	// lifetime, so this is also expiry order.
	order       []string
	cachedBytes int

	diagnosticMu sync.Mutex
	lastLogged   map[datagramDiagnostic]time.Time
}

// A diagnostic key comes only from fixed listener outcomes and response codes.
type datagramDiagnostic struct {
	reason string
	status int
}

type cachedResponse struct {
	response []byte
	expires  time.Time
}

// New creates a Listener. An empty address means UDP port 5060 on all
// interfaces. A zero deduplication window uses the required 32-second default.
func New(config Config) (*Listener, error) {
	if config.Address == "" {
		config.Address = ":5060"
	}
	if config.DedupeWindow == 0 {
		config.DedupeWindow = defaultDedupeWindow
	}
	if config.DedupeWindow < 0 {
		return nil, errors.New("sip: dedupe window must not be negative")
	}
	if config.MaxDatagram == 0 {
		config.MaxDatagram = defaultMaxDatagram
	}
	if config.MaxDatagram < 1 || config.MaxDatagram > defaultMaxDatagram {
		return nil, fmt.Errorf("sip: max datagram must be between 1 and %d", defaultMaxDatagram)
	}
	return &Listener{config: config, seen: make(map[string]cachedResponse)}, nil
}

// ListenAndServe binds the configured UDP address and serves until ctx is
// cancelled or the socket fails.
func (l *Listener) ListenAndServe(ctx context.Context) error {
	conn, err := net.ListenPacket("udp", l.config.Address)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	return l.Serve(ctx, conn)
}

// Serve polls the socket with ReadPollInterval, stops reading on cancellation
// or socket failure, then waits up to DrainTimeout for in-flight datagrams. It
// does not close conn.
func (l *Listener) Serve(ctx context.Context, conn net.PacketConn) error {
	slots := make(chan struct{}, maxInFlight)
	defer func() {
		// With intake stopped, reclaiming every slot joins all handlers without
		// leaving a waiter behind if one stalls.
		timeout := time.NewTimer(DrainTimeout)
		defer timeout.Stop()
		for range cap(slots) {
			select {
			case slots <- struct{}{}:
			case <-timeout.C:
				return
			}
		}
	}()
	buffer := make([]byte, l.config.MaxDatagram+1)
	for ctx.Err() == nil {
		if err := conn.SetReadDeadline(time.Now().Add(ReadPollInterval)); err != nil {
			return err
		}
		n, remote, err := conn.ReadFrom(buffer)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				continue
			}
			return err
		}
		if n == len(buffer) { // The datagram may have been truncated; never parse it.
			l.recordDatagram(ctx, "malformed")
			l.logDiagnostic(ctx, datagramDiagnostic{reason: "oversized"})
			continue
		}
		data := append([]byte(nil), buffer[:n]...)
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return nil
		}
		go func() {
			defer func() { <-slots }()
			l.handleDatagram(ctx, conn, remote, data)
		}()
	}
	return nil
}

func (l *Listener) handleDatagram(ctx context.Context, conn net.PacketConn, remote net.Addr, data []byte) {
	request, err := parseRequest(data)
	if err != nil {
		l.recordDatagram(ctx, "malformed")
		l.logDiagnostic(ctx, datagramDiagnostic{reason: "malformed"})
		return
	}
	status := validatePublish(request)
	if status != 200 {
		l.recordDatagram(ctx, "rejected")
		if _, err := conn.WriteTo(buildErrorResponse(request, remote, status), remote); err == nil {
			l.recordResponse(ctx, status)
		}
		l.logDiagnostic(ctx, datagramDiagnostic{reason: "rejected", status: status})
		return
	}
	l.recordDatagram(ctx, "accepted")

	key := request.header("call-id") + "\x00" + request.header("cseq")
	response, duplicate, cacheDelta := l.responseFor(key, func() []byte {
		return buildResponse(request, remote, randomToken(), randomToken(), 3600)
	})
	if cacheDelta != 0 && l.config.Observer != nil {
		l.config.Observer.RecordDedupeCacheChange(ctx, cacheDelta)
	}
	if _, err := conn.WriteTo(response, remote); err == nil {
		l.recordResponse(ctx, 200)
	}
	if duplicate && l.config.Observer != nil {
		_ = l.config.Observer.RecordDuplicate(ctx, l.senderName(remote))
	}
	if !duplicate && l.config.Handler != nil {
		l.config.Handler(ctx, Publish{Body: append([]byte(nil), request.body...), CallID: request.header("call-id"), CSeq: request.header("cseq"), RemoteAddr: remote})
	}
}

func (l *Listener) logDiagnostic(ctx context.Context, diagnostic datagramDiagnostic) {
	logger := l.config.Logger
	if logger == nil || !logger.Enabled(ctx, slog.LevelDebug) {
		return
	}
	l.diagnosticMu.Lock()
	now := time.Now()
	if now.Sub(l.lastLogged[diagnostic]) < diagnosticInterval {
		l.diagnosticMu.Unlock()
		return
	}
	if l.lastLogged == nil {
		l.lastLogged = make(map[datagramDiagnostic]time.Time)
	}
	l.lastLogged[diagnostic] = now
	l.diagnosticMu.Unlock()

	reason := slog.String("reason", diagnostic.reason)
	if diagnostic.status == 0 {
		logger.LogAttrs(ctx, slog.LevelDebug, "SIP datagram discarded", reason)
	} else {
		logger.LogAttrs(ctx, slog.LevelDebug, "SIP datagram discarded", reason, slog.Int("status", diagnostic.status))
	}
}

func (l *Listener) responseFor(key string, build func() []byte) ([]byte, bool, int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	var removed int64
	for len(l.order) > 0 && !l.seen[l.order[0]].expires.After(now) {
		l.removeOldest()
		removed++
	}
	if entry, ok := l.seen[key]; ok {
		return entry.response, true, -removed
	}
	response := build()
	size := len(key) + len(response)
	for len(l.order) > 0 && (len(l.order) >= maxCachedResponses || l.cachedBytes+size > maxCachedBytes) {
		l.removeOldest()
		removed++
	}
	l.seen[key] = cachedResponse{response: response, expires: now.Add(l.config.DedupeWindow)}
	l.order = append(l.order, key)
	l.cachedBytes += size
	return response, false, 1 - removed
}

// removeOldest drops the oldest cache entry. The caller holds l.mu.
func (l *Listener) removeOldest() {
	key := l.order[0]
	l.order[0] = ""
	l.order = l.order[1:]
	l.cachedBytes -= len(key) + len(l.seen[key].response)
	delete(l.seen, key)
}

func (l *Listener) recordDatagram(ctx context.Context, outcome string) {
	if l.config.Observer != nil {
		_ = l.config.Observer.RecordDatagram(ctx, outcome)
	}
}

func (l *Listener) recordResponse(ctx context.Context, status int) {
	if l.config.Observer != nil {
		_ = l.config.Observer.RecordResponse(ctx, status)
	}
}

func (l *Listener) senderName(remote net.Addr) string {
	if l.config.SenderName == nil {
		return "unknown"
	}
	address := remote.String()
	if udp, ok := remote.(*net.UDPAddr); ok {
		address = udp.IP.String()
	} else if host, _, err := net.SplitHostPort(address); err == nil {
		address = host
	}
	name := strings.TrimSpace(l.config.SenderName(address))
	if name == "" {
		return "unknown"
	}
	return name
}

// IANA-registered single-letter compact SIP header forms (RFC 3261 and extensions).
var compactHeaderNames = [...]struct{ long, compact string }{
	{"accept-contact", "a"},
	{"referred-by", "b"},
	{"content-type", "c"},
	{"request-disposition", "d"},
	{"content-encoding", "e"},
	{"from", "f"},
	{"call-id", "i"},
	{"reject-contact", "j"},
	{"supported", "k"},
	{"content-length", "l"},
	{"contact", "m"},
	{"event", "o"},
	{"refer-to", "r"},
	{"subject", "s"},
	{"to", "t"},
	{"allow-events", "u"},
	{"via", "v"},
	{"session-expires", "x"},
	{"identity", "y"},
}

type request struct {
	method  string
	headers map[string]string
	body    []byte
}

func (r request) header(name string) string { return r.headers[strings.ToLower(name)] }

func parseRequest(data []byte) (request, error) {
	parts := strings.SplitN(string(data), "\r\n\r\n", 2)
	if len(parts) != 2 {
		parts = strings.SplitN(string(data), "\n\n", 2)
	}
	lines := strings.Split(strings.ReplaceAll(parts[0], "\r\n", "\n"), "\n")
	start := strings.Fields(lines[0])
	if len(start) != 3 || !strings.EqualFold(start[2], "SIP/2.0") {
		return request{}, errors.New("sip: malformed request line")
	}
	r := request{method: strings.ToUpper(start[0]), headers: make(map[string]string)}
	var current string
	// Continued headers are collected and joined once, after the last line.
	folded := make(map[string][]string)
	for _, line := range lines[1:] {
		if line == "" {
			continue
		}
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && current != "" {
			if folded[current] == nil {
				folded[current] = []string{r.headers[current]}
			}
			folded[current] = append(folded[current], strings.TrimSpace(line))
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) == "" {
			return request{}, errors.New("sip: malformed header")
		}
		current = strings.ToLower(strings.TrimSpace(name))
		if _, exists := r.headers[current]; !exists {
			r.headers[current] = strings.TrimSpace(value)
		}
	}
	for name, values := range folded {
		r.headers[name] = strings.Join(values, " ")
	}
	// Resolve compact spellings after unfolding. A non-empty long value wins.
	for _, names := range compactHeaderNames {
		if value, ok := r.headers[names.compact]; ok {
			if r.headers[names.long] == "" {
				r.headers[names.long] = value
			}
			delete(r.headers, names.compact)
		}
	}
	for _, name := range [...]string{"via", "from", "to", "call-id", "cseq"} {
		if r.headers[name] == "" {
			return request{}, errors.New("sip: missing mandatory header")
		}
	}
	if len(parts) == 2 {
		r.body = []byte(parts[1])
	}
	return r, nil
}

func validatePublish(r request) int {
	if r.method != "PUBLISH" {
		return 405
	}
	if !strings.EqualFold(strings.TrimSpace(strings.Split(r.header("content-type"), ";")[0]), "application/vq-rtcpxr") {
		return 415
	}
	if !strings.EqualFold(strings.TrimSpace(strings.Split(r.header("event"), ";")[0]), "vq-rtcpxr") {
		return 489
	}
	return 200
}

func buildResponse(r request, remote net.Addr, toTag, etag string, grantExpires int) []byte {
	expires := grantedExpiry(r.header("expires"), grantExpires)
	return response(r, remote, 200, "OK", toTag, etag, expires)
}

func buildErrorResponse(r request, remote net.Addr, status int) []byte {
	reason := map[int]string{405: "Method Not Allowed", 415: "Unsupported Media Type", 489: "Bad Event"}[status]
	return response(r, remote, status, reason, "", "", -1)
}

func response(r request, remote net.Addr, status int, reason, toTag, etag string, expires int) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "SIP/2.0 %d %s\r\n", status, reason)
	if via := r.header("via"); via != "" {
		fmt.Fprintf(&b, "Via: %s\r\n", decorateVia(via, remote))
	}
	if from := r.header("from"); from != "" {
		fmt.Fprintf(&b, "From: %s\r\n", from)
	}
	if to := r.header("to"); to != "" {
		if status == 200 && !strings.Contains(strings.ToLower(to), ";tag=") {
			to += ";tag=" + toTag
		}
		fmt.Fprintf(&b, "To: %s\r\n", to)
	}
	if callID := r.header("call-id"); callID != "" {
		fmt.Fprintf(&b, "Call-ID: %s\r\n", callID)
	}
	if cseq := r.header("cseq"); cseq != "" {
		fmt.Fprintf(&b, "CSeq: %s\r\n", cseq)
	}
	if status == 200 {
		fmt.Fprintf(&b, "SIP-ETag: %s\r\nExpires: %d\r\n", etag, expires)
	}
	b.WriteString("Content-Length: 0\r\n\r\n")
	return []byte(b.String())
}

func decorateVia(via string, remote net.Addr) string {
	udp, ok := remote.(*net.UDPAddr)
	if !ok {
		return via
	}
	if !containsParam(via, "received") {
		via += ";received=" + udp.IP.String()
	}
	if containsBareParam(via, "rport") {
		via = strings.Replace(via, ";rport", ";rport="+strconv.Itoa(udp.Port), 1)
	}
	return via
}

func containsParam(value, name string) bool {
	for _, param := range strings.Split(value, ";")[1:] {
		if strings.EqualFold(strings.TrimSpace(strings.SplitN(param, "=", 2)[0]), name) {
			return true
		}
	}
	return false
}
func containsBareParam(value, name string) bool {
	for _, param := range strings.Split(value, ";")[1:] {
		if strings.EqualFold(strings.TrimSpace(param), name) {
			return true
		}
	}
	return false
}
func grantedExpiry(value string, maximum int) int {
	requested, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || requested < 0 {
		return 0
	}
	if requested < maximum {
		return requested
	}
	return maximum
}
func randomToken() string {
	var bytes [12]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(bytes[:])
}
