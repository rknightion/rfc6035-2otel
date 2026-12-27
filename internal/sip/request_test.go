package sip

import (
	"context"
	"net"
	"strings"
	"testing"
)

type capturingConn struct {
	net.PacketConn
	written []string
}

func (c *capturingConn) WriteTo(data []byte, _ net.Addr) (int, error) {
	c.written = append(c.written, string(data))
	return len(data), nil
}

func TestListenerRepliesOnlyToSIPRequests(t *testing.T) {
	const headers = "Via: SIP/2.0/UDP phone\r\nFrom: <sip:a>;tag=f\r\nTo: <sip:b>\r\nCall-ID: id\r\nCSeq: 1 OPTIONS\r\n\r\n"
	const compact = "v: SIP/2.0/UDP phone\r\nf: <sip:a>;tag=f\r\nt: <sip:b>\r\ni: id\r\nCSeq: 1 OPTIONS\r\n\r\n"
	for _, test := range []struct {
		name, datagram, reply string
	}{
		{"three words", "a b c", ""},
		{"other protocol", "OPTIONS / HTTP/1.1\r\n" + headers, ""},
		{"status line", "SIP/2.0 200 OK\r\n" + headers, ""},
		{"extra token", "OPTIONS sip:x y SIP/2.0\r\n" + headers, ""},
		{"no headers", "OPTIONS sip:x SIP/2.0\r\n\r\n", ""},
		{"missing CSeq", "OPTIONS sip:x SIP/2.0\r\n" + strings.Replace(headers, "CSeq: 1 OPTIONS\r\n", "", 1), ""},
		{"SIP request", "OPTIONS sip:x SIP/2.0\r\n" + headers, "SIP/2.0 405 "},
		{"compact header names", "OPTIONS sip:x SIP/2.0\r\n" + compact, "SIP/2.0 405 "},
	} {
		t.Run(test.name, func(t *testing.T) {
			listener, err := New(Config{})
			if err != nil {
				t.Fatal(err)
			}
			conn := &capturingConn{}
			listener.handleDatagram(context.Background(), conn, &net.UDPAddr{IP: net.ParseIP("192.0.2.1"), Port: 5060}, []byte(test.datagram))
			switch {
			case test.reply == "" && len(conn.written) != 0:
				t.Fatalf("replied %q", conn.written[0])
			case test.reply != "" && (len(conn.written) != 1 || !strings.HasPrefix(conn.written[0], test.reply)):
				t.Fatalf("replies = %q, want one starting %q", conn.written, test.reply)
			}
		})
	}
}

func TestParseRequestNormalizesCompactSIPHeaders(t *testing.T) {
	compactForms := []struct {
		compact string
		long    string
		value   string
	}{
		{"a", "accept-contact", "*;audio"},
		{"b", "referred-by", "<sip:referrer@example.test>"},
		{"c", "content-type", "application/vq-rtcpxr"},
		{"d", "request-disposition", "no-fork"},
		{"e", "content-encoding", "identity"},
		{"f", "from", "<sip:a@example.test>;tag=from"},
		{"i", "call-id", "call-compact-1"},
		{"j", "reject-contact", "*;video"},
		{"k", "supported", "timer"},
		{"l", "content-length", "4"},
		{"m", "contact", "<sip:phone@example.test>"},
		{"o", "event", "vq-rtcpxr"},
		{"r", "refer-to", "<sip:target@example.test>"},
		{"s", "subject", "voice quality"},
		{"t", "to", "<sip:b@example.test>;tag=to"},
		{"u", "allow-events", "vq-rtcpxr"},
		{"v", "via", "SIP/2.0/UDP PHONE-A"},
		{"x", "session-expires", "1800"},
		{"y", "identity", "eyJhbGciOiJFUzI1NiJ9.payload.sig"},
	}

	for _, upper := range []bool{false, true} {
		name := "lowercase"
		if upper {
			name = "uppercase"
		}
		t.Run(name, func(t *testing.T) {
			var b strings.Builder
			b.WriteString("PUBLISH sip:collector@example.test SIP/2.0\r\n")
			b.WriteString("CSeq: 1 PUBLISH\r\n")
			for _, h := range compactForms {
				k := h.compact
				if upper {
					k = strings.ToUpper(k)
				}
				b.WriteString(k + ": " + h.value + "\r\n")
			}
			b.WriteString("\r\nbody")

			parsed, err := parseRequest([]byte(b.String()))
			if err != nil {
				t.Fatalf("parseRequest() error = %v", err)
			}
			for _, h := range compactForms {
				if got := parsed.header(h.long); got != h.value {
					t.Errorf("header(%q) = %q, want %q (from compact %q)", h.long, got, h.value, h.compact)
				}
				if _, stillCompact := parsed.headers[h.compact]; stillCompact {
					t.Errorf("compact key %q remained in headers map", h.compact)
				}
			}
			if status := validatePublish(parsed); status != 200 {
				t.Errorf("validatePublish() = %d, want 200", status)
			}
		})
	}

	t.Run("long wins over compact and empty long falls back", func(t *testing.T) {
		raw := "PUBLISH sip:collector@example.test SIP/2.0\r\n" +
			"v: SIP/2.0/UDP PHONE-A\r\n" +
			"f: <sip:a@example.test>;tag=f\r\n" +
			"t: <sip:b@example.test>\r\n" +
			"i: call-precedence\r\n" +
			"CSeq: 1 PUBLISH\r\n" +
			"c: text/plain\r\n" +
			"Content-Type: application/vq-rtcpxr\r\n" +
			"Event:\r\n" +
			"o: vq-rtcpxr\r\n" +
			"m: <sip:compact@example.test>\r\n" +
			"Contact: <sip:long@example.test>\r\n" +
			"Subject:\r\n" +
			"s: fallback subject\r\n\r\nbody"
		parsed, err := parseRequest([]byte(raw))
		if err != nil {
			t.Fatalf("parseRequest() error = %v", err)
		}
		if got := parsed.header("content-type"); got != "application/vq-rtcpxr" {
			t.Errorf("content-type = %q, want application/vq-rtcpxr", got)
		}
		if got := parsed.header("event"); got != "vq-rtcpxr" {
			t.Errorf("event = %q, want vq-rtcpxr", got)
		}
		if got := parsed.header("contact"); got != "<sip:long@example.test>" {
			t.Errorf("contact = %q, want <sip:long@example.test>", got)
		}
		if got := parsed.header("subject"); got != "fallback subject" {
			t.Errorf("subject = %q, want fallback subject", got)
		}
		if status := validatePublish(parsed); status != 200 {
			t.Errorf("validatePublish() = %d, want 200", status)
		}
	})
}
