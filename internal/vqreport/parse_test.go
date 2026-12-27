package vqreport

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseRFCSessionReportTraps(t *testing.T) {
	got, err := Parse("VQSessionReport\nCallID: call-1\nLocalAddr: IP= 192.0.2.1 PORT=5004 SSRC=7\nMetrics:\nSessionDesc: PT=8 PD=G.711 A-Law PPS=50\nQualityEst: MOSLQ=4.1\nX-Vendor: SCS=99 extRFactor=101\n")
	if err != nil {
		t.Fatal(err)
	}
	if got.Dialect != Standard || got.ReportType != "VQSessionReport" {
		t.Fatalf("identity = %#v", got)
	}
	if got.CallID != "call-1" || got.LocalAddress == nil || got.LocalAddress.IP.String() != "192.0.2.1" {
		t.Fatalf("identity/address = %#v", got)
	}
	if got.LocalAddress.Port == nil || *got.LocalAddress.Port != 5004 {
		t.Fatalf("port = %#v", got.LocalAddress.Port)
	}
	if got.LocalMetrics.Codec == nil || *got.LocalMetrics.Codec != "G.711 A-Law" {
		t.Fatalf("codec = %#v", got.LocalMetrics.Codec)
	}
	if got.LocalMetrics.MOSLQ == nil || *got.LocalMetrics.MOSLQ != 4.1 {
		t.Fatalf("MOSLQ = %#v", got.LocalMetrics.MOSLQ)
	}
	if got.LocalMetrics.RLQ != nil {
		t.Fatal("absent metric became present")
	}
	if len(got.Unknown["xvendorscs"]) != 1 || len(got.Unknown["xvendorextrfactor"]) != 1 {
		t.Fatalf("unknown = %#v", got.Unknown)
	}
}

