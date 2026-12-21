package vqreport

import (
	"runtime"
	"strings"
	"testing"
)

func TestLineUnfoldingAllocatesLinearly(t *testing.T) {
	const folds = 20000
	body := "VQSessionReport: CallTerm\r\nCallID: a\r\n" + strings.Repeat(" a\r\n", folds) + "OrigID: b"
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	report, err := Parse(body)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	if want := "a" + strings.Repeat(" a", folds); report.CallID != want || report.OrigID != "b" {
		t.Fatalf("call id length = %d, want %d; orig id = %q", len(report.CallID), len(want), report.OrigID)
	}
	if last := report.Fields[len(report.Fields)-1]; last.Line != folds+3 {
		t.Fatalf("line after continuation = %d, want %d", last.Line, folds+3)
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 32<<20 {
		t.Fatalf("parsing %d bytes allocated %d bytes", len(body), got)
	}
}
