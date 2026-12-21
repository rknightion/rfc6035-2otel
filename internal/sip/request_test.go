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