func TestParseFoldedLines(t *testing.T) {
	got, err := Parse([]byte("VQSessionReport: CallTerm\r\nCallID: call-2\r\nLocalMetrics:\r\nQualityEst: MOSLQ=\r\n 4.2 RLQ=93\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got.LocalMetrics.MOSLQ == nil || *got.LocalMetrics.MOSLQ != 4.2 || got.LocalMetrics.RLQ == nil || *got.LocalMetrics.RLQ != 93 {
		t.Fatalf("folded metrics = %#v", got.LocalMetrics)
	}
}

func TestParseSentinelRetainedInRaw(t *testing.T) {
	got, err := Parse("VQSessionReport\nSignal:RERL=127\n")
	if err != nil {
		t.Fatal(err)
	}
	if got.LocalMetrics.RERL != nil {
		t.Fatalf("RERL = %#v, want nil", got.LocalMetrics.RERL)
	}
	if !hasField(got.Fields, "Signal.RERL", "127") {
		t.Fatalf("raw fields lost RERL sentinel: %#v", got.Fields)
	}
}

// Stable report identity is parser-owned; SIP retransmission caching belongs
// to the listener package, not here.
func TestParseExtractsCallIdentity(t *testing.T) {
	got, err := Parse("VQSessionReport\nCallID: stable-call-id\n")
	if err != nil {
		t.Fatal(err)
	}
	if got.CallID != "stable-call-id" {
		t.Fatalf("CallID = %q", got.CallID)
	}
}

func TestParseRealStandardCapture(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "real", "standard-2026-08-12.txt"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(body[bodyStart(body):])
	if err != nil {
		t.Fatal(err)
	}
	if got.Dialect != Standard || got.ReportType != "VQSessionReport" || got.CallID != "151a6cd90d16552a7ef51db8b1139733" {
		t.Fatalf("report = %#v", got)
	}
	if got.LocalAddress == nil || got.LocalAddress.IP.String() != "10.0.0.139" {
		t.Fatalf("local = %#v", got.LocalAddress)
	}
	if got.LocalMetrics.Codec == nil || *got.LocalMetrics.Codec != "G.711 A-Law" {
		t.Fatalf("codec = %#v", got.LocalMetrics.Codec)
	}
	if got.LocalMetrics.RERL != nil || !hasField(got.Fields, "Signal.RERL", "127") {
		t.Fatalf("sentinel/raw = %#v", got)
	}
	wantStart := time.Date(2026, 8, 12, 17, 20, 49, 0, time.UTC)
	wantStop := time.Date(2026, 8, 12, 17, 21, 28, 0, time.UTC)
	if got.LocalMetrics.Start == nil || !got.LocalMetrics.Start.Equal(wantStart) ||
		got.LocalMetrics.Stop == nil || !got.LocalMetrics.Stop.Equal(wantStop) ||
		!got.EventTime().Equal(wantStop) {
		t.Fatalf("timestamps = start=%v stop=%v event=%v", got.LocalMetrics.Start, got.LocalMetrics.Stop, got.EventTime())
	}
}

func TestParseRealPrestandardCapture(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "real", "prestandard-2026-08-12.txt"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(body[bodyStart(body):])
	if err != nil {
		t.Fatal(err)
	}
	if got.Dialect != Prestandard || got.ReportType != "VQSessionReport" || got.CallID != "5f803203028012880216cf4a71908b97" {
		t.Fatalf("report = %#v", got)
	}
	if got.LocalID != `"AAISP Mobile" <sip:+441234567890@voiceless.aa.net.uk>` {
		t.Fatalf("LocalID = %q", got.LocalID)
	}
	if got.RemoteID != `<sip:1571@voiceless.aa.net.uk>` {
		t.Fatalf("RemoteID = %q", got.RemoteID)
	}
	if got.LocalAddress == nil || got.LocalAddress.IP.String() != "10.0.50.175" {
		t.Fatalf("local = %#v", got.LocalAddress)
	}
	if got.LocalMetrics.Codec == nil || *got.LocalMetrics.Codec != "G.711 A-Law" {
		t.Fatalf("codec = %#v", got.LocalMetrics.Codec)
	}
	if got.LocalMetrics.MOSCQ == nil || *got.LocalMetrics.MOSCQ != 3.9 {
		t.Fatalf("MOSCQ = %#v", got.LocalMetrics.MOSCQ)
	}
	wantStart := time.Date(2026, 8, 12, 18, 27, 54, 0, time.UTC)
	wantStop := time.Date(2026, 8, 12, 18, 28, 11, 0, time.UTC)
	if got.LocalMetrics.Start == nil || !got.LocalMetrics.Start.Equal(wantStart) ||
		got.LocalMetrics.Stop == nil || !got.LocalMetrics.Stop.Equal(wantStop) ||
		!got.EventTime().Equal(wantStop) {
		t.Fatalf("timestamps = start=%v stop=%v event=%v", got.LocalMetrics.Start, got.LocalMetrics.Stop, got.EventTime())
	}
}

func TestParseUnrecognizedDialect(t *testing.T) {
	_, err := Parse("DraftVQReport: something\nCallID: call-3\n")
	if !errors.Is(err, ErrUnrecognizedDialect) {
		t.Fatalf("error = %v", err)
	}
}

func TestPrestandardEnumString(t *testing.T) {
	if Prestandard.String() != "prestandard" {
		t.Fatal("prestandard enum changed")
	}
}

func TestParseUnavailableAndOutOfRangeMetrics(t *testing.T) {
	body := "VQSessionReport\nCallID: call-unavail\nLocalMetrics:\n" +
		"SessionDesc: PPS=-5\n" +
		"PacketLoss: NLR=101 JDR=-0.5\n" +
		"Delay: RTD=NaN SOWD=Inf IAJ=-Inf MAJ=-1\n" +
		"Signal: RERL=127\n" +
		"QualityEst: RLQ=127 RCQ=127 MOSLQ=12.7 MOSCQ=12.7\n"
	got, err := Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	m := got.LocalMetrics
	if m.PacketsPerSecond != nil || m.PacketLoss != nil || m.DiscardRate != nil ||
		m.RoundTripDelay != nil || m.OneWayDelay != nil || m.IAJ != nil || m.MAJ != nil ||
		m.RERL != nil || m.RLQ != nil || m.RCQ != nil || m.MOSLQ != nil || m.MOSCQ != nil {
		t.Fatalf("unavailable/invalid metrics entered typed fields: %#v", m)
	}
	for _, want := range []struct{ key, val string }{
		{"SessionDesc.PPS", "-5"},
		{"PacketLoss.NLR", "101"},
		{"PacketLoss.JDR", "-0.5"},
		{"Delay.RTD", "NaN"},
		{"Delay.SOWD", "Inf"},
		{"Delay.IAJ", "-Inf"},
		{"Delay.MAJ", "-1"},
		{"Signal.RERL", "127"},
		{"QualityEst.RLQ", "127"},
		{"QualityEst.RCQ", "127"},
		{"QualityEst.MOSLQ", "12.7"},
		{"QualityEst.MOSCQ", "12.7"},
	} {
		if !hasField(got.Fields, want.key, want.val) {
			t.Errorf("raw fields lost %s=%s: %#v", want.key, want.val, got.Fields)
		}
	}

	boundsBody := "VQSessionReport\nCallID: call-bounds\nLocalMetrics:\n" +
		"PacketLoss: NLR=0 JDR=100\n" +
		"Delay: RTD=0 IAJ=0\n" +
		"QualityEst: RLQ=0 RCQ=120 MOSLQ=1.0 MOSCQ=5.0\n"
	bounds, err := Parse(boundsBody)
	if err != nil {
		t.Fatal(err)
	}
	bm := bounds.LocalMetrics
	if bm.PacketLoss == nil || *bm.PacketLoss != 0 ||
		bm.DiscardRate == nil || *bm.DiscardRate != 100 ||
		bm.RoundTripDelay == nil || *bm.RoundTripDelay != 0 ||
		bm.IAJ == nil || *bm.IAJ != 0 ||
		bm.RLQ == nil || *bm.RLQ != 0 ||
		bm.RCQ == nil || *bm.RCQ != 120 ||
		bm.MOSLQ == nil || *bm.MOSLQ != 1.0 ||
		bm.MOSCQ == nil || *bm.MOSCQ != 5.0 {
		t.Fatalf("valid boundary metrics dropped: %#v", bm)
	}
}

func TestParseLegalReportLineAndDialogIDVariants(t *testing.T) {
	for _, tc := range []struct {
		name     string
		first    string
		wantType string
		wantDisp string
	}{
		{name: "lowercase session with space before colon", first: "vqsessionreport : CallTerm", wantType: "VQSessionReport", wantDisp: "CallTerm"},
		{name: "mixed case interval with tab before colon", first: "VqIntervalReport\t: CallTerm", wantType: "VQIntervalReport", wantDisp: "CallTerm"},
		{name: "lowercase bare alert", first: "vqalertreport : Type=MOSLQ Severity=Warning Dir=local", wantType: "VQAlertReport", wantDisp: "Type=MOSLQ Severity=Warning Dir=local"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.first + "\nCallID: call-var\n")
			if err != nil {
				t.Fatalf("Parse(%q) err = %v", tc.first, err)
			}
			if got.ReportType != tc.wantType || got.ReportDisposition != tc.wantDisp {
				t.Fatalf("got (%q, %q), want (%q, %q)", got.ReportType, got.ReportDisposition, tc.wantType, tc.wantDisp)
			}
		})
	}

	spaced := "VQSessionReport: CallTerm\r\nCallID: call-did\r\nDialogID: call-did@example.test; to-tag=t1; from-tag=f1\r\n"
	got, err := Parse(spaced)
	if err != nil {
		t.Fatal(err)
	}
	if !hasField(got.Fields, "DialogID", "call-did@example.test; to-tag=t1; from-tag=f1") {
		t.Fatalf("spaced DialogID lost call identifier or parameters: %#v", got.Fields)
	}

	folded := "VQSessionReport: CallTerm\r\nCallID: call-did2\r\nDialogID: call-did2@example.test;to-tag=t1;\r\n  from-tag=f1\r\n"
	gotFolded, err := Parse(folded)
	if err != nil {
		t.Fatal(err)
	}
	if !hasField(gotFolded.Fields, "DialogID", "call-did2@example.test;to-tag=t1; from-tag=f1") {
		t.Fatalf("folded DialogID lost call identifier or parameters: %#v", gotFolded.Fields)
	}
}

