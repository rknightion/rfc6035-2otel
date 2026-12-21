package main

import (
	"net"
	"testing"

	"github.com/rknightion/rfc6035-2otel/internal/sip"
	"github.com/rknightion/rfc6035-2otel/internal/vqreport"
)

func TestRepeatedFieldNumberingScalesLinearly(t *testing.T) {
	const repeats = 3000
	fields := []vqreport.Field{{Key: "X[3]", Value: "literal"}}
	for range repeats {
		fields = append(fields, vqreport.Field{Key: "X", Value: "v"})
	}
	publish := sip.Publish{RemoteAddr: &net.UDPAddr{IP: net.ParseIP("192.0.2.8"), Port: 5060}}
	var got map[string]string
	allocations := testing.AllocsPerRun(1, func() {
		got = exportReport(vqreport.Report{Fields: fields}, publish).Fields
	})
	// Numbering starts at 2 and steps over a name the report already used.
	if got["X[3]"] != "literal" || got["X[2]"] != "v" || got["X[4]"] != "v" || got["X[3001]"] != "v" || len(got) != repeats+3 {
		t.Fatalf("numbered fields = %d, X[3] = %q", len(got), got["X[3]"])
	}
	if allocations > 10*repeats {
		t.Fatalf("%d repeated fields took %.0f allocations", repeats, allocations)
	}
}
