package sip

import (
	"runtime"
	"strings"
	"testing"
)

func TestHeaderUnfoldingAllocatesLinearly(t *testing.T) {
	const folds = 20000
	data := []byte("OPTIONS sip:x SIP/2.0\r\nVia: SIP/2.0/UDP phone\r\nFrom: <sip:a>;tag=f\r\nTo: <sip:b>\r\n" +
		"Call-ID: id\r\nCSeq: 1 OPTIONS\r\nX-Fold: a\r\n" + strings.Repeat(" a\r\n", folds) +
		"Via: ignored\r\n\tlater\r\n\r\n")
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	parsed, err := parseRequest(data)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := parsed.header("x-fold"), "a"+strings.Repeat(" a", folds); got != want {
		t.Fatalf("folded header length = %d, want %d", len(got), len(want))
	}
	// A repeated header keeps the first value; its continuation lines still follow it.
	if got := parsed.header("via"); got != "SIP/2.0/UDP phone later" {
		t.Fatalf("via = %q", got)
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 16<<20 {
		t.Fatalf("parsing %d bytes allocated %d bytes", len(data), got)
	}
}