func TestParseTimestamps(t *testing.T) {
	body := "VQSessionReport: CallTerm\nCallID: call-ts\nLocalMetrics:\n" +
		"TimeStamps: START=2026-08-12T17:20:49Z STOP=invalid\n" +
		"RemoteMetrics:\n" +
		"Timestamps: START=2026-08-12T17:20:50Z STOP=2026-08-12T17:21:30Z\n"
	got, err := Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	wantLocalStart := time.Date(2026, 8, 12, 17, 20, 49, 0, time.UTC)
	wantRemoteStop := time.Date(2026, 8, 12, 17, 21, 30, 0, time.UTC)
	if got.LocalMetrics.Start == nil || !got.LocalMetrics.Start.Equal(wantLocalStart) {
		t.Fatalf("LocalMetrics.Start = %v, want %v", got.LocalMetrics.Start, wantLocalStart)
	}
	if got.LocalMetrics.Stop != nil {
		t.Fatalf("LocalMetrics.Stop = %v, want nil", got.LocalMetrics.Stop)
	}
	if got.RemoteMetrics.Stop == nil || !got.RemoteMetrics.Stop.Equal(wantRemoteStop) {
		t.Fatalf("RemoteMetrics.Stop = %v, want %v", got.RemoteMetrics.Stop, wantRemoteStop)
	}
	if !got.EventTime().Equal(wantLocalStart) {
		t.Fatalf("EventTime() = %v, want %v", got.EventTime(), wantLocalStart)
	}
	if !hasField(got.Fields, "TimeStamps.STOP", "invalid") {
		t.Fatalf("raw fields lost invalid STOP: %#v", got.Fields)
	}
}

