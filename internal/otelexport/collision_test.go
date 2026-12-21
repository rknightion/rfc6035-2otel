package otelexport

import (
	"runtime"
	"testing"
)

func TestCollidingFieldNamesStayShort(t *testing.T) {
	const punctuation = "!#$%&*+-./=?^_|~"
	fields := make(map[string]string, 2000)
	for _, a := range punctuation {
		for _, b := range punctuation {
			for _, c := range punctuation {
				if len(fields) < 2000 {
					fields[string([]rune{a, b, c})] = "1"
				}
			}
		}
	}
	exporter := &Exporter{senderName: func(string) string { return "unknown" }}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	attrs := exporter.logAttributes(Report{Fields: fields})
	runtime.ReadMemStats(&after)
	seen := make(map[string]bool, len(attrs))
	for _, attr := range attrs {
		if len(attr.Key) > 64 || seen[string(attr.Key)] {
			t.Fatalf("attribute name of length %d is too long or repeated", len(attr.Key))
		}
		seen[string(attr.Key)] = true
	}
	for _, want := range []string{"rfc6035.field.unnamed", "rfc6035.field.unnamed_x", "rfc6035.field.unnamed_xx", "rfc6035.field.unnamed_x2000"} {
		if !seen[want] {
			t.Errorf("missing attribute %s", want)
		}
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 8<<20 {
		t.Fatalf("%d fields allocated %d bytes", len(fields), got)
	}
}
