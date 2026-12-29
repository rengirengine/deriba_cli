package probe

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

// fakeDNSServer is a DNS server over UDP. The function behave of startFakeDNSServer returns the datagrams for
// each query and the delay before they are sent.
type fakeDNSServer struct {
	conn    net.PacketConn
	queries chan []byte
}

func startFakeDNSServer(t *testing.T, behave func(query []byte, n int) (replies [][]byte, delay time.Duration)) *fakeDNSServer {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeDNSServer{conn: conn, queries: make(chan []byte, 100)}
	go func() {
		buf := make([]byte, 1500)
		for n := 0; ; n++ {
			size, from, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			query := append([]byte(nil), buf[:size]...)
			s.queries <- query
			replies, delay := behave(query, n)
			go func() {
				time.Sleep(delay)
				for _, r := range replies {
					conn.WriteTo(r, from)
				}
			}()
		}
	}()
	t.Cleanup(func() { conn.Close() })
	return s
}

func (s *fakeDNSServer) port() string { return fmt.Sprint(s.conn.LocalAddr().(*net.UDPAddr).Port) }

func answer(query []byte, id uint16, rcode byte) []byte {
	r := append([]byte(nil), query...)
	binary.BigEndian.PutUint16(r[0:], id)
	r[2] |= 0x80 // QR
	r[3] = (r[3] &^ 0x0f) | rcode
	return r
}

func TestDNSQueryEncoding(t *testing.T) {
	q, err := encodeDNSQuery(0x1234, "www.example.org.", dnsTypeA)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0x12, 0x34, 0x01, 0x00, 0, 1, 0, 0, 0, 0, 0, 0,
		3, 'w', 'w', 'w', 7, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 3, 'o', 'r', 'g', 0, 0, 1, 0, 1}
	if string(q) != string(want) {
		t.Fatalf("query % x\nwant  % x", q, want)
	}
	if root, _ := encodeDNSQuery(1, ".", dnsTypeNS); len(root) != 12+1+4 {
		t.Fatalf("root query length %d", len(root))
	}
	for _, bad := range []string{"a..b", strings.Repeat("x", 64) + ".com", strings.Repeat("abcdefghi.", 26) + "com", ""} {
		if _, err := encodeDNSQuery(1, bad, dnsTypeA); err == nil {
			t.Fatalf("invalid name %q accepted", bad)
		}
	}
}

func TestDNSAnswersMismatchedIDsAndRcodes(t *testing.T) {
	server := startFakeDNSServer(t, func(q []byte, n int) ([][]byte, time.Duration) {
		id := binary.BigEndian.Uint16(q)
		switch {
		case strings.Contains(string(q), "nxdomain"):
			return [][]byte{answer(q, id, 3)}, 0
		case strings.Contains(string(q), "spoof"):
			// The probe must ignore the first response, which has the wrong ID.
			return [][]byte{answer(q, id+1, 0), answer(q, id, 0)}, 30 * time.Millisecond
		case strings.Contains(string(q), "silent"):
			return nil, 0
		}
		return [][]byte{answer(q, id, 0)}, 0
	})
	measurement := run(t, MeasurementRequest{
		ProbeType:     "DNS",
		PingCount:     3,
		ProbeSettings: Settings{"port": server.port(), "timeout": "0.4"},
		Targets: []Target{
			{Identifier: "Ok", Host: "127.0.0.1", Settings: Settings{"lookup": "ok.example"}},
			{Identifier: "Spoof", Host: "127.0.0.1", Settings: Settings{"lookup": "spoof.example"}},
			{Identifier: "NX", Host: "127.0.0.1", Settings: Settings{"lookup": "nxdomain.example"}},
			{Identifier: "NXStrict", Host: "127.0.0.1", Settings: Settings{"lookup": "nxdomain.example", "require_noerror": "yes"}},
			{Identifier: "Silent", Host: "127.0.0.1", Settings: Settings{"lookup": "silent.example"}},
		},
	})
	requireAllAnswered(t, measurement.Targets[0], 300*time.Millisecond)
	requireAllAnswered(t, measurement.Targets[1], 300*time.Millisecond)
	for _, ping := range measurement.Targets[1].Pings {
		if ping.RoundTripTime < 25*time.Millisecond {
			t.Fatalf("a reply with the wrong ID was accepted after %v, before the right one after 30 ms", ping.RoundTripTime)
		}
	}
	requireAllAnswered(t, measurement.Targets[2], 300*time.Millisecond)
	requireNoneAnswered(t, measurement.Targets[3])
	requireMessage(t, measurement.Targets[3], "NXDOMAIN")
	requireNoneAnswered(t, measurement.Targets[4])
}