func TestParseVendorAndOutOfGroupTokensDoNotOverwriteMetrics(t *testing.T) {
	t.Run("extension field after QualityEst preserves MOSLQ and retains unknown", func(t *testing.T) {
		body := "VQSessionReport: CallTerm\nCallID: call-ext-1\nLocalMetrics:\n" +
			"QualityEst: MOSLQ=3.1\n" +
			"X-Vendor: MOSLQ=4.2 RLQ=99\n"
		got, err := Parse(body)
		if err != nil {
			t.Fatal(err)
		}
		if got.LocalMetrics.MOSLQ == nil || *got.LocalMetrics.MOSLQ != 3.1 {
			t.Fatalf("LocalMetrics.MOSLQ = %v, want 3.1", got.LocalMetrics.MOSLQ)
		}
		if got.LocalMetrics.RLQ != nil {
			t.Fatalf("LocalMetrics.RLQ = %v, want nil", got.LocalMetrics.RLQ)
		}
		if !hasField(got.Fields, "X-Vendor.MOSLQ", "4.2") {
			t.Fatalf("Fields lost X-Vendor.MOSLQ: %#v", got.Fields)
		}
		if len(got.Unknown["xvendormoslq"]) != 1 || len(got.Unknown["xvendorrlq"]) != 1 {
			t.Fatalf("Unknown missing extension tokens: %#v", got.Unknown)
		}
	})

	t.Run("extension field alone creates no typed metrics", func(t *testing.T) {
		body := "VQSessionReport: CallTerm\nCallID: call-ext-2\nLocalMetrics:\n" +
			"X-Vendor: MOSLQ=4.2 MOSCQ=4.0 RLQ=95 RCQ=92 NLR=1.5 JDR=0.5 RTD=25 SOWD=12 IAJ=3 MAJ=4 RERL=14 PT=8 PD=PCMA PPS=50\n"
		got, err := Parse(body)
		if err != nil {
			t.Fatal(err)
		}
		if got.LocalMetrics != (Metrics{}) || got.RemoteMetrics != (Metrics{}) {
			t.Fatalf("extension line populated typed metrics: local=%#v remote=%#v", got.LocalMetrics, got.RemoteMetrics)
		}
		if len(got.Unknown["xvendormoslq"]) != 1 {
			t.Fatalf("Unknown missing X-Vendor.MOSLQ: %#v", got.Unknown)
		}
	})

	t.Run("non-metric RFC 6035 headers and wrong metric groups do not populate Metrics", func(t *testing.T) {
		body := "VQSessionReport: CallTerm\nCallID: call-scope\n" +
			"OrigID: sip:caller@example.test\n" +
			"LocalAddr: IP=192.0.2.1 PORT=5004 SSRC=7 MOSLQ=4.2\n" +
			"RemoteAddr: IP=192.0.2.2 PORT=5006 SSRC=8 RLQ=90\n" +
			"LocalGroup: MOSLQ=4.2\n" +
			"LocalMAC: MOSLQ=4.2\n" +
			"CallTerm: MOSLQ=4.2\n" +
			"LocalMetrics:\n" +
			"Timestamps: START=2026-08-12T17:20:49Z MOSLQ=4.2\n" +
			"SessionDesc: PT=8 MOSLQ=4.2\n" +
			"JitterBuffer: JBA=3 MOSLQ=4.2\n" +
			"PacketLoss: NLR=1.5 MOSLQ=4.2\n" +
			"BurstGapLoss: BLD=0.0 MOSLQ=4.2\n" +
			"Delay: RTD=20 MOSLQ=4.2\n" +
			"Signal: RERL=12 MOSLQ=4.2\n" +
			"QualityEst: MOSLQ=3.1 PT=99 PD=Fake PPS=999 NLR=50 JDR=40 RTD=999 SOWD=888 IAJ=777 MAJ=666 RERL=50\n" +
			"RemoteMetrics:\n" +
			"X-Vendor: MOSLQ=4.8\n" +
			"DialogID: call-scope@example.test; MOSLQ=4.2\n"
		got, err := Parse(body)
		if err != nil {
			t.Fatal(err)
		}
		m := got.LocalMetrics
		if m.MOSLQ == nil || *m.MOSLQ != 3.1 {
			t.Fatalf("LocalMetrics.MOSLQ = %v, want 3.1", m.MOSLQ)
		}
		if m.RLQ != nil {
			t.Fatalf("LocalMetrics.RLQ = %v, want nil", m.RLQ)
		}
		if m.PayloadType == nil || *m.PayloadType != 8 {
			t.Fatalf("LocalMetrics.PayloadType = %v, want 8", m.PayloadType)
		}
		if m.Codec != nil || m.PacketsPerSecond != nil {
			t.Fatalf("QualityEst populated SessionDesc fields: codec=%v pps=%v", m.Codec, m.PacketsPerSecond)
		}
		if m.PacketLoss == nil || *m.PacketLoss != 1.5 || m.DiscardRate != nil {
			t.Fatalf("PacketLoss/DiscardRate = (%v, %v), want (1.5, nil)", m.PacketLoss, m.DiscardRate)
		}
		if m.RoundTripDelay == nil || *m.RoundTripDelay != 20 || m.OneWayDelay != nil || m.IAJ != nil || m.MAJ != nil {
			t.Fatalf("Delay fields = rtd:%v sowd:%v iaj:%v maj:%v", m.RoundTripDelay, m.OneWayDelay, m.IAJ, m.MAJ)
		}
		if m.RERL == nil || *m.RERL != 12 {
			t.Fatalf("LocalMetrics.RERL = %v, want 12", m.RERL)
		}
		if got.RemoteMetrics != (Metrics{}) {
			t.Fatalf("RemoteMetrics = %#v, want zero", got.RemoteMetrics)
		}
		for _, unknownKey := range []string{
			"sessiondescmoslq", "jitterbuffermoslq", "packetlossmoslq",
			"burstgaplossmoslq", "delaymoslq", "signalmoslq",
			"qualityestpt", "qualityestpd", "qualityestnlr", "qualityestrtd", "qualityestrerl",
			"xvendormoslq",
		} {
			if len(got.Unknown[unknownKey]) != 1 {
				t.Errorf("Unknown[%q] len = %d, want 1", unknownKey, len(got.Unknown[unknownKey]))
			}
		}
	})
}

func hasField(fields []Field, key, value string) bool {
	for _, field := range fields {
		if field.Key == key && field.Value == value {
			return true
		}
	}
	return false
}

func bodyStart(b []byte) int {
	for i := 0; i+1 < len(b); i++ {
		if b[i] == '\n' && b[i+1] == '\n' {
			return i + 2
		}
	}
	return 0
}
