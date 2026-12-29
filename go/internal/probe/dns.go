package probe

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"strconv"
	"strings"
	"time"
)

// dnsRecordType is the QTYPE of a DNS query.
type dnsRecordType uint16

const (
	dnsTypeA     dnsRecordType = 1
	dnsTypeNS    dnsRecordType = 2
	dnsTypeCNAME dnsRecordType = 5
	dnsTypeSOA   dnsRecordType = 6
	dnsTypePTR   dnsRecordType = 12
	dnsTypeMX    dnsRecordType = 15
	dnsTypeTXT   dnsRecordType = 16
	dnsTypeAAAA  dnsRecordType = 28
	dnsTypeSRV   dnsRecordType = 33
)

// dnsRecordTypeNames contains the allowed values of the setting recordtype, in the order in which the error
// message lists them.
var dnsRecordTypeNames = []string{"A", "AAAA", "NS", "MX", "TXT", "SOA", "CNAME", "PTR", "SRV"}

var dnsRecordTypesByName = map[string]dnsRecordType{
	"A":     dnsTypeA,
	"NS":    dnsTypeNS,
	"CNAME": dnsTypeCNAME,
	"SOA":   dnsTypeSOA,
	"PTR":   dnsTypePTR,
	"MX":    dnsTypeMX,
	"TXT":   dnsTypeTXT,
	"AAAA":  dnsTypeAAAA,
	"SRV":   dnsTypeSRV,
}

// dnsResponseCode is the RCODE of a DNS response.
type dnsResponseCode byte

const dnsResponseCodeNoError dnsResponseCode = 0

var dnsResponseCodeNames = map[dnsResponseCode]string{
	0: "NOERROR",
	1: "FORMERR",
	2: "SERVFAIL",
	3: "NXDOMAIN",
	4: "NOTIMP",
	5: "REFUSED",
}

const dnsHeaderBytes = 12

func dnsProbeType() probeType {
	return probeType{
		description: TypeDescription{
			Type:    "DNS",
			Summary: "Measures the time between a DNS query and the response of the DNS server. The probe sends the query to the host of the target, unless you enter another DNS server in the setting server.",
			Settings: []SettingDescription{
				checkTimeoutDescription("5"),
				{Name: "lookup", SettableOnTarget: true, selectsMeasurement: true, DefaultValue: ".", Meaning: "Name in the DNS query, or a single dot for the root of the DNS."},
				{Name: "recordtype", SettableOnTarget: true, selectsMeasurement: true, DefaultValue: "A", Meaning: "Record type of the DNS query (A, AAAA, NS, MX, TXT, SOA, CNAME, PTR or SRV)."},
				{Name: "server", SettableOnTarget: true, selectsMeasurement: true, DefaultValue: "", Meaning: "DNS server that receives the queries. If the setting is empty, the probe queries the host of the target."},
				{Name: "port", SettableOnTarget: true, selectsMeasurement: true, DefaultValue: "53", Meaning: "Port of the DNS server."},
				{Name: "protocol", SettableOnTarget: true, selectsMeasurement: true, DefaultValue: "udp", Meaning: "Protocol of the query, which is udp or tcp. With tcp, the measured time includes the opening of the connection."},
				{Name: "require_noerror", SettableOnTarget: true, selectsMeasurement: true, DefaultValue: "no", Meaning: "Write yes to count responses with an error code, such as NXDOMAIN or SERVFAIL, as lost pings."},
			},
			DefaultInterval: 10 * time.Second,
		},
		method:     "Deriba sent a DNS query for each ping.",
		readTarget: readDNSTarget,
	}
}