func TestDNSOverTCP(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var length [2]byte
				if _, err := c.Read(length[:]); err != nil {
					return
				}
				q := make([]byte, binary.BigEndian.Uint16(length[:]))
				if _, err := c.Read(q); err != nil {
					return
				}
				r := answer(q, binary.BigEndian.Uint16(q), 0)
				c.Write(append([]byte{byte(len(r) >> 8), byte(len(r))}, r...))
			}(c)
		}
	}()
	port := portOf(listener.Addr())
	measurement := run(t, MeasurementRequest{
		ProbeType:     "DNS",
		PingCount:     2,
		ProbeSettings: Settings{"protocol": "tcp", "port": port},
		Targets:       []Target{{Identifier: "T", Host: "127.0.0.1", Settings: Settings{"lookup": "example.org"}}},
	})
	requireAllAnswered(t, measurement.Targets[0], 500*time.Millisecond)
}

// A query must stop waiting when its context ends, which happens at the timeout and when the measurement is
// canceled.
func TestDNSQueriesStopWhenTheMeasurementIsCanceled(t *testing.T) {
	udpServer, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udpServer.Close()
	tcpServer, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcpServer.Close()
	go func() {
		// The server accepts the connection but never responds.
		for {
			connection, err := tcpServer.Accept()
			if err != nil {
				return
			}
			defer connection.Close()
		}
	}()
	for _, address := range []string{udpServer.LocalAddr().String(), tcpServer.Addr().String()} {
		settings := dnsQuerySettings{lookup: "example.org", recordType: dnsTypeA}
		settings.protocol = "udp"
		if address == tcpServer.Addr().String() {
			settings.protocol = "tcp"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		startedAt := time.Now()
		_, _, err := queryDNS(ctx, settings, address)
		cancel()
		if err == nil {
			t.Fatalf("%s: the query succeeded without an answer", settings.protocol)
		}
		if elapsed := time.Since(startedAt); elapsed > 2*time.Second {
			t.Fatalf("%s: the query returned after %v, although the measurement was canceled after 100 ms", settings.protocol, elapsed)
		}
	}
}

func TestDNSAsksForItsRecordType(t *testing.T) {
	server := startFakeDNSServer(t, func(query []byte, _ int) ([][]byte, time.Duration) {
		return [][]byte{answer(query, binary.BigEndian.Uint16(query), 0)}, 0
	})
	for name, want := range dnsRecordTypesByName {
		measurement := run(t, MeasurementRequest{
			ProbeType:     "DNS",
			PingCount:     1,
			ProbeSettings: Settings{"port": server.port(), "recordtype": name},
			Targets:       []Target{{Identifier: "a", Host: "127.0.0.1"}},
		})
		requireAllAnswered(t, measurement.Targets[0], 500*time.Millisecond)
		// The type and the class are the last four bytes of a query.
		query := <-server.queries
		if got := dnsRecordType(binary.BigEndian.Uint16(query[len(query)-4:])); got != want {
			t.Errorf("recordtype = %s asks for the type %d, want %d", name, got, want)
		}
	}
}
