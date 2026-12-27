package vqreport

import (
	"errors"
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Dialect is the wire grammar identified from a report body.
// Keep all dialect choices in this package so a future dialect is a local change.
type Dialect uint8

const (
	Unknown Dialect = iota
	Standard
	// Prestandard is Poly's measured draft grammar, structurally identified by
	// its paired ToID and FromID identity fields.
	Prestandard
)

func (d Dialect) String() string {
	switch d {
	case Standard:
		return "standard"
	case Prestandard:
		return "prestandard"
	default:
		return "unknown"
	}
}

var (
	// ErrUnrecognizedDialect means the body has no structurally recognisable RFC 6035 report line.
	ErrUnrecognizedDialect = errors.New("vqreport: unrecognized or unmeasured dialect")
	ErrInvalidInput        = errors.New("vqreport: input must be string or []byte")
)

// Field preserves one parsed header or NAME=value token. Key is the original
// group/key spelling (for example, Signal.RERL); Value is the unmodified value
// except for separator whitespace; Line is the one-based logical line number.
type Field struct {
	Key, Value string
	Line       int
}

// Address is a typed RTP endpoint. Each optional component is nil when omitted
// or malformed, while its original text remains available in Fields.
type Address struct {
	IP   netip.Addr
	Port *uint16
	SSRC *uint32
}

// Metrics contains supported typed observations from a local or remote metric block.
// Unrecognised observations remain in Report.Fields and Report.Unknown.
type Metrics struct {
	Start, Stop                                                    *time.Time
	PayloadType                                                    *uint8
	Codec                                                          *string
	PacketsPerSecond                                               *float64
	MOSLQ, MOSCQ, RLQ, RCQ                                         *float64
	PacketLoss, DiscardRate, RoundTripDelay, OneWayDelay, IAJ, MAJ *float64
	RERL                                                           *float64
}

// Report is a lossless parsed VQ report plus convenient typed values.
type Report struct {
	Dialect                           Dialect
	ReportType                        string
	ReportDisposition                 string
	CallID, LocalID, RemoteID, OrigID string
	LocalAddress, RemoteAddress       *Address
	LocalMetrics, RemoteMetrics       Metrics
	// RawLines retains physical input lines, including folded continuations.
	RawLines []string
	// Fields retains every parsed header and metric token, including unknowns.
	Fields []Field
	// Unknown is indexed by normalised field path. Its slices retain the
	// original spelling and every occurrence, including normalisation collisions.
	Unknown map[string][]Field
}

// EventTime returns the call-event timestamp from the report's Timestamps
// blocks, preferring STOP over START (local metrics before remote). It returns
// the zero time when neither timestamp is present or valid.
func (r Report) EventTime() time.Time {
	for _, candidate := range []*time.Time{
		r.LocalMetrics.Stop,
		r.LocalMetrics.Start,
		r.RemoteMetrics.Stop,
		r.RemoteMetrics.Start,
	} {
		if candidate != nil {
			return *candidate
		}
	}
	return time.Time{}
}

var tokenBoundary = regexp.MustCompile(`(?:^|\s)([A-Za-z][A-Za-z0-9_-]*)\s*=`)

// Parse parses a string or byte slice report body. Standard dialect detection
// is structural: the first non-empty logical line must be a VQ*Report type.
func Parse(input any) (Report, error) {
	var body string
	switch v := input.(type) {
	case string:
		body = v
	case []byte:
		body = string(v)
	default:
		return Report{}, ErrInvalidInput
	}
	logical := foldLines(body)
	if len(logical) == 0 {
		return Report{}, ErrUnrecognizedDialect
	}
	report := Report{RawLines: strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n"), Unknown: make(map[string][]Field)}
	first := -1
	for i, line := range logical {
		if strings.TrimSpace(line.text) != "" {
			first = i
			break
		}
	}
	if first < 0 {
		return Report{}, ErrUnrecognizedDialect
	}
	typ, disposition, ok := reportLine(logical[first].text)
	if !ok {
		return Report{}, ErrUnrecognizedDialect
	}
	report.Dialect, report.ReportType, report.ReportDisposition = detectDialect(logical[first+1:]), typ, disposition
	report.Fields = append(report.Fields, Field{Key: typ, Value: disposition, Line: logical[first].line})
	local := true
	for _, line := range logical[first+1:] {
		if strings.TrimSpace(line.text) == "" {
			continue
		}
		key, value, ok := splitLine(line.text)
		if !ok {
			report.addUnknown(Field{Key: strings.TrimSpace(line.text), Line: line.line})
			continue
		}
		canonical := normal(key)
		field := Field{Key: key, Value: value, Line: line.line}
		switch canonical {
		case "callid":
			report.CallID = value
			report.Fields = append(report.Fields, field)
		case "localid":
			report.LocalID = value
			report.Fields = append(report.Fields, field)
		case "remoteid":
			report.RemoteID = value
			report.Fields = append(report.Fields, field)
		case "origid":
			report.OrigID = value
			report.Fields = append(report.Fields, field)
		case "toid":
			report.RemoteID = value
			report.Fields = append(report.Fields, field)
		case "fromid":
			report.LocalID = value
			report.Fields = append(report.Fields, field)
		case "localaddr":
			report.LocalAddress = parseAddress(&report, key, value, line.line)
		case "remoteaddr":
			report.RemoteAddress = parseAddress(&report, key, value, line.line)
		case "localmetrics", "metrics":
			local = true
			report.Fields = append(report.Fields, field)
		case "remotemetrics":
			local = false
			report.Fields = append(report.Fields, field)
		case "timestamps":
			parseTimestamps(&report, key, value, line.line, local)
		case "dialogid":
			report.Fields = append(report.Fields, field)
		case "sessiondesc", "jitterbuffer", "packetloss", "burstgaploss", "delay", "signal", "qualityest":
			parseMetricLine(&report, key, value, line.line, local)
		default:
			if !recordTokens(&report, key, value, line.line, nil) {
				report.Fields = append(report.Fields, field)
				report.addUnknown(field)
			}
		}
	}
	return report, nil
}

func detectDialect(lines []logicalLine) Dialect {
	var toID, fromID bool
	for _, line := range lines {
		key, _, ok := splitLine(line.text)
		if !ok {
			continue
		}
		switch normal(key) {
		case "toid":
			toID = true
		case "fromid":
			fromID = true
		}
	}
	if toID && fromID {
		return Prestandard
	}
	return Standard
}

type logicalLine struct {
	text string
	line int
}

func foldLines(body string) []logicalLine {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	result := make([]logicalLine, 0, len(lines))
	// parts collects the current logical line so that it is joined only once.
	var parts []string
	join := func() {
		if len(parts) > 1 {
			result[len(result)-1].text = strings.Join(parts, " ")
		}
	}
	for n, line := range lines {
		if len(result) > 0 && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) {
			parts = append(parts, strings.TrimSpace(line))
		} else {
			join()
			parts = append(parts[:0], line)
			result = append(result, logicalLine{text: line, line: n + 1})
		}
	}
	join()
	return result
}
func reportLine(line string) (string, string, bool) {
	key, value, colon := strings.Cut(strings.TrimSpace(line), ":")
	if !colon {
		key, value = strings.TrimSpace(line), ""
	} else {
		key = strings.TrimSpace(key)
	}
	switch strings.ToLower(key) {
	case "vqsessionreport":
		return "VQSessionReport", strings.TrimSpace(value), true
	case "vqintervalreport":
		return "VQIntervalReport", strings.TrimSpace(value), true
	case "vqalertreport":
		return "VQAlertReport", strings.TrimSpace(value), true
	}
	return "", "", false
}
func splitLine(line string) (string, string, bool) {
	key, value, ok := strings.Cut(line, ":")
	if !ok || strings.TrimSpace(key) == "" {
		return "", "", false
	}
	return strings.TrimSpace(key), strings.TrimSpace(value), true
}
func normal(s string) string {
	return strings.ToLower(strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, s))
}
func (r *Report) addUnknown(field Field) {
	k := normal(field.Key)
	r.Unknown[k] = append(r.Unknown[k], field)
}