func readDNSTarget(settings Settings, host string) (*samplingTarget, error) {
	timeout, err := settings.timeout(5, 300)
	if err != nil {
		return nil, err
	}
	querySettings, err := readDNSQuerySettings(settings)
	if err != nil {
		return nil, err
	}
	port, err := settings.integer("port", 53, 1, 65535)
	if err != nil {
		return nil, err
	}
	server := settings.text("server", "")
	if server == "" {
		server = host
	}
	target := &samplingTarget{
		lookupHost: server,
		timeout:    timeout,
		check: func(ctx context.Context, address net.IPAddr, _ *networkFacts) (time.Duration, string, error) {
			roundTripTime, err := timeDNSQuery(ctx, serviceAddress(address, port), querySettings)
			return roundTripTime, "", err
		},
	}
	return target, nil
}

type dnsQuerySettings struct {
	lookup         string
	recordType     dnsRecordType
	protocol       string
	requireNoError bool
}

func readDNSQuerySettings(settings Settings) (dnsQuerySettings, error) {
	lookup := settings.text("lookup", ".")
	_, err := encodeDNSQuery(0, lookup, dnsTypeA)
	if err != nil {
		return dnsQuerySettings{}, newSettingError("lookup", "lookup = %q is not valid, because %v", lookup, err)
	}
	recordTypeName, err := settings.choice("recordtype", "A", dnsRecordTypeNames)
	if err != nil {
		return dnsQuerySettings{}, err
	}
	protocol, err := settings.choice("protocol", "udp", []string{"udp", "tcp"})
	if err != nil {
		return dnsQuerySettings{}, err
	}
	requireNoError, err := settings.boolean("require_noerror")
	if err != nil {
		return dnsQuerySettings{}, err
	}
	querySettings := dnsQuerySettings{
		lookup:         lookup,
		recordType:     dnsRecordTypesByName[recordTypeName],
		protocol:       protocol,
		requireNoError: requireNoError,
	}
	return querySettings, nil
}

func timeDNSQuery(ctx context.Context, hostAndPort string, settings dnsQuerySettings) (time.Duration, error) {
	roundTripTime, responseCode, err := queryDNS(ctx, settings, hostAndPort)
	if err != nil {
		return 0, err
	}
	if settings.requireNoError && responseCode != dnsResponseCodeNoError {
		return 0, &wrongAnswerError{message: fmt.Sprintf("the DNS server %s responded with %s to the query for %s (require_noerror = yes)",
			hostAndPort, dnsResponseCodeName(responseCode), settings.lookup)}
	}
	return roundTripTime, nil
}

func dnsResponseCodeName(responseCode dnsResponseCode) string {
	name, isNamed := dnsResponseCodeNames[responseCode]
	if isNamed {
		return name
	}
	return "RCODE " + strconv.Itoa(int(responseCode))
}

// queryDNS returns the response time and the response code of one query.
func queryDNS(ctx context.Context, settings dnsQuerySettings, address string) (time.Duration, dnsResponseCode, error) {
	queryID := uint16(rand.Uint32())
	query, err := encodeDNSQuery(queryID, settings.lookup, settings.recordType)
	if err != nil {
		return 0, 0, err
	}
	if settings.protocol == "tcp" {
		return queryDNSOverTCP(ctx, address, query, queryID)
	}
	return queryDNSOverUDP(ctx, address, query, queryID)
}

// queryDNSOverTCP measures the time from opening the connection until the whole response has been read.
func queryDNSOverTCP(ctx context.Context, address string, query []byte, queryID uint16) (time.Duration, dnsResponseCode, error) {
	var dialer net.Dialer
	startedAt := time.Now()
	connection, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return 0, 0, fmt.Errorf("cannot connect to %s: %w", address, err)
	}
	defer connection.Close()
	defer stopWaitingWhenCanceled(ctx, connection)()
	// Over TCP, the length of a DNS message precedes the message.
	message := binary.BigEndian.AppendUint16(nil, uint16(len(query)))
	message = append(message, query...)
	_, err = connection.Write(message)
	if err != nil {
		return 0, 0, err
	}
	var lengthBytes [2]byte
	_, err = io.ReadFull(connection, lengthBytes[:])
	if err != nil {
		return 0, 0, fmt.Errorf("the DNS server %s did not respond: %w", address, err)
	}
	response := make([]byte, binary.BigEndian.Uint16(lengthBytes[:]))
	_, err = io.ReadFull(connection, response)
	if err != nil {
		return 0, 0, fmt.Errorf("the DNS server %s sent an incomplete response: %w", address, err)
	}
	elapsed := time.Since(startedAt)
	responseCode, err := checkDNSResponse(response, queryID)
	return elapsed, responseCode, err
}

// queryDNSOverUDP waits for the response with the query ID until ctx ends. It ignores other messages, such as
// late responses or spoofing attempts.
func queryDNSOverUDP(ctx context.Context, address string, query []byte, queryID uint16) (time.Duration, dnsResponseCode, error) {
	var dialer net.Dialer
	connection, err := dialer.DialContext(ctx, "udp", address)
	if err != nil {
		return 0, 0, err
	}
	defer connection.Close()
	defer stopWaitingWhenCanceled(ctx, connection)()
	startedAt := time.Now()
	_, err = connection.Write(query)
	if err != nil {
		return 0, 0, err
	}
	buffer := make([]byte, 65535)
	for {
		byteCount, err := connection.Read(buffer)
		if err != nil {
			return 0, 0, fmt.Errorf("the DNS server %s did not respond: %w", address, err)
		}
		elapsed := time.Since(startedAt)
		responseCode, err := checkDNSResponse(buffer[:byteCount], queryID)
		if err == nil {
			return elapsed, responseCode, nil
		}
	}
}

// stopWaitingWhenCanceled aborts the reads and writes of connection when ctx ends, by setting a deadline in
// the past. The returned function stops watching ctx.
func stopWaitingWhenCanceled(ctx context.Context, connection net.Conn) func() bool {
	return context.AfterFunc(ctx, func() {
		_ = connection.SetDeadline(time.Unix(1, 0))
	})
}

func checkDNSResponse(response []byte, queryID uint16) (dnsResponseCode, error) {
	if len(response) < dnsHeaderBytes {
		return 0, errors.New("the DNS response is shorter than its header of 12 bytes")
	}
	if binary.BigEndian.Uint16(response) != queryID {
		return 0, errors.New("the DNS response belongs to another query")
	}
	isResponse := response[2]&0x80 != 0 // the QR bit
	if !isResponse {
		return 0, errors.New("the DNS server sent a message that is not a response")
	}
	return dnsResponseCode(response[3] & 0x0f), nil
}

// encodeDNSQuery builds a recursive query for one question of class IN.
func encodeDNSQuery(queryID uint16, name string, recordType dnsRecordType) ([]byte, error) {
	if name == "" {
		return nil, errors.New("the name is empty. Write a single dot for the root of the DNS")
	}
	message := make([]byte, dnsHeaderBytes, dnsHeaderBytes+len(name)+6)
	binary.BigEndian.PutUint16(message[0:], queryID)
	binary.BigEndian.PutUint16(message[2:], 0x0100) // recursion desired
	binary.BigEndian.PutUint16(message[4:], 1)      // one question
	if name != "." {
		for label := range strings.SplitSeq(strings.TrimSuffix(name, "."), ".") {
			if label == "" {
				return nil, errors.New("the name begins with a dot or contains two consecutive dots")
			}
			if len(label) > 63 {
				return nil, fmt.Errorf("the part %q is longer than 63 bytes", label)
			}
			message = append(message, byte(len(label)))
			message = append(message, label...)
		}
	}
	message = append(message, 0)
	if len(message)-dnsHeaderBytes > 255 {
		return nil, errors.New("the name is longer than 255 bytes")
	}
	message = binary.BigEndian.AppendUint16(message, uint16(recordType))
	message = binary.BigEndian.AppendUint16(message, 1) // class IN
	return message, nil
}