func parseAddress(r *Report, group, value string, line int) *Address {
	a := &Address{}
	tokens := parseTokens(value)
	for _, token := range tokens {
		field := Field{Key: group + "." + token.name, Value: token.value, Line: line}
		r.Fields = append(r.Fields, field)
		switch normal(token.name) {
		case "ip":
			if ip, err := netip.ParseAddr(token.value); err == nil {
				a.IP = ip
			} else {
				r.addUnknown(field)
			}
		case "port":
			if n, err := uintValue(token.value, 16); err == nil {
				// #nosec G115 -- ParseUint's 16-bit limit proves this conversion is in range.
				v := uint16(n)
				a.Port = &v
			} else {
				r.addUnknown(field)
			}
		case "ssrc":
			if n, err := uintValue(token.value, 32); err == nil {
				// #nosec G115 -- ParseUint's 32-bit limit proves this conversion is in range.
				v := uint32(n)
				a.SSRC = &v
			} else {
				r.addUnknown(field)
			}
		default:
			r.addUnknown(field)
		}
	}
	return a
}

type token struct{ name, value string }

func parseTokens(value string) []token {
	matches := tokenBoundary.FindAllStringSubmatchIndex(value, -1)
	result := make([]token, 0, len(matches))
	for i, match := range matches {
		end := len(value)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		name := value[match[2]:match[3]]
		eq := strings.IndexByte(value[match[0]:match[1]], '=')
		start := match[0] + eq + 1
		result = append(result, token{name, strings.TrimSpace(value[start:end])})
	}
	return result
}
func parseTimestamps(r *Report, group, value string, line int, local bool) {
	tokens := parseTokens(value)
	if len(tokens) == 0 {
		field := Field{Key: group, Value: value, Line: line}
		r.Fields = append(r.Fields, field)
		r.addUnknown(field)
		return
	}
	metrics := &r.RemoteMetrics
	if local {
		metrics = &r.LocalMetrics
	}
	for _, token := range tokens {
		field := Field{Key: group + "." + token.name, Value: token.value, Line: line}
		r.Fields = append(r.Fields, field)
		switch normal(token.name) {
		case "start":
			if t, err := parseTimestamp(token.value); err == nil {
				metrics.Start = &t
			} else {
				r.addUnknown(field)
			}
		case "stop":
			if t, err := parseTimestamp(token.value); err == nil {
				metrics.Stop = &t
			} else {
				r.addUnknown(field)
			}
		default:
			r.addUnknown(field)
		}
	}
}

func parseTimestamp(value string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, strings.ToUpper(strings.TrimSpace(value)))
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func recordTokens(r *Report, group, value string, line int, accept func(token) bool) bool {
	tokens := parseTokens(value)
	if len(tokens) == 0 {
		return false
	}
	for _, tok := range tokens {
		field := Field{Key: group + "." + tok.name, Value: tok.value, Line: line}
		r.Fields = append(r.Fields, field)
		if accept == nil || !accept(tok) {
			r.addUnknown(field)
		}
	}
	return true
}

func parseMetricLine(r *Report, group, value string, line int, local bool) {
	metrics := &r.RemoteMetrics
	if local {
		metrics = &r.LocalMetrics
	}
	if !recordTokens(r, group, value, line, func(tok token) bool {
		return setMetric(metrics, group, tok.name, tok.value)
	}) {
		field := Field{Key: group, Value: value, Line: line}
		r.Fields = append(r.Fields, field)
		r.addUnknown(field)
	}
}

func setMetric(m *Metrics, group, name, value string) bool {
	group = normal(group)
	name = normal(name)
	switch group {
	case "sessiondesc":
		return setSessionDescMetric(m, name, value)
	case "packetloss", "delay", "signal", "qualityest":
		n, ok := finiteNonNegative(value)
		if !ok {
			return false
		}
		return setNumericMetric(m, group, name, n)
	default:
		return false
	}
}

func setSessionDescMetric(m *Metrics, name, value string) bool {
	switch name {
	case "pd":
		m.Codec = &value
		return true
	case "pt":
		n, err := uintValue(value, 8)
		if err != nil {
			return false
		}
		// #nosec G115 -- ParseUint's 8-bit limit proves this conversion is in range.
		v := uint8(n)
		m.PayloadType = &v
		return true
	case "pps":
		n, ok := finiteNonNegative(value)
		if !ok {
			return false
		}
		m.PacketsPerSecond = &n
		return true
	default:
		return false
	}
}

func finiteNonNegative(value string) (float64, bool) {
	n, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
		return 0, false
	}
	return n, true
}

func setNumericMetric(m *Metrics, group, name string, n float64) bool {
	switch group {
	case "packetloss":
		switch name {
		case "nlr":
			if n > 100 {
				return false
			}
			m.PacketLoss = &n
			return true
		case "jdr":
			if n > 100 {
				return false
			}
			m.DiscardRate = &n
			return true
		}
	case "delay":
		switch name {
		case "rtd":
			m.RoundTripDelay = &n
			return true
		case "sowd":
			m.OneWayDelay = &n
			return true
		case "iaj":
			m.IAJ = &n
			return true
		case "maj":
			m.MAJ = &n
			return true
		}
	case "signal":
		if name == "rerl" {
			if n != 127 {
				if n > 126 {
					return false
				}
				m.RERL = &n
			}
			return true
		}
	case "qualityest":
		switch name {
		case "moslq":
			if n > 5 {
				return n == 12.7 || n == 127
			}
			m.MOSLQ = &n
			return true
		case "moscq":
			if n > 5 {
				return n == 12.7 || n == 127
			}
			m.MOSCQ = &n
			return true
		case "rlq":
			if n > 120 {
				return n == 127
			}
			m.RLQ = &n
			return true
		case "rcq":
			if n > 120 {
				return n == 127
			}
			m.RCQ = &n
			return true
		}
	}
	return false
}
func uintValue(value string, bits int) (uint64, error) {
	n, err := strconv.ParseUint(value, 10, bits)
	if err != nil {
		return 0, fmt.Errorf("%w: %q", err, value)
	}
	return n, nil
}
